package main

import (
	"context"
	"crypto/x509"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// site is an HTTPS server that answers as a site behind a sign-in gate:
// every path shows the sign-in form, except /open, which shows the
// application, and /down, which fails.
func startSite(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open":
			fmt.Fprint(w, "the dashboard")
		case "/down":
			w.WriteHeader(http.StatusBadGateway)
		default:
			fmt.Fprint(w, `<form action="/sign-in">`)
		}
	}))
	// A probe that a test's end cuts off is not a failure to report.
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

// startSiteHarness seeds an Entrance that dials the site, the class
// sign-in-gate, and the Ingress site with the host example.com, which
// the site's certificate names. The controller trusts the site's
// certificate and runs its probe schedule.
func startSiteHarness(t *testing.T) *harness {
	t.Helper()
	site := startSite(t)
	h := startHarness(t)
	roots := x509.NewCertPool()
	roots.AddCert(site.Certificate())
	h.c.roots = roots
	h.api.create(entrancesResource, entrance("lan", EntranceSpec{Address: site.Listener.Addr().String()}))
	h.api.create(knockClassesResource, knockClass("sign-in-gate", gateRequest()))
	h.api.create(ingressesResource, ingressOf("example", "site", "example.com"))
	h.runProbes()
	return h
}

// settle waits until every registered request has a result, then runs
// a pass, as the wake that each result sends would.
func (h *harness) settle() {
	h.t.Helper()
	eventually(h.t, "every request to run", func() bool {
		h.c.mutex.Lock()
		defer h.c.mutex.Unlock()
		return len(h.c.results) == len(h.c.registered)
	})
	h.pass()
}

// samples lists the scraped samples whose names start with prefix.
func (h *harness) samples(prefix string) []string {
	h.t.Helper()
	return requestSamples(h.t, h.c.readings, prefix)
}

func gateKnock(paths ...string) Knock {
	return knockOf("example", "site", KnockSpec{IngressRef: "site", Classes: []ClassUse{{Name: "sign-in-gate", Paths: paths}}})
}

func TestAnAcceptedKnockListsItsRequests(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock("/", "/api"))

	h.pass()

	knock := h.knock("example", "site")
	accepted := conditionOf(knock, acceptedCondition)
	mustMatch(t, accepted.Status, ConditionTrue)
	mustMatch(t, accepted.Reason, reasonAccepted)
	mustMatch(t, accepted.ObservedGeneration, 1)
	mustDeepEqual(t, knock.Status.Requests, []ExpandedRequestStatus{
		{Name: "/ is behind the sign-in gate", Host: "example.com", Entrance: "lan", URL: "https://example.com/"},
		{Name: "/api is behind the sign-in gate", Host: "example.com", Entrance: "lan", URL: "https://example.com/api"},
	})
	mustDeepEqual(t, h.samples("knock_accepted"), []string{`knock_accepted{knock="site",namespace="example"} 1`})
	mustDeepEqual(t, h.samples("knock_interval"), []string{`knock_interval_seconds{knock="site",namespace="example"} 300`})
}

func TestARefusedKnockRunsNothing(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, knockOf("example", "site", KnockSpec{IngressRef: "site", Classes: []ClassUse{{Name: "missing"}}}))

	h.pass()

	knock := h.knock("example", "site")
	accepted := conditionOf(knock, acceptedCondition)
	mustMatch(t, accepted.Status, ConditionFalse)
	mustMatch(t, accepted.Reason, reasonClassNotFound)
	mustMatch(t, accepted.Message, "KnockClass missing does not exist")
	passing := conditionOf(knock, passingCondition)
	mustMatch(t, passing.Status, ConditionUnknown)
	mustMatch(t, passing.Reason, reasonNotAccepted)
	mustMatch(t, len(knock.Status.Requests), 0)
	mustMatch(t, len(h.c.registered), 0)
	mustDeepEqual(t, h.samples("knock_accepted"), []string{`knock_accepted{knock="site",namespace="example"} 0`})
	mustMatch(t, len(h.samples("knock_interval")), 0)
}

