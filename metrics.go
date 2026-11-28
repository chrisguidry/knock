package main

// knock's metrics are on a private registry, so a scrape reads
// only what this file registers. Every series is set when the fact it
// reports happens, and a scrape reads memory only.

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const metricsPrefix = "knock_"

// The kinds a reconcile error is counted by.
const knockKind = "Knock"

// The resources the operator watches, by the name that labels their
// restarts.
var watchedResources = []string{"entrances", "knockclasses", "knocks", "ingresses"}

// requestLabels name one expanded request's series.
var requestLabels = []string{"namespace", "knock", "host", "request", "entrance", "gate"}

type metrics struct {
	registry *prometheus.Registry
	// leading and synced are what /healthz answers from: whether this
	// replica leads, and whether its watches have all listed.
	leading atomic.Bool
	synced  atomic.Bool

	passDuration    prometheus.Histogram
	reconcileErrors *prometheus.CounterVec
	watchRestarts   *prometheus.CounterVec
	leader          prometheus.Gauge
	passes          *prometheus.CounterVec
	statusWrites    *prometheus.CounterVec

	// The series that the alerts read. Each is deleted when the request,
	// the Knock, or the host it reports on goes, so an alert never fires
	// on something that no longer exists.
	requestSuccess  *prometheus.GaugeVec
	requestStatus   *prometheus.GaugeVec
	requestLastRun  *prometheus.GaugeVec
	requestLastPass *prometheus.GaugeVec
	requestDuration *prometheus.GaugeVec
	requestMisconf  *prometheus.GaugeVec
	accepted        *prometheus.GaugeVec
	interval        *prometheus.GaugeVec
	uncoveredHost   *prometheus.GaugeVec
}

func newMetrics(version string) *metrics {
	m := &metrics{
		registry: prometheus.NewRegistry(),
		passDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: metricsPrefix + "reconcile_duration_seconds",
			Help: "How long one reconcile pass over every Knock takes.",
			// A pass reads memory and writes a status only when one
			// changed, so most take about a millisecond.
			Buckets: prometheus.ExponentialBuckets(0.001, 4, 8),
		}),
		reconcileErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: metricsPrefix + "reconcile_errors_total",
			Help: "Objects whose reconcile failed, by kind.",
		}, []string{"kind"}),
		watchRestarts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: metricsPrefix + "watch_restarts_total",
			Help: "Watches that ended and opened again, by resource.",
		}, []string{"resource"}),
		leader: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: metricsPrefix + "leader",
			Help: "1 while this replica holds the Lease and does the work, and 0 while it waits as a standby.",
		}),
		passes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: metricsPrefix + "passes_total",
			Help: "Reconcile passes, by what woke them: start, event, or backstop.",
		}, []string{"cause"}),
		statusWrites: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: metricsPrefix + "status_writes_total",
			Help: "Status writes that landed, by kind. A steady operator writes one only when a result changes.",
		}, []string{"kind"}),
		requestSuccess: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricsPrefix + "request_success",
			Help: "1 when the request's last run met every expectation, and 0 when it did not.",
		}, requestLabels),
		requestStatus: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricsPrefix + "request_status_code",
			Help: "The HTTP status of the response the request's last run read, or 0 when no response arrived.",
		}, requestLabels),
		requestLastRun: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricsPrefix + "request_last_run_timestamp_seconds",
			Help: "When the request's last run finished, in seconds since the epoch.",
		}, requestLabels),
		requestLastPass: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricsPrefix + "request_last_success_timestamp_seconds",
			Help: "When the request last passed, in seconds since the epoch, or when this replica began running it, if it has not passed since.",
		}, requestLabels),
		requestDuration: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricsPrefix + "request_duration_seconds",
			Help: "How long the request's last run took, redirects and the body included.",
		}, requestLabels),
		requestMisconf: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricsPrefix + "request_config_error",
			Help: "1 when the request's last run could not be sent because of knock's configuration, such as a Secret it may not read, and 0 otherwise.",
		}, requestLabels),
		accepted: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricsPrefix + "accepted",
			Help: "1 when the Knock expanded to requests, and 0 when its Accepted condition is False.",
		}, []string{"namespace", "knock"}),
		interval: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricsPrefix + "interval_seconds",
			Help: "How often each of the Knock's requests runs.",
		}, []string{"namespace", "knock"}),
		uncoveredHost: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: metricsPrefix + "uncovered_host",
			Help: "1 for each Ingress host that no Knock covers and no knock.guid.foo/exempt annotation excuses.",
		}, []string{"namespace", "ingress", "host"}),
	}

	// build_info always holds 1, and its label is the release. This is
	// the Prometheus convention for a string value.
	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: metricsPrefix + "build_info",
		Help: "The release knock runs, as a label on a gauge that is always 1.",
	}, []string{"version"})
	buildInfo.WithLabelValues(version).Set(1)

	m.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		buildInfo,
		m.passDuration, m.reconcileErrors, m.watchRestarts, m.leader, m.passes, m.statusWrites,
		m.requestSuccess, m.requestStatus, m.requestLastRun, m.requestLastPass, m.requestDuration, m.requestMisconf,
		m.accepted, m.interval, m.uncoveredHost,
	)

	// Every counter starts at zero on the first scrape. Prometheus
	// computes a rate from two readings, and a counter that first
	// appears at 1 has no earlier reading.
	m.reconcileErrors.WithLabelValues(knockKind)
	m.statusWrites.WithLabelValues(knockKind)
	for _, cause := range []string{passStart, passEvent, passBackstop} {
		m.passes.WithLabelValues(cause)
	}
	for _, resource := range watchedResources {
		m.watchRestarts.WithLabelValues(resource)
	}
	return m
}

