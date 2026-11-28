package main

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// scrape reads the metrics the way Prometheus does, over HTTP, and
// returns the sample lines without the comments.
func scrape(t *testing.T, m *metrics) []string {
	t.Helper()
	address, err := m.serve(t.Context(), "127.0.0.1:0")
	mustSucceed(t, err)
	resp, err := http.Get("http://" + address.String() + "/metrics")
	mustSucceed(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	mustSucceed(t, err)
	var samples []string
	for line := range strings.Lines(string(body)) {
		if !strings.HasPrefix(line, "#") {
			samples = append(samples, strings.TrimSpace(line))
		}
	}
	return samples
}

func TestEveryCounterStartsAtZero(t *testing.T) {
	samples := scrape(t, newMetrics("2026.11.27-001"))

	for _, want := range []string{
		`knock_build_info{version="2026.11.27-001"} 1`,
		`knock_reconcile_duration_seconds_count 0`,
		`knock_reconcile_errors_total{kind="Knock"} 0`,
		`knock_status_writes_total{kind="Knock"} 0`,
		`knock_passes_total{cause="backstop"} 0`,
		`knock_watch_restarts_total{resource="ingresses"} 0`,
		`knock_watch_restarts_total{resource="entrances"} 0`,
	} {
		t.Run(want, func(t *testing.T) {
			mustMatch(t, slices.Contains(samples, want), true)
		})
	}
}

func TestEachObservationMovesItsSeries(t *testing.T) {
	m := newMetrics("dev")
	m.observePass(5 * time.Millisecond)
	m.reconcileFailed(knockKind)
	m.watchRestarted("knocks")()
	m.wroteStatus(knockKind)

	samples := scrape(t, m)

	for _, want := range []string{
		`knock_reconcile_duration_seconds_count 1`,
		`knock_reconcile_errors_total{kind="Knock"} 1`,
		`knock_watch_restarts_total{resource="knocks"} 1`,
		`knock_status_writes_total{kind="Knock"} 1`,
	} {
		t.Run(want, func(t *testing.T) {
			mustMatch(t, slices.Contains(samples, want), true)
		})
	}
}

// requestSamples lists the samples of the series whose names start with
// prefix, in the order a scrape gives them.
func requestSamples(t *testing.T, m *metrics, prefix string) []string {
	t.Helper()
	var matched []string
	for _, sample := range scrape(t, m) {
		if strings.HasPrefix(sample, prefix) {
			matched = append(matched, sample)
		}
	}
	return matched
}

var observedRequest = expandedRequest{Namespace: "example", Knock: "site", Host: "example.com", Entrance: "direct", Request: KnockRequest{Name: "home"}}

func TestARequestsRunSetsItsSeries(t *testing.T) {
	m := newMetrics("dev")

	m.startRequest(observedRequest, time.Unix(1794999000, 0), time.Unix(1794999000, 0))
	m.observeRequest(observedRequest, probeResult{status: 502, reason: "status 502, want 200", took: 250 * time.Millisecond}, time.Unix(1795000000, 500_000_000))

	labels := `{entrance="direct",gate="false",host="example.com",knock="site",namespace="example",request="home"}`
	mustMatch(t, strings.Join(requestSamples(t, m, "knock_request_"), "\n"), strings.Join([]string{
		`knock_request_config_error` + labels + ` 0`,
		`knock_request_duration_seconds` + labels + ` 0.25`,
		`knock_request_last_run_timestamp_seconds` + labels + ` 1.7950000005e+09`,
		`knock_request_last_success_timestamp_seconds` + labels + ` 1.794999e+09`,
		`knock_request_status_code` + labels + ` 502`,
		`knock_request_success` + labels + ` 0`,
	}, "\n"))
}

// A request knock could not send has no status code, so it does not read
// as a site that did not answer.
func TestAMisconfiguredRunHasNoStatusCode(t *testing.T) {
	m := newMetrics("dev")
	m.observeRequest(observedRequest, probeResult{status: 502}, time.Now())

	m.observeRequest(observedRequest, probeResult{misconfigured: true, reason: "header Authorization: no such Secret"}, time.Now())

	labels := `{entrance="direct",gate="false",host="example.com",knock="site",namespace="example",request="home"}`
	mustDeepEqual(t, requestSamples(t, m, "knock_request_status_code"), []string(nil))
	mustDeepEqual(t, requestSamples(t, m, "knock_request_config_error"), []string{`knock_request_config_error` + labels + ` 1`})
}

func TestAPassingRunMovesTheLastSuccess(t *testing.T) {
	m := newMetrics("dev")
	m.startRequest(observedRequest, time.Unix(1794999000, 0), time.Unix(1794999000, 0))

	m.observeRequest(observedRequest, probeResult{passed: true, status: 200}, time.Unix(1795000000, 0))

	labels := `{entrance="direct",gate="false",host="example.com",knock="site",namespace="example",request="home"}`
	mustDeepEqual(t, requestSamples(t, m, "knock_request_last_success"), []string{`knock_request_last_success_timestamp_seconds` + labels + ` 1.795e+09`})
}

func TestForgettingARequestDeletesEachOfItsSeries(t *testing.T) {
	m := newMetrics("dev")
	m.startRequest(observedRequest, time.Now(), time.Now())
	m.observeRequest(observedRequest, probeResult{passed: true, status: 200}, time.Now())

	m.forgetRequest(observedRequest)

	mustMatch(t, len(requestSamples(t, m, "knock_request_")), 0)
}

func TestAKnockHasAnIntervalOnlyWhileItRunsRequests(t *testing.T) {
	cases := []struct {
		name     string
		accepted bool
		running  bool
		want     []string
	}{
		{"accepted", true, true, []string{`knock_accepted{knock="site",namespace="example"} 1`, `knock_interval_seconds{knock="site",namespace="example"} 300`}},
		{"refused, in its grace", false, true, []string{`knock_accepted{knock="site",namespace="example"} 0`, `knock_interval_seconds{knock="site",namespace="example"} 300`}},
		{"refused", false, false, []string{`knock_accepted{knock="site",namespace="example"} 0`}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			m := newMetrics("dev")
			m.observeKnock("example", "site", true, 5*time.Minute, true)

			m.observeKnock("example", "site", one.accepted, 5*time.Minute, one.running)

			mustMatch(t, strings.Join(append(requestSamples(t, m, "knock_accepted"), requestSamples(t, m, "knock_interval")...), ","), strings.Join(one.want, ","))
		})
	}
}