func TestAKnockPassesWhenEveryRequestPasses(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock("/", "/api"))
	h.pass()
	mustMatch(t, conditionOf(h.knock("example", "site"), passingCondition).Reason, reasonNotRunYet)

	h.settle()

	passing := conditionOf(h.knock("example", "site"), passingCondition)
	mustMatch(t, passing.Status, ConditionTrue)
	mustMatch(t, passing.Message, "all 2 requests passed")
	labels := `{entrance="lan",gate="true",host="example.com",knock="site",namespace="example",request="/ is behind the sign-in gate"}`
	mustMatch(t, slices.Contains(h.samples("knock_request_success"), "knock_request_success"+labels+" 1"), true)
	mustMatch(t, slices.Contains(h.samples("knock_request_status_code"), "knock_request_status_code"+labels+" 200"), true)
	mustMatch(t, slices.Contains(h.samples("knock_request_last_run_timestamp_seconds"), fmt.Sprintf("knock_request_last_run_timestamp_seconds%s %g", labels, float64(h.clock.now().Unix()))), true)
}

// A request that has never passed measures its outage from when knock
// began running it, so a new request, or a new leader, does not page on
// its first failure.
func TestARequestThatNeverPassedCountsFromItsStart(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock("/down"))
	started := h.clock.now()
	h.pass()
	h.clock.advance(time.Minute)

	h.settle()

	labels := `{entrance="lan",gate="true",host="example.com",knock="site",namespace="example",request="/down is behind the sign-in gate"}`
	mustDeepEqual(t, h.samples("knock_request_last_success"), []string{fmt.Sprintf("knock_request_last_success_timestamp_seconds%s %g", labels, float64(started.Unix()))})
}

func TestAFailedRequestIsNamedInPassing(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock("/", "/open", "/down"))
	h.pass()

	h.settle()

	passing := conditionOf(h.knock("example", "site"), passingCondition)
	mustMatch(t, passing.Status, ConditionFalse)
	mustMatch(t, passing.Reason, reasonRequestsFailed)
	mustMatch(t, passing.Message, "2 of 3 requests failed\n"+
		`/open is behind the sign-in gate on example.com through lan: body does not contain "<form"`+"\n"+
		"/down is behind the sign-in gate on example.com through lan: status 502, want 200; body does not contain \"<form\"")
	labels := `{entrance="lan",gate="true",host="example.com",knock="site",namespace="example",request="/open is behind the sign-in gate"}`
	mustMatch(t, slices.Contains(h.samples("knock_request_success"), "knock_request_success"+labels+" 0"), true)
	mustMatch(t, slices.Contains(h.samples("knock_request_status_code"), "knock_request_status_code"+labels+" 200"), true)
}

func TestASteadyPassWritesNoStatus(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock())
	h.pass()
	h.settle()
	h.pass()
	written := h.samples("knock_status_writes_total")

	h.clock.advance(time.Minute)
	h.pass()

	mustDeepEqual(t, h.samples("knock_status_writes_total"), written)
}

func TestAChangedClassExpandsTheKnockAgain(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock())
	h.pass()
	h.settle()

	h.api.update(knockClassesResource, "", "sign-in-gate", func(object map[string]any) {
		object["spec"].(map[string]any)["requests"].([]any)[0].(map[string]any)["name"] = "{{.Path}} asks for a password"
	})
	h.pass()

	mustDeepEqual(t, h.knock("example", "site").Status.Requests, []ExpandedRequestStatus{
		{Name: "/ asks for a password", Host: "example.com", Entrance: "lan", URL: "https://example.com/"},
	})
	h.settle()
	mustDeepEqual(t, requestNamesIn(h.samples("knock_request_success")), []string{"/ asks for a password"})
}

// requestNamesIn lists the request label of each sample.
func requestNamesIn(samples []string) []string {
	var names []string
	for _, sample := range samples {
		_, rest, _ := strings.Cut(sample, `request="`)
		name, _, _ := strings.Cut(rest, `"`)
		names = append(names, name)
	}
	return names
}