// observeRequest records one run of an expanded request, which finished
// at finished.
func (m *metrics) observeRequest(request expandedRequest, result probeResult, finished time.Time) {
	labels := requestLabelValues(request)
	m.requestSuccess.WithLabelValues(labels...).Set(outcomeValue(result.passed))
	m.requestMisconf.WithLabelValues(labels...).Set(outcomeValue(result.misconfigured))
	// A request knock could not send got no status, and a 0 would read
	// as a site that did not answer.
	if result.misconfigured {
		m.requestStatus.DeleteLabelValues(labels...)
	} else {
		m.requestStatus.WithLabelValues(labels...).Set(float64(result.status))
	}
	m.requestLastRun.WithLabelValues(labels...).Set(float64(finished.UnixMilli()) / 1000)
	m.requestDuration.WithLabelValues(labels...).Set(result.took.Seconds())
	if result.passed {
		m.requestLastPass.WithLabelValues(labels...).Set(float64(finished.UnixMilli()) / 1000)
	}
}

// startRequest sets a request's last success to lastPass, which its
// Knock's status held or which is when this replica began running it,
// and its last run to began. The alerts measure an outage from the last
// success, so a replica that just took the Lease carries on the outage
// its predecessor measured. A request that never finishes a run is
// stale from began.
func (m *metrics) startRequest(request expandedRequest, lastPass, began time.Time) {
	labels := requestLabelValues(request)
	m.requestLastPass.WithLabelValues(labels...).Set(float64(lastPass.UnixMilli()) / 1000)
	m.requestLastRun.WithLabelValues(labels...).Set(float64(began.UnixMilli()) / 1000)
}

// forgetRequest deletes every series of an expanded request.
func (m *metrics) forgetRequest(request expandedRequest) {
	labels := requestLabelValues(request)
	for _, vector := range []*prometheus.GaugeVec{m.requestSuccess, m.requestStatus, m.requestLastRun, m.requestLastPass, m.requestDuration, m.requestMisconf} {
		vector.DeleteLabelValues(labels...)
	}
}

func requestLabelValues(request expandedRequest) []string {
	return []string{request.Namespace, request.Knock, request.Host, request.Request.Name, request.Entrance, strconv.FormatBool(request.Request.Gate)}
}

// observeKnock records whether a Knock is accepted, and its interval
// while it runs requests, which a refused Knock does during its grace.
func (m *metrics) observeKnock(namespace, name string, accepted bool, interval time.Duration, running bool) {
	m.accepted.WithLabelValues(namespace, name).Set(outcomeValue(accepted))
	if running {
		m.interval.WithLabelValues(namespace, name).Set(interval.Seconds())
	} else {
		m.interval.DeleteLabelValues(namespace, name)
	}
}

// forgetKnock deletes a Knock's own series. Its requests' series go
// with forgetRequest.
func (m *metrics) forgetKnock(namespace, name string) {
	m.accepted.DeleteLabelValues(namespace, name)
	m.interval.DeleteLabelValues(namespace, name)
}

// forgetResults deletes the series of every request, Knock, and host,
// for a replica that stops leading.
func (m *metrics) forgetResults() {
	for _, vector := range []*prometheus.GaugeVec{m.requestSuccess, m.requestStatus, m.requestLastRun, m.requestLastPass, m.requestDuration, m.requestMisconf, m.accepted, m.interval, m.uncoveredHost} {
		vector.Reset()
	}
}

func outcomeValue(good bool) float64 {
	if good {
		return 1
	}
	return 0
}

// observePass records one reconcile pass. Every pass counts, including
// one that changed nothing, because the rate of passes shows that the
// loop runs.
func (m *metrics) observePass(took time.Duration) {
	m.passDuration.Observe(took.Seconds())
}

// reconcileFailed counts one object of kind whose reconcile failed.
func (m *metrics) reconcileFailed(kind string) {
	m.reconcileErrors.WithLabelValues(kind).Inc()
}

// watchRestarted returns the function a collectionWatch calls on each
// restart of the watch on resource.
func (m *metrics) watchRestarted(resource string) func() {
	counter := m.watchRestarts.WithLabelValues(resource)
	return counter.Inc
}

// The causes of a pass, by the label that counts them.
const (
	passStart    = "start"
	passEvent    = "event"
	passBackstop = "backstop"
)

// wroteStatus counts one status write of kind that landed.
func (m *metrics) wroteStatus(kind string) {
	m.statusWrites.WithLabelValues(kind).Inc()
}

// setSynced records whether the leader's watches have all listed.
func (m *metrics) setSynced(synced bool) {
	m.synced.Store(synced)
}

func (m *metrics) setLeader(leading bool) {
	m.leading.Store(leading)
	m.leader.Set(outcomeValue(leading))
}

func (m *metrics) handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{
		// A collector that fails breaks the scrape, so Prometheus does
		// not store a document with a gap in it.
		ErrorHandling: promhttp.HTTPErrorOnError,
	})
}

// serve listens on address and serves /metrics and /healthz until ctx
// ends. /healthz fails while this replica leads and its watches have not
// all listed. It listens before it returns, so a port that is in use is
// an error for the caller, and it returns the address it listens on.
func (m *metrics) serve(ctx context.Context, address string) (net.Addr, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/metrics", m.handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		if m.leading.Load() && !m.synced.Load() {
			http.Error(w, "this replica leads, and its watches have not all listed", http.StatusServiceUnavailable)
		}
	})
	// A client that connects and sends no headers holds a goroutine
	// until this timeout ends it.
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	context.AfterFunc(ctx, func() { _ = server.Close() })
	go func() { _ = server.Serve(listener) }()
	return listener.Addr(), nil
}
