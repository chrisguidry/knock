package main

// knock's loop is level-triggered. A watch event, a probe result, or the
// backstop ticker wakes it, and each pass reads every Entrance,
// KnockClass, Knock, and Ingress from the watches' stores, expands every
// Knock again, and makes the probe schedule, the series, and each
// Knock's status match what it expanded to. A pass sends no request to
// the API server to read, and it writes a Knock's status only when the
// status changed.

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// The resources the loop watches.
var (
	entrancesResource    = kubeResource{Group: "knock.guid.foo", Version: "v1", Resource: "entrances"}
	knockClassesResource = kubeResource{Group: "knock.guid.foo", Version: "v1", Resource: "knockclasses"}
	knocksResource       = kubeResource{Group: "knock.guid.foo", Version: "v1", Resource: "knocks"}
	ingressesResource    = kubeResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}
)

// watchedCollections is the order in which run lists the resources.
var watchedCollections = []kubeResource{entrancesResource, knockClassesResource, knocksResource, ingressesResource}

// trims gives each watched resource the type its store holds, which is
// the type the pass decodes it into.
var trims = map[kubeResource]func(json.RawMessage) (json.RawMessage, error){
	entrancesResource:    trimTo[Entrance],
	knockClassesResource: trimTo[KnockClass],
	knocksResource:       trimTo[Knock],
	ingressesResource:    trimTo[Ingress],
}

// backstopInterval is how often the loop runs a pass with nothing to
// prompt it. The pass reads the stores, so the tick sends no request to
// the API server. A pass at least this often means a loop that finished
// no pass in two minutes is stuck.
const backstopInterval = 30 * time.Second

// refusalGrace is how long a Knock that was accepted and is now refused
// keeps running the requests it last expanded to. A refusal is often a
// moment in a change, such as a class renamed before its Knocks, and
// deleting the requests' series would resolve every page on them for
// that moment.
const refusalGrace = 15 * time.Minute

// exemptAnnotation on an Ingress excuses its hosts from needing a Knock.
// Its value is the reason, and an empty value excuses nothing, so every
// exemption says why.
const exemptAnnotation = "knock.guid.foo/exempt"

type controller struct {
	client   *kubeClient
	readings *metrics
	now      func() time.Time
	log      *lineLog
	wake     chan struct{}
	backstop time.Duration
	schedule *probeSchedule
	// roots is nil outside tests, so the probes trust the system roots.
	roots *x509.CertPool
	// watches holds a watch for each of watchedCollections. A pass
	// reads their stores.
	watches map[kubeResource]*collectionWatch

	// registered holds each expanded request in the schedule by its key,
	// with the identity of the prober registered for it. knocks holds the
	// Knocks the last pass read, and uncovered the Ingress hosts it
	// reported. The pass alone reads and writes them.
	registered map[string]registration
	knocks     map[string]bool
	uncovered  map[uncoveredHost]bool
	// undecodable holds, by key, the decode error this term last wrote to
	// each Knock that does not decode, so the write happens once.
	undecodable map[string]string
	// lastAccepted holds each Knock's last accepted expansion, with when
	// a refusal began, for refusalGrace.
	lastAccepted map[string]heldExpansion

	// mutex guards live and results, which the probe schedule's
	// goroutine writes from report. live is the set of keys whose series
	// report may set: a pass deletes a key and its series under the
	// mutex, so a run that finishes after its request went cannot bring
	// the series back.
	mutex   sync.Mutex
	live    map[string]expandedRequest
	results map[string]probeResult
	// lastPass holds when each request last passed, or when this term
	// began running it, if it has not.
	lastPass map[string]time.Time
}

// heldExpansion is a Knock's last accepted expansion. refusedAt is when
// a pass first found the Knock refused since, and zero while it is
// accepted.
type heldExpansion struct {
	expansion
	refusedAt time.Time
}

type registration struct {
	identity string
	request  expandedRequest
	prober   prober
}

type uncoveredHost struct {
	namespace, ingress, host string
}

func newController(config settings, client *kubeClient, readings *metrics, now func() time.Time, log io.Writer) *controller {
	c := &controller{
		client:     client,
		readings:   readings,
		now:        now,
		log:        newLineLog(log),
		wake:       make(chan struct{}, 1),
		backstop:   backstopInterval,
		watches:    map[kubeResource]*collectionWatch{},
		registered: map[string]registration{},
		knocks:     map[string]bool{},
		uncovered:  map[uncoveredHost]bool{},

		undecodable:  map[string]string{},
		lastAccepted: map[string]heldExpansion{},
		lastPass:     map[string]time.Time{},
		live:         map[string]expandedRequest{},
		results:      map[string]probeResult{},
	}
	for _, resource := range watchedCollections {
		c.watches[resource] = newCollectionWatch(client, resource, "", "", trims[resource], c.wake, readings.watchRestarted(resource.Resource))
	}
	c.schedule = newProbeSchedule(now, config.probeConcurrency, c.report)
	return c
}