func TestAChangedIngressOrEntranceExpandsTheKnockAgain(t *testing.T) {
	cases := []struct {
		name   string
		change func(h *harness)
		want   []ExpandedRequestStatus
	}{
		{"a host added to the Ingress", func(h *harness) {
			h.api.update(ingressesResource, "example", "site", func(object map[string]any) {
				spec := object["spec"].(map[string]any)
				spec["rules"] = append(spec["rules"].([]any), map[string]any{"host": "www.example.com"})
			})
		}, []ExpandedRequestStatus{
			{Name: "/ is behind the sign-in gate", Host: "example.com", Entrance: "lan", URL: "https://example.com/"},
			{Name: "/ is behind the sign-in gate", Host: "www.example.com", Entrance: "lan", URL: "https://www.example.com/"},
		}},
		{"an Entrance added", func(h *harness) {
			h.api.create(entrancesResource, entrance("direct", EntranceSpec{}))
		}, []ExpandedRequestStatus{
			{Name: "/ is behind the sign-in gate", Host: "example.com", Entrance: "direct", URL: "https://example.com/"},
			{Name: "/ is behind the sign-in gate", Host: "example.com", Entrance: "lan", URL: "https://example.com/"},
		}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			h := startSiteHarness(t)
			h.api.create(knocksResource, gateKnock())
			h.pass()

			one.change(h)
			h.pass()

			mustDeepEqual(t, h.knock("example", "site").Status.Requests, one.want)
		})
	}
}

func TestARemovedRequestLosesItsSeries(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock("/", "/api"))
	h.pass()
	h.settle()

	h.api.update(knocksResource, "example", "site", func(object map[string]any) {
		object["spec"].(map[string]any)["classes"] = []any{map[string]any{"name": "sign-in-gate", "paths": []any{"/"}}}
	})
	h.pass()

	mustDeepEqual(t, requestNamesIn(h.samples("knock_request_success")), []string{"/ is behind the sign-in gate"})
	mustMatch(t, len(h.samples("knock_request_status_code")), 1)
	mustMatch(t, len(h.samples("knock_request_last_run_timestamp_seconds")), 1)
	mustMatch(t, len(h.samples("knock_request_last_success_timestamp_seconds")), 1)
	mustMatch(t, len(h.samples("knock_request_duration_seconds")), 1)
}

func TestADeletedKnockLosesEverySeries(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock("/", "/api"))
	h.pass()
	h.settle()

	h.api.delete(knocksResource, "example", "site")
	h.pass()

	for _, prefix := range []string{"knock_request_", "knock_accepted", "knock_interval"} {
		mustDeepEqual(t, h.samples(prefix), []string(nil))
	}
	mustMatch(t, len(h.c.registered), 0)
}

// A run that finishes after a pass removed its request reports to a key
// that is no longer live, and its series stay gone.
func TestALateResultForARemovedRequestSetsNoSeries(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock())
	h.pass()
	key := ""
	for registered := range h.c.registered {
		key = registered
	}
	h.api.delete(knocksResource, "example", "site")
	h.pass()

	h.c.report(t.Context(), key, h.clock.now(), probeResult{passed: true, status: 200})

	mustDeepEqual(t, h.samples("knock_request_"), []string(nil))
}

