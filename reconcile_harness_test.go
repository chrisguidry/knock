package main

// The harness that the reconcile tests share: a fake Kubernetes API
// server, a controller with a clock the test moves, and helpers that
// seed Entrances, KnockClasses, Knocks, and Ingresses.

import (
	"bytes"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"
)

// testClock is a clock that moves only when a test moves it.
type testClock struct {
	mutex sync.Mutex
	at    time.Time
}

func (c *testClock) now() time.Time {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.at
}

func (c *testClock) advance(by time.Duration) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.at = c.at.Add(by)
}

// syncBuffer is a log that the controller's goroutines write and the
// test reads.
type syncBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(p)
}

// lines returns every line written so far.
func (b *syncBuffer) lines() []string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return strings.Split(strings.TrimSpace(b.buffer.String()), "\n")
}

type harness struct {
	t     *testing.T
	api   *fakeKube
	clock *testClock
	log   *syncBuffer
	c     *controller
}

// startHarness builds a controller on an empty cluster that does not
// run until a test calls pass. Its watches start at once, so a test's
// seeds reach the stores the way watch events would.
func startHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		t:     t,
		api:   startFakeKube(t),
		clock: &testClock{at: time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)},
		log:   &syncBuffer{},
	}
	h.restart()
	return h
}

// restart builds a new controller on the same cluster and clock, as a
// replica that just took the Lease would start, with an empty memory,
// and starts its watches. A test runs its probes with runProbes.
func (h *harness) restart() {
	h.t.Helper()
	h.c = newController(settings{namespace: "knock", probeConcurrency: 4}, h.api.client, newMetrics("dev"), h.clock.now, h.log)
	versions, err := h.c.list(h.t.Context())
	mustSucceed(h.t, err)
	var running sync.WaitGroup
	for resource, watch := range h.c.watches {
		running.Go(func() { watch.run(h.t.Context(), versions[resource]) })
	}
	h.t.Cleanup(running.Wait)
}

// pass runs one pass once the controller's stores hold what the fake
// API server holds.
func (h *harness) pass() {
	h.t.Helper()
	eventually(h.t, "the stores to hold the cluster", h.synced)
	h.c.pass(h.t.Context())
}

// synced reports whether every store holds each object at the version
// the fake API server holds. An object the store rejected because it
// does not decode is not held, so it is left out of what the store
// should hold. A test that changes a rejected object waits for its
// rejection to clear itself.
func (h *harness) synced() bool {
	for resource, watch := range h.c.watches {
		want := h.api.versions(resource, watch.selector)
		for key := range watch.store.rejections() {
			delete(want, key)
		}
		if !maps.Equal(storedVersions(h.t, watch.store), want) {
			return false
		}
	}
	return true
}

// runProbes runs the controller's probe schedule until the test ends.
func (h *harness) runProbes() {
	var running sync.WaitGroup
	running.Go(func() { h.c.schedule.run(h.t.Context()) })
	h.t.Cleanup(running.Wait)
}

func (h *harness) knock(namespace, name string) Knock {
	h.t.Helper()
	var knock Knock
	if !h.api.read(knocksResource, namespace, name, &knock) {
		h.t.Fatalf("Knock %s/%s does not exist", namespace, name)
	}
	return knock
}

// conditionOf returns a Knock's condition of one type, or a condition
// with an empty status when there is none.
func conditionOf(knock Knock, kind string) Condition {
	found, _ := findCondition(knock.Status.Conditions, kind)
	return found
}

// eventually waits until done reports true, and fails the test if it
// does not within testTimeout.
func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within %s", what, testTimeout)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The builders of the objects the tests seed.

func entrance(name string, spec EntranceSpec) Entrance {
	return Entrance{APIVersion: "knock.guid.foo/v1", Kind: "Entrance", Metadata: ObjectMeta{Name: name}, Spec: spec}
}

func knockClass(name string, requests ...KnockRequest) KnockClass {
	return KnockClass{APIVersion: "knock.guid.foo/v1", Kind: "KnockClass", Metadata: ObjectMeta{Name: name}, Spec: KnockClassSpec{Requests: requests}}
}

func knockOf(namespace, name string, spec KnockSpec) Knock {
	return Knock{APIVersion: "knock.guid.foo/v1", Kind: "Knock", Metadata: ObjectMeta{Namespace: namespace, Name: name}, Spec: spec}
}

func ingressOf(namespace, name string, hosts ...string) Ingress {
	ingress := Ingress{Metadata: ObjectMeta{Namespace: namespace, Name: name}}
	for _, host := range hosts {
		ingress.Spec.Rules = append(ingress.Spec.Rules, IngressRule{Host: host})
	}
	return ingress
}

// gateRequest is a request that expects a 200 with a sign-in form on
// every host and path it runs on.
func gateRequest() KnockRequest {
	return KnockRequest{
		Name:     "{{.Path}} is behind the sign-in gate",
		URL:      "https://{{.Host}}{{.Path}}",
		Response: ResponseExpectation{Status: []int32{200}, BodyContains: "<form"},
		Gate:     true,
	}
}