// run fills each watch's store from a list, starts each watch from its
// list, and runs a pass at once and then on every wake and every tick,
// until ctx ends. Every list finishes before the first pass, so no pass
// reads a store that is not full: a pass that read an empty store of
// Ingresses would refuse every Knock that names one.
//
// When run returns, the series of every request, Knock, and host are
// deleted. A replica that stops leading keeps serving /metrics, and a
// last-run time that no longer moves would page as stale beside the new
// leader's.
func (c *controller) run(ctx context.Context) error {
	versions, err := c.list(ctx)
	if ctx.Err() != nil {
		// A shutdown while a first list was tried again is not a fault.
		return nil
	}
	if err != nil {
		return err
	}

	c.readings.setSynced(true)
	defer c.readings.setSynced(false)
	defer c.readings.forgetResults()
	// run returns only after the goroutines it started stop, so none of
	// them sets a series after the reset.
	var running sync.WaitGroup
	defer running.Wait()
	for resource, watch := range c.watches {
		running.Go(func() { watch.run(ctx, versions[resource]) })
	}
	running.Go(func() { c.schedule.run(ctx) })

	ticker := time.NewTicker(c.backstop)
	defer ticker.Stop()
	for cause := passStart; ; {
		c.readings.passes.WithLabelValues(cause).Inc()
		c.pass(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-c.wake:
			cause = passEvent
		case <-ticker.C:
			cause = passBackstop
		}
	}
}

// list fills the store of each watch from a list, and returns the
// resourceVersion each watch starts from.
func (c *controller) list(ctx context.Context) (map[kubeResource]string, error) {
	versions := map[kubeResource]string{}
	for _, resource := range watchedCollections {
		version, err := c.watches[resource].firstList(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing %s: %w", resource, err)
		}
		versions[resource] = version
	}
	return versions, nil
}

// world is one pass's read of the cluster.
type world struct {
	catalog
	knocks        []Knock
	ingressesList []Ingress
}

// read decodes the world from the stores. An object that does not decode
// fails the whole read, as a list that does not decode would, so no pass
// acts on part of the cluster.
func (c *controller) read() (*world, error) {
	w := &world{catalog: catalog{entrances: map[string]Entrance{}, classes: map[string]KnockClass{}, ingresses: map[string]Ingress{}}}
	entrances, err := decodeSnapshot[Entrance](c.watches[entrancesResource].store)
	if err != nil {
		return nil, fmt.Errorf("decoding %s: %w", entrancesResource, err)
	}
	classes, err := decodeSnapshot[KnockClass](c.watches[knockClassesResource].store)
	if err != nil {
		return nil, fmt.Errorf("decoding %s: %w", knockClassesResource, err)
	}
	if w.knocks, err = decodeSnapshot[Knock](c.watches[knocksResource].store); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", knocksResource, err)
	}
	if w.ingressesList, err = decodeSnapshot[Ingress](c.watches[ingressesResource].store); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", ingressesResource, err)
	}
	for _, entrance := range entrances {
		w.entrances[entrance.Metadata.Name] = entrance
	}
	for _, class := range classes {
		w.classes[class.Metadata.Name] = class
	}
	for _, ingress := range w.ingressesList {
		w.ingresses[objectKey(ingress.Metadata)] = ingress
	}
	return w, nil
}

// objectKey names a namespaced object as namespace/name.
func objectKey(meta ObjectMeta) string {
	return meta.Namespace + "/" + meta.Name
}