func TestUncoveredHosts(t *testing.T) {
	cases := []struct {
		name  string
		seed  func(h *harness)
		hosts []string
	}{
		{"an Ingress no Knock names", func(h *harness) {}, []string{
			`knock_uncovered_host{host="example.com",ingress="site",namespace="example"} 1`,
			`knock_uncovered_host{host="www.example.com",ingress="site",namespace="example"} 1`,
		}},
		{"a Knock that names the Ingress", func(h *harness) {
			h.api.create(knocksResource, gateKnock())
		}, nil},
		{"a Knock that names the Ingress covers it even while refused", func(h *harness) {
			h.api.create(knocksResource, knockOf("example", "site", KnockSpec{IngressRef: "site", Classes: []ClassUse{{Name: "missing"}}}))
		}, nil},
		{"a Knock elsewhere whose request reaches one host", func(h *harness) {
			h.api.create(knocksResource, knockOf("monitoring", "www", KnockSpec{Requests: []KnockRequest{{Name: "home", URL: "https://www.example.com/"}}}))
		}, []string{
			`knock_uncovered_host{host="example.com",ingress="site",namespace="example"} 1`,
		}},
		{"an exempt Ingress", func(h *harness) {
			h.api.update(ingressesResource, "example", "site", func(object map[string]any) {
				object["metadata"].(map[string]any)["annotations"] = map[string]any{exemptAnnotation: "LAN-only, behind the VPN"}
			})
		}, nil},
		{"an exemption with no reason excuses nothing", func(h *harness) {
			h.api.update(ingressesResource, "example", "site", func(object map[string]any) {
				object["metadata"].(map[string]any)["annotations"] = map[string]any{exemptAnnotation: " "}
			})
		}, []string{
			`knock_uncovered_host{host="example.com",ingress="site",namespace="example"} 1`,
			`knock_uncovered_host{host="www.example.com",ingress="site",namespace="example"} 1`,
		}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			h := startSiteHarness(t)
			h.api.update(ingressesResource, "example", "site", func(object map[string]any) {
				object["spec"] = map[string]any{"rules": []any{map[string]any{"host": "example.com"}, map[string]any{"host": "www.example.com"}, map[string]any{}, map[string]any{"host": "*.example.com"}}}
			})

			one.seed(h)
			h.pass()

			mustDeepEqual(t, h.samples("knock_uncovered_host"), one.hosts)
		})
	}
}

func TestACoveredOrDeletedIngressLosesItsUncoveredSeries(t *testing.T) {
	cases := []struct {
		name   string
		change func(h *harness)
	}{
		{"a Knock arrives", func(h *harness) { h.api.create(knocksResource, gateKnock()) }},
		{"the Ingress goes", func(h *harness) { h.api.delete(ingressesResource, "example", "site") }},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			h := startSiteHarness(t)
			h.pass()
			mustMatch(t, len(h.samples("knock_uncovered_host")), 1)

			one.change(h)
			h.pass()

			mustDeepEqual(t, h.samples("knock_uncovered_host"), []string(nil))
		})
	}
}

func TestAStatusWriteThatFailsIsCountedAndLogged(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock())
	h.api.refuse("PATCH", knocksResource.path("example", "site")+"/status", http.StatusForbidden)

	h.pass()

	mustMatch(t, slices.Contains(h.samples("knock_reconcile_errors_total"), `knock_reconcile_errors_total{kind="Knock"} 1`), true)
	mustMatch(t, strings.HasPrefix(h.log.lines()[0], "knock example/site: writing status: "), true)
}

func TestARunningControllerProbesAndStopsCleanly(t *testing.T) {
	site := startSite(t)
	api := startFakeKube(t)
	api.create(entrancesResource, entrance("lan", EntranceSpec{Address: site.Listener.Addr().String(), TLSVerify: new(false)}))
	api.create(knocksResource, knockOf("example", "site", KnockSpec{Requests: []KnockRequest{{Name: "home", URL: "https://example.com/", Response: ResponseExpectation{Status: []int32{200}}}}}))
	readings := newMetrics("dev")
	c := newController(settings{namespace: "knock", probeConcurrency: 1}, api.client, readings, time.Now, &syncBuffer{})
	c.backstop = 10 * time.Millisecond
	ctx, stop := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	go func() { stopped <- c.run(ctx) }()

	eventually(t, "the Knock to pass", func() bool {
		var knock Knock
		api.read(knocksResource, "example", "site", &knock)
		return conditionOf(knock, passingCondition).Status == ConditionTrue
	})
	stop()

	mustSucceed(t, receive(t, stopped))
	mustDeepEqual(t, requestSamples(t, readings, "knock_request_"), []string(nil))
}

// brokenKnock has a class that is neither a name nor an object, which
// the schema cannot refuse and knock cannot decode.
func brokenKnock() map[string]any {
	return map[string]any{
		"apiVersion": "knock.guid.foo/v1", "kind": "Knock",
		"metadata": map[string]any{"namespace": "example", "name": "broken"},
		"spec":     map[string]any{"classes": []any{42}},
	}
}

