package main

// These are the Go types that mirror the CRDs in deploy/*-crd.yaml. The
// YAML is written by hand, and api_crd_test.go checks it. Each type
// holds only the fields that knock reads or writes, so the watch's
// store keeps no more of an object than a pass reads.

import (
	"encoding/json"
	"strings"
)

// ObjectMeta carries what knock reads or writes: the name and namespace
// for the URL and the series labels, the generation that a condition
// judged, and the annotations of an Ingress. An Entrance and a
// KnockClass are cluster-scoped, so their Namespace is always empty.
type ObjectMeta struct {
	Name            string            `json:"name,omitempty"`
	Namespace       string            `json:"namespace,omitempty"`
	UID             string            `json:"uid,omitempty"`
	ResourceVersion string            `json:"resourceVersion,omitempty"`
	Generation      int64             `json:"generation,omitempty"`
	Annotations     map[string]string `json:"annotations,omitempty"`
}

// Entrance is a way in to the hosts that Knocks name, such as a LAN
// address or a public proxy.
type Entrance struct {
	APIVersion string       `json:"apiVersion,omitempty"`
	Kind       string       `json:"kind,omitempty"`
	Metadata   ObjectMeta   `json:"metadata"`
	Spec       EntranceSpec `json:"spec"`
}

// EntranceSpec is comparable, and a prober's identity includes it, so a
// changed Entrance builds new probers.
type EntranceSpec struct {
	// Address is the host or host:port to dial in place of the request's
	// host. The Host header and the TLS server name stay the request's
	// host, so the request reaches the same virtual host by another path.
	// Empty resolves the request's host.
	Address string `json:"address,omitempty"`
	// TLSVerify false accepts any certificate. Nil verifies.
	TLSVerify *bool `json:"tlsVerify,omitempty"`
	// Schemes are the URL schemes this Entrance carries. Empty carries
	// both http and https.
	Schemes []string `json:"schemes,omitempty"`
}

// KnockClass holds requests that many Knocks share.
type KnockClass struct {
	APIVersion string         `json:"apiVersion,omitempty"`
	Kind       string         `json:"kind,omitempty"`
	Metadata   ObjectMeta     `json:"metadata"`
	Spec       KnockClassSpec `json:"spec"`
}

type KnockClassSpec struct {
	Requests []KnockRequest `json:"requests"`
}

// Knock declares the requests that check one site.
type Knock struct {
	APIVersion string      `json:"apiVersion,omitempty"`
	Kind       string      `json:"kind,omitempty"`
	Metadata   ObjectMeta  `json:"metadata"`
	Spec       KnockSpec   `json:"spec"`
	Status     KnockStatus `json:"status,omitzero"`
}

type KnockSpec struct {
	// IngressRef names an Ingress in the Knock's namespace. Its rules'
	// hosts are the hosts each request runs against.
	IngressRef string `json:"ingressRef,omitempty"`
	// Interval is a Go duration, such as 5m.
	Interval string     `json:"interval,omitempty"`
	Classes  []ClassUse `json:"classes,omitempty"`
	// SkipEntrances maps an Entrance's name to the reason this Knock's
	// requests do not go through it.
	SkipEntrances map[string]string `json:"skipEntrances,omitempty"`
	Requests      []KnockRequest    `json:"requests,omitempty"`
}

// ClassUse names a KnockClass and the paths its requests run on. In the
// YAML it is either the class's name alone or an object, and
// UnmarshalJSON reads both.
type ClassUse struct {
	Name  string   `json:"name"`
	Paths []string `json:"paths,omitempty"`
}

// KnockRequest is one request of a Knock or a KnockClass. Name, URL,
// each header's value, and the response's headers and bodyContains are
// Go templates over .Host and .Path.
type KnockRequest struct {
	Name            string          `json:"name"`
	URL             string          `json:"url"`
	Headers         []RequestHeader `json:"headers,omitempty"`
	FollowRedirects bool            `json:"followRedirects,omitempty"`
	// Entrances limits the request to the Entrances it names. Empty
	// sends it through every Entrance that carries its scheme.
	Entrances []string            `json:"entrances,omitempty"`
	Response  ResponseExpectation `json:"response,omitzero"`
	// Gate marks a request that proves a sign-in gate stands in front of
	// the site. A gate request that fails with an answer means the gate
	// may be gone, which pages at once.
	Gate bool `json:"gate,omitempty"`
}

// RequestHeader is a header a request sends. The value comes from
// Value, or from a key of a Secret in the Knock's namespace.
type RequestHeader struct {
	Name      string             `json:"name"`
	Value     string             `json:"value,omitempty"`
	ValueFrom *HeaderValueSource `json:"valueFrom,omitempty"`
}

type HeaderValueSource struct {
	SecretKeyRef SecretKeySelector `json:"secretKeyRef"`
}

type SecretKeySelector struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// ResponseExpectation is what a response must be for the request to
// pass. Status is a set: any one of them passes. Each header must have
// exactly the value given. KeyExchange is a set of TLS key exchange
// group names, as crypto/tls spells them: the handshake of the
// connection that carried the response must have negotiated one of them.
type ResponseExpectation struct {
	Status       []int32           `json:"status,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	BodyContains string            `json:"bodyContains,omitempty"`
	KeyExchange  []string          `json:"keyExchange,omitempty"`
}

// KnockStatus is what knock writes. Requests lists every request the
// Knock expanded to, so a reader sees what knock runs.
type KnockStatus struct {
	Conditions []Condition             `json:"conditions,omitempty"`
	Requests   []ExpandedRequestStatus `json:"requests,omitempty"`
}

type ExpandedRequestStatus struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Entrance string `json:"entrance"`
	URL      string `json:"url"`
	// LastSuccess is set while the request fails: when it last passed,
	// or when knock began running it, if it has not passed. A new leader
	// reads it, so an outage that a failover interrupts keeps its age.
	LastSuccess string `json:"lastSuccess,omitempty"`
}

// Ingress is a networking.k8s.io/v1 Ingress, with the fields knock reads.
type Ingress struct {
	Metadata ObjectMeta  `json:"metadata"`
	Spec     IngressSpec `json:"spec"`
}

type IngressSpec struct {
	Rules []IngressRule `json:"rules,omitempty"`
}

type IngressRule struct {
	Host string `json:"host,omitempty"`
}

// hosts lists an Ingress's hosts once each, in the order its rules
// name them. A rule with no host, or a wildcard host such as
// *.example.com, matches hosts that the Ingress does not name, and knock
// cannot send a request to a host it does not know, so it is left out.
func (ingress Ingress) hosts() []string {
	var hosts []string
	seen := map[string]bool{}
	for _, rule := range ingress.Spec.Rules {
		if rule.Host != "" && !strings.HasPrefix(rule.Host, "*") && !seen[rule.Host] {
			seen[rule.Host] = true
			hosts = append(hosts, rule.Host)
		}
	}
	return hosts
}

// UnmarshalJSON reads a class use written as the class's name alone,
// such as "https-redirect", or as an object with a name and paths.
func (use *ClassUse) UnmarshalJSON(data []byte) error {
	var name string
	if json.Unmarshal(data, &name) == nil {
		*use = ClassUse{Name: name}
		return nil
	}
	type plain ClassUse
	return json.Unmarshal(data, (*plain)(use))
}