// pass expands every Knock, registers and removes probers to match,
// writes each Knock's status when it changed, and reports the Ingress
// hosts that no Knock covers. The whole pass is one
// knock_reconcile_duration_seconds observation.
func (c *controller) pass(ctx context.Context) {
	began := time.Now()
	defer func() { c.readings.observePass(time.Since(began)) }()

	w, err := c.read()
	if err != nil {
		c.log.fault("reading the cluster", topicReconcile, errorText(err))
		return
	}
	c.log.clear("reading the cluster", topicReconcile)

	wanted := map[string]expandedRequest{}
	knocks := map[string]bool{}
	covered := coverage{ingresses: map[string]bool{}, hosts: map[string]bool{}}
	for _, knock := range w.knocks {
		key := objectKey(knock.Metadata)
		knocks[key] = true
		if knock.Spec.IngressRef != "" {
			covered.ingresses[knock.Metadata.Namespace+"/"+knock.Spec.IngressRef] = true
		}
		expanded := expand(knock, w.catalog)
		running, until := c.running(key, expanded)
		c.readings.observeKnock(knock.Metadata.Namespace, knock.Metadata.Name, expanded.reason == reasonAccepted, running.interval, len(running.requests) > 0)
		held := heldLastSuccess(knock.Status)
		for _, request := range running.requests {
			wanted[request.key()] = request
			covered.hosts[request.Host] = true
			c.register(request, running.interval, held)
		}
		c.writeStatus(ctx, knock, expanded, running.requests, until)
	}
	for key := range c.lastAccepted {
		if !knocks[key] {
			delete(c.lastAccepted, key)
		}
	}
	c.reportUndecodable(ctx, knocks)
	c.unregister(wanted)
	for key := range c.knocks {
		if !knocks[key] {
			namespace, name, _ := strings.Cut(key, "/")
			c.readings.forgetKnock(namespace, name)
		}
	}
	c.knocks = knocks
	c.reportUncovered(w.ingressesList, covered)
}

// reportUndecodable refuses each Knock that the store left out because
// it does not decode, such as one whose class is a number. The schema
// cannot type a class, so the API server accepts such a Knock, and
// without this it would run nothing and say nothing. Its status is
// written once for each error, and the write's own event changes no
// rejection, so it wakes no pass.
func (c *controller) reportUndecodable(ctx context.Context, knocks map[string]bool) {
	rejected := c.watches[knocksResource].store.rejections()
	for key := range c.undecodable {
		if _, still := rejected[key]; !still {
			delete(c.undecodable, key)
		}
	}
	for _, key := range sortedKeys(rejected) {
		namespace, name, found := strings.Cut(key, "/")
		if !found || name == "" {
			continue
		}
		knocks[key] = true
		c.readings.observeKnock(namespace, name, false, 0, false)
		message := "the Knock does not decode: " + rejected[key]
		if c.undecodable[key] == message {
			continue
		}
		now := timestamp(c.now())
		status := KnockStatus{Conditions: []Condition{
			{Type: acceptedCondition, Status: ConditionFalse, Reason: reasonInvalidSpec, Message: message, LastTransitionTime: now},
			{Type: passingCondition, Status: ConditionUnknown, Reason: reasonNotAccepted, Message: notAcceptedMessage, LastTransitionTime: now},
		}}
		if c.applyKnockStatus(ctx, namespace, name, status) {
			c.undecodable[key] = message
		}
	}
}

// running is the expansion a Knock runs: the one it expanded to when it
// is accepted, or, for refusalGrace after it was refused, the one it last
// expanded to, with the time that grace ends.
func (c *controller) running(key string, expanded expansion) (expansion, time.Time) {
	if expanded.reason == reasonAccepted {
		c.lastAccepted[key] = heldExpansion{expansion: expanded}
		return expanded, time.Time{}
	}
	held, found := c.lastAccepted[key]
	if !found {
		return expansion{}, time.Time{}
	}
	if held.refusedAt.IsZero() {
		held.refusedAt = c.now()
		c.lastAccepted[key] = held
	}
	until := held.refusedAt.Add(refusalGrace)
	if !c.now().Before(until) {
		delete(c.lastAccepted, key)
		return expansion{}, time.Time{}
	}
	return held.expansion, until
}

// register sets the request's prober in the schedule when it changed,
// and makes its key live for report.
// A request new to this term starts from the last success its Knock's
// status holds for it, which a leader before this one wrote, or from
// now.
func (c *controller) register(request expandedRequest, interval time.Duration, held map[string]string) {
	key := request.key()
	identity := request.identity()
	if held, found := c.registered[key]; found && held.identity == identity {
		// The schedule keeps the due time of an unchanged interval, and
		// makes a changed one due at once.
		c.schedule.set(key, interval, held.prober)
		return
	}
	c.mutex.Lock()
	if _, found := c.registered[key]; !found {
		began := c.now()
		statusName := statusKey(ExpandedRequestStatus{Name: request.Request.Name, Host: request.Host, Entrance: request.Entrance})
		if since, err := time.Parse(time.RFC3339, held[statusName]); err == nil {
			c.lastPass[key] = since
		} else {
			c.lastPass[key] = began
		}
		c.readings.startRequest(request, c.lastPass[key], began)
	}
	c.live[key] = request
	// A new prober sends a request that may differ, so the last result
	// belongs to the old one.
	delete(c.results, key)
	c.mutex.Unlock()
	built := newHTTPProber(request, c.client, c.roots)
	c.schedule.set(key, interval, built)
	// A changed request runs at once, so Passing does not wait an
	// interval to judge it. A run of the old request that is in flight
	// finishes first, and the new one runs after it and replaces its
	// result.
	c.schedule.expedite(key)
	c.registered[key] = registration{identity, request, built}
}