// waitForRejection waits until the Knock store has left out the Knock
// under key.
func (h *harness) waitForRejection(key string) {
	h.t.Helper()
	eventually(h.t, "the store to reject "+key, func() bool {
		_, rejected := h.c.watches[knocksResource].store.rejections()[key]
		return rejected
	})
}

// A Knock that does not decode is refused on its own status and in
// knock_accepted, and the other Knocks run.
func TestAKnockThatDoesNotDecodeIsRefused(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, brokenKnock())
	h.api.create(knocksResource, gateKnock())
	h.waitForRejection("example/broken")

	h.pass()

	var broken struct {
		Status KnockStatus `json:"status"`
	}
	h.api.read(knocksResource, "example", "broken", &broken)
	accepted, _ := findCondition(broken.Status.Conditions, acceptedCondition)
	mustMatch(t, accepted.Status, ConditionFalse)
	mustMatch(t, accepted.Reason, reasonInvalidSpec)
	mustMatch(t, accepted.Message, "the Knock does not decode: json: cannot unmarshal number into Go value of type main.plain")
	mustMatch(t, slices.Contains(h.samples("knock_accepted"), `knock_accepted{knock="broken",namespace="example"} 0`), true)
	mustMatch(t, conditionOf(h.knock("example", "site"), acceptedCondition).Status, ConditionTrue)
}

func TestAnUndecodableKnocksStatusIsWrittenOnce(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, brokenKnock())
	h.waitForRejection("example/broken")
	h.pass()
	written := h.samples("knock_status_writes_total")

	h.pass()

	mustDeepEqual(t, h.samples("knock_status_writes_total"), written)
}

func TestAFixedOrDeletedUndecodableKnockLeavesNoRefusal(t *testing.T) {
	cases := []struct {
		name   string
		change func(h *harness)
		want   []string
	}{
		{"fixed", func(h *harness) {
			h.api.update(knocksResource, "example", "broken", func(object map[string]any) {
				object["spec"] = map[string]any{"ingressRef": "site", "classes": []any{"sign-in-gate"}}
			})
		}, []string{`knock_accepted{knock="broken",namespace="example"} 1`}},
		{"deleted", func(h *harness) { h.api.delete(knocksResource, "example", "broken") }, nil},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			h := startSiteHarness(t)
			h.api.create(knocksResource, brokenKnock())
			h.waitForRejection("example/broken")
			h.pass()

			one.change(h)
			eventually(t, "the store to drop the rejection", func() bool {
				_, rejected := h.c.watches[knocksResource].store.rejections()["example/broken"]
				return !rejected
			})
			h.pass()

			mustDeepEqual(t, h.samples("knock_accepted"), one.want)
		})
	}
}

func TestAStatusWriteThatRecoversIsLogged(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock())
	path := knocksResource.path("example", "site") + "/status"
	h.api.refuse("PATCH", path, http.StatusForbidden)
	h.pass()

	h.api.allow("PATCH", path)
	h.pass()

	mustMatch(t, h.log.lines()[1], "knock example/site: status recovered")
	mustMatch(t, conditionOf(h.knock("example", "site"), acceptedCondition).Status, ConditionTrue)
}

func TestARunWhoseFirstListCannotWorkReturnsTheError(t *testing.T) {
	api := startFakeKube(t)
	api.refuse("GET", entrancesResource.path("", ""), http.StatusNotFound)
	c := newController(settings{namespace: "knock", probeConcurrency: 1}, api.client, newMetrics("dev"), time.Now, &syncBuffer{})

	err := c.run(t.Context())

	mustMatch(t, strings.HasPrefix(errorText(err), "listing entrances.knock.guid.foo: "), true)
}

func TestARunStoppedWhileItsFirstListIsRefusedIsNotAFault(t *testing.T) {
	api := startFakeKube(t)
	api.refuse("GET", entrancesResource.path("", ""), http.StatusForbidden)
	c := newController(settings{namespace: "knock", probeConcurrency: 1}, api.client, newMetrics("dev"), time.Now, &syncBuffer{})
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()

	mustSucceed(t, c.run(ctx))
}