func TestAStandbyForgetsEveryResult(t *testing.T) {
	m := newMetrics("dev")
	m.observeRequest(observedRequest, probeResult{passed: true, status: 200}, time.Now())
	m.observeKnock("example", "site", true, 5*time.Minute, true)
	m.uncoveredHost.WithLabelValues("example", "site", "example.net").Set(1)

	m.forgetResults()

	for _, prefix := range []string{"knock_request_", "knock_accepted", "knock_interval", "knock_uncovered"} {
		mustMatch(t, len(requestSamples(t, m, prefix)), 0)
	}
}

func TestMetricsServeFailsOnAPortInUse(t *testing.T) {
	m := newMetrics("dev")
	address, err := m.serve(t.Context(), "127.0.0.1:0")
	mustSucceed(t, err)

	_, err = m.serve(t.Context(), address.String())

	mustMatch(t, err != nil, true)
}

func TestHealthzFailsUntilTheLeadersWatchesHaveListed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		leading bool
		synced  bool
		code    int
	}{
		{"a standby", false, false, http.StatusOK},
		{"a leader that is still listing", true, false, http.StatusServiceUnavailable},
		{"a leader whose watches listed", true, true, http.StatusOK},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()
			m := newMetrics("dev")
			m.setLeader(one.leading)
			m.setSynced(one.synced)
			address, err := m.serve(t.Context(), "127.0.0.1:0")
			mustSucceed(t, err)

			resp, err := http.Get("http://" + address.String() + "/healthz")
			mustSucceed(t, err)
			_ = resp.Body.Close()

			mustMatch(t, resp.StatusCode, one.code)
		})
	}
}

// A request that knock began running and that never finishes a run is
// stale from when it began.
func TestStartingARequestSetsItsLastRun(t *testing.T) {
	m := newMetrics("dev")

	m.startRequest(observedRequest, time.Unix(1794000000, 0), time.Unix(1795000000, 0))

	labels := `{entrance="direct",gate="false",host="example.com",knock="site",namespace="example",request="home"}`
	mustDeepEqual(t, requestSamples(t, m, "knock_request_last_run"), []string{`knock_request_last_run_timestamp_seconds` + labels + ` 1.795e+09`})
}
