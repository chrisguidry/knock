package main

// A probe sends one expanded request and returns pass or fail with a
// reason, the status it got, and how long it took. probe_http.go builds
// the probers, and probe_schedule.go runs them on their intervals.

import (
	"context"
	"net"
	"strings"
	"time"
)

// probeResult is the outcome of one probe run. reason is empty when the
// probe passed. status is the HTTP status of the response the request
// read, or 0 when no response arrived, which is what tells a site that
// is down from one that answered wrong.
type probeResult struct {
	passed bool
	status int
	reason string
	took   time.Duration
	// misconfigured marks a request that knock could not send because of
	// its own configuration, such as a Secret it may not read, so the
	// result says nothing about the site, and no outage alert reads it.
	misconfigured bool
}

// prober runs one probe.
type prober interface {
	probe(ctx context.Context) probeResult
}

// secretReader reads one key of one Secret. *kubeClient implements it
// in kube_secret.go.
type secretReader interface {
	secretValue(ctx context.Context, namespace, name, key string) (string, error)
}

// withDefaultPort adds port to a host that names no port. A bare IPv6
// address has colons of its own, so it is recognized as an address
// before the port is added. ok is false for a host that is neither
// host nor host:port.
func withDefaultPort(host, port string) (string, bool) {
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host, true
	}
	if !strings.Contains(host, ":") || net.ParseIP(host) != nil {
		return net.JoinHostPort(host, port), true
	}
	return "", false
}