// A changed request runs at once, not an interval later: the harness's
// clock never moves, so only a run made due at once reaches settle.
func TestAChangedRequestRunsAtOnce(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock("/open"))
	h.pass()
	h.settle()
	mustMatch(t, conditionOf(h.knock("example", "site"), passingCondition).Status, ConditionFalse)

	h.api.update(knockClassesResource, "", "sign-in-gate", func(object map[string]any) {
		request := object["spec"].(map[string]any)["requests"].([]any)[0].(map[string]any)
		request["response"].(map[string]any)["bodyContains"] = "dashboard"
	})
	h.pass()
	h.settle()

	mustMatch(t, conditionOf(h.knock("example", "site"), passingCondition).Status, ConditionTrue)
}

// A failing request keeps its last success in the Knock's status, and a
// new leader starts the request's series from it, so an outage that a
// failover interrupts keeps its age and its pages.
func TestANewLeaderCarriesOnAnOutage(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock("/down"))
	started := h.clock.now()
	h.pass()
	h.settle()
	mustMatch(t, h.knock("example", "site").Status.Requests[0].LastSuccess, timestamp(started))

	h.clock.advance(20 * time.Minute)
	h.restart()
	h.pass()

	labels := `{entrance="lan",gate="true",host="example.com",knock="site",namespace="example",request="/down is behind the sign-in gate"}`
	mustDeepEqual(t, h.samples("knock_request_last_success"), []string{fmt.Sprintf("knock_request_last_success_timestamp_seconds%s %g", labels, float64(started.Unix()))})
}

// A request that passes holds no last success in the status, so its
// passing runs write nothing.
func TestAPassingRequestHoldsNoLastSuccessInTheStatus(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock())
	h.pass()

	h.settle()

	mustMatch(t, h.knock("example", "site").Status.Requests[0].LastSuccess, "")
}

// A Knock that was accepted and is now refused keeps running the
// requests it last expanded to for the grace, with Accepted False, and
// then stops.
func TestARefusedKnockRunsItsLastRequestsForTheGrace(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, gateKnock())
	h.pass()
	h.settle()

	h.api.delete(knockClassesResource, "", "sign-in-gate")
	h.pass()

	accepted := conditionOf(h.knock("example", "site"), acceptedCondition)
	mustMatch(t, accepted.Status, ConditionFalse)
	mustMatch(t, accepted.Message, "KnockClass sign-in-gate does not exist; the 1 requests it last accepted run until "+timestamp(h.clock.now().Add(refusalGrace)))
	mustMatch(t, conditionOf(h.knock("example", "site"), passingCondition).Status, ConditionTrue)
	mustMatch(t, len(h.samples("knock_request_success")), 1)
	mustMatch(t, len(h.samples("knock_interval_seconds")), 1)
	mustDeepEqual(t, h.samples("knock_accepted"), []string{`knock_accepted{knock="site",namespace="example"} 0`})

	h.clock.advance(refusalGrace)
	h.pass()

	mustMatch(t, len(h.samples("knock_request_success")), 0)
	mustMatch(t, len(h.samples("knock_interval_seconds")), 0)
	mustMatch(t, conditionOf(h.knock("example", "site"), passingCondition).Reason, reasonNotAccepted)
}

// A Knock refused from its first pass has nothing to keep running.
func TestAKnockNeverAcceptedRunsNothingDuringTheGrace(t *testing.T) {
	h := startSiteHarness(t)
	h.api.create(knocksResource, knockOf("example", "site", KnockSpec{IngressRef: "site", Classes: []ClassUse{{Name: "missing"}}}))

	h.pass()

	mustMatch(t, len(h.c.registered), 0)
}

func TestASkipOfAMissingEntranceIsNotedNotRefused(t *testing.T) {
	h := startSiteHarness(t)
	knock := gateKnock()
	knock.Spec.SkipEntrances = map[string]string{"gone": "the proxy was retired"}
	h.api.create(knocksResource, knock)

	h.pass()

	accepted := conditionOf(h.knock("example", "site"), acceptedCondition)
	mustMatch(t, accepted.Status, ConditionTrue)
	mustMatch(t, accepted.Message, "1 requests; skipEntrances names Entrance gone, which does not exist")
}