// unregister removes every registered request that the pass did not
// expand, and deletes its series.
func (c *controller) unregister(wanted map[string]expandedRequest) {
	for key, held := range c.registered {
		if _, keep := wanted[key]; keep {
			continue
		}
		c.schedule.remove(key)
		c.mutex.Lock()
		delete(c.live, key)
		delete(c.results, key)
		delete(c.lastPass, key)
		c.readings.forgetRequest(held.request)
		c.mutex.Unlock()
		delete(c.registered, key)
	}
}

// report records one probe's result in the series, and wakes a pass to
// write the Knock's Passing condition. A result for a key that a pass
// removed is dropped.
func (c *controller) report(_ context.Context, key string, _ time.Time, result probeResult) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	request, live := c.live[key]
	if !live {
		return
	}
	c.results[key] = result
	if result.passed {
		c.lastPass[key] = c.now()
	}
	c.readings.observeRequest(request, result, c.now())
	poke(c.wake)
}

// coverage is what one pass's Knocks cover: the Ingresses they name, by
// namespace/name, and the hosts their requests reach.
type coverage struct {
	ingresses map[string]bool
	hosts     map[string]bool
}

// reportUncovered sets knock_uncovered_host for each host of an Ingress
// that no Knock names and no request reaches, unless the Ingress is
// exempt, and deletes the series of a host that is covered or gone.
func (c *controller) reportUncovered(ingresses []Ingress, covered coverage) {
	uncovered := map[uncoveredHost]bool{}
	for _, ingress := range ingresses {
		if covered.ingresses[objectKey(ingress.Metadata)] || strings.TrimSpace(ingress.Metadata.Annotations[exemptAnnotation]) != "" {
			continue
		}
		for _, host := range ingress.hosts() {
			if !covered.hosts[host] {
				uncovered[uncoveredHost{ingress.Metadata.Namespace, ingress.Metadata.Name, host}] = true
			}
		}
	}
	for held := range c.uncovered {
		if !uncovered[held] {
			c.readings.uncoveredHost.DeleteLabelValues(held.namespace, held.ingress, held.host)
		}
	}
	for host := range uncovered {
		c.readings.uncoveredHost.WithLabelValues(host.namespace, host.ingress, host.host).Set(1)
	}
	c.uncovered = uncovered
}

// writeStatus writes the Knock's status when it differs from the one
// the store holds. The status is recorded in the store before the
// write, so the write's own event wakes no pass.
func (c *controller) writeStatus(ctx context.Context, knock Knock, expanded expansion, running []expandedRequest, until time.Time) {
	next := c.statusFor(knock, expanded, running, until)
	encoded, _ := json.Marshal(next)
	held, _ := json.Marshal(knock.Status)
	if bytes.Equal(encoded, held) {
		return
	}
	c.watches[knocksResource].store.wroteStatus(objectKey(knock.Metadata), encoded)
	c.applyKnockStatus(ctx, knock.Metadata.Namespace, knock.Metadata.Name, next)
}

// applyKnockStatus writes a Knock's status, and reports whether the
// write landed. A Knock that is gone needs no status, so its 404 is not
// a fault.
func (c *controller) applyKnockStatus(ctx context.Context, namespace, name string, status KnockStatus) bool {
	subject := "knock " + namespace + "/" + name
	if err := c.client.applyStatus(ctx, knocksResource, knockKind, namespace, name, status, nil); err != nil {
		if !errors.Is(err, errNotFound) {
			c.readings.reconcileFailed(knockKind)
			c.log.fault(subject, topicStatus, "writing status: "+errorText(err))
		}
		return false
	}
	c.log.clear(subject, topicStatus)
	c.readings.wroteStatus(knockKind)
	return true
}

// errorText is an error's text for a log line or a message.
func errorText(err error) string {
	return err.Error()
}
