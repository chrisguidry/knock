package main

// A Knock's status has two conditions. Accepted says whether the Knock
// expanded to requests, and why not. Passing says whether every request
// passed on its last run, and names each one that did not. The status
// also lists the expanded requests, so a reader sees what knock runs
// without reading the classes and the Ingress.

import (
	"fmt"
	"strings"
	"time"
)

const (
	acceptedCondition = "Accepted"
	passingCondition  = "Passing"
)

// The reasons of a Knock's Passing condition.
const (
	reasonRequestsPassed = "RequestsPassed"
	reasonRequestsFailed = "RequestsFailed"
	reasonNotRunYet      = "NotRunYet"
	reasonNotAccepted    = "NotAccepted"
)

const notAcceptedMessage = "the Knock runs no requests until it is accepted"

// statusFor is the status the Knock should have: Accepted from its
// expansion, and Passing and the requests from the requests it runs,
// which during a refusal's grace are the ones it last expanded to.
func (c *controller) statusFor(knock Knock, expanded expansion, running []expandedRequest, until time.Time) KnockStatus {
	generation, now := knock.Metadata.Generation, c.now()
	accepted := Condition{
		Type:               acceptedCondition,
		Status:             ConditionTrue,
		ObservedGeneration: generation,
		Reason:             expanded.reason,
		Message:            strings.Join(append([]string{fmt.Sprintf("%d requests", len(expanded.requests))}, expanded.notes...), "; "),
		LastTransitionTime: timestamp(now),
	}
	if expanded.reason != reasonAccepted {
		accepted.Status, accepted.Message = ConditionFalse, expanded.message
		if len(running) > 0 {
			accepted.Message += fmt.Sprintf("; the %d requests it last accepted run until %s", len(running), timestamp(until))
		}
	}
	passing := c.passing(running)
	passing.ObservedGeneration, passing.LastTransitionTime = generation, timestamp(now)

	next := KnockStatus{}
	next.Conditions = withCondition(knock.Status.Conditions, accepted)
	next.Conditions = withCondition(next.Conditions, passing)
	held := heldLastSuccess(knock.Status)
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for _, request := range running {
		entry := ExpandedRequestStatus{
			Name:     request.Request.Name,
			Host:     request.Host,
			Entrance: request.Entrance,
			URL:      request.Request.URL,
		}
		result, ran := c.results[request.key()]
		switch {
		case ran && !result.passed:
			entry.LastSuccess = timestamp(c.lastPass[request.key()])
		case !ran:
			entry.LastSuccess = held[statusKey(entry)]
		}
		next.Requests = append(next.Requests, entry)
	}
	return next
}

// statusKey names a request in the status, as expandedRequest.key does
// within one Knock.
func statusKey(entry ExpandedRequestStatus) string {
	return strings.Join([]string{entry.Host, entry.Entrance, entry.Name}, "\x00")
}

// heldLastSuccess reads the last success of each failing request from a
// Knock's status, by statusKey.
func heldLastSuccess(status KnockStatus) map[string]string {
	held := map[string]string{}
	for _, entry := range status.Requests {
		if entry.LastSuccess != "" {
			held[statusKey(entry)] = entry.LastSuccess
		}
	}
	return held
}

// passing judges the requests a Knock runs by their last results. A
// failure outranks a request that has not run, so a Knock whose new
// request is waiting for its first run still shows the ones that fail.
func (c *controller) passing(running []expandedRequest) Condition {
	if len(running) == 0 {
		return Condition{Type: passingCondition, Status: ConditionUnknown, Reason: reasonNotAccepted, Message: notAcceptedMessage}
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	var failures []string
	waiting := 0
	for _, request := range running {
		result, ran := c.results[request.key()]
		switch {
		case !ran:
			waiting++
		case !result.passed:
			failures = append(failures, fmt.Sprintf("%s on %s through %s: %s", request.Request.Name, request.Host, request.Entrance, result.reason))
		}
	}
	total := len(running)
	switch {
	case len(failures) > 0:
		return Condition{Type: passingCondition, Status: ConditionFalse, Reason: reasonRequestsFailed,
			Message: fmt.Sprintf("%d of %d requests failed\n%s", len(failures), total, strings.Join(failures, "\n"))}
	case waiting > 0:
		return Condition{Type: passingCondition, Status: ConditionUnknown, Reason: reasonNotRunYet,
			Message: fmt.Sprintf("%d of %d requests have not run yet", waiting, total)}
	}
	return Condition{Type: passingCondition, Status: ConditionTrue, Reason: reasonRequestsPassed,
		Message: fmt.Sprintf("all %d requests passed", total)}
}

// timestamp formats a time as a condition's lastTransitionTime.
func timestamp(at time.Time) string {
	return at.UTC().Format(time.RFC3339)
}
