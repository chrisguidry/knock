package main

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// probeTarget answers the paths the http probe tests request, and
// records each path it answers.
type probeTarget struct {
	mutex sync.Mutex
	paths []string
	// plain is the plain HTTP server's URL, for a redirect from https
	// to http.
	plain string
}

func (target *probeTarget) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	target.mutex.Lock()
	target.paths = append(target.paths, r.URL.Path)
	target.mutex.Unlock()
	switch r.URL.Path {
	case "/":
		fmt.Fprint(w, "Welcome to example.com")
	case "/moved":
		http.Redirect(w, r, "https://example.com/", http.StatusMovedPermanently)
	case "/tagged":
		w.Header().Add("X-Tag", "first")
		w.Header().Add("X-Tag", "second")
	case "/sign-in":
		http.Redirect(w, r, "/echo", http.StatusFound)
	case "/absolute":
		http.Redirect(w, r, "http://"+localAddress(r)+"/echo", http.StatusFound)
	case "/elsewhere":
		// localhost reaches this same server under another host name.
		http.Redirect(w, r, "http://localhost:"+localPort(r)+"/echo?code=secret", http.StatusFound)
	case "/downgrade":
		http.Redirect(w, r, target.plain+"/echo", http.StatusFound)
	case "/userinfo":
		http.Redirect(w, r, "http://user:hunter2@localhost:"+localPort(r)+"/broken", http.StatusFound)
	case "/loop":
		http.Redirect(w, r, "/loop?state=secret", http.StatusFound)
	case "/session":
		if _, err := r.Cookie("session"); err != nil {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "1"})
			http.Redirect(w, r, "/session", http.StatusFound)
			return
		}
		fmt.Fprint(w, "signed in")
	case "/broken":
		w.WriteHeader(http.StatusBadGateway)
	case "/echo":
		fmt.Fprintf(w, "host=%s authorization=%s token=%s|", r.Host, r.Header.Get("Authorization"), r.Header.Get("X-Probe-Token"))
	case "/cross":
		http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusFound)
	case "/large":
		fmt.Fprint(w, strings.Repeat("a", bodyLimit), "Welcome")
	case "/slow":
		<-r.Context().Done()
	case "/stalled":
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
}

// localAddress is the address the server answered on, so a redirect
// can name this server absolutely.
func localAddress(r *http.Request) string {
	return r.Context().Value(http.LocalAddrContextKey).(net.Addr).String()
}

func localPort(r *http.Request) string {
	_, port, _ := net.SplitHostPort(localAddress(r))
	return port
}

func (target *probeTarget) requested() string {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	return strings.Join(target.paths, ",")
}

type httpProbeHarness struct {
	target *probeTarget
	api    *fakeKube
	// urls replaces {http} and {https} in a case with the servers'
	// addresses.
	urls  *strings.Replacer
	roots *x509.CertPool
	// secure is the HTTPS server's address, host:port, for an Entrance
	// that dials it in place of a request's host.
	secure string
}

// elsewhere is a second HTTPS server, for a redirect to another host. It
// shares httptest's certificate, and it names itself in every answer,
// so a test tells which server a hop reached.
func startElsewhere(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "elsewhere host=%s", r.Host)
	}))
	t.Cleanup(server.Close)
	return server
}

// startProbeTargets serves one probeTarget over HTTP and over HTTPS,
// and starts a fake API server with a Secret for header values.
func startProbeTargets(t *testing.T) *httpProbeHarness {
	t.Helper()
	target := &probeTarget{}
	plain := httptest.NewServer(target)
	t.Cleanup(plain.Close)
	target.plain = plain.URL
	secure := httptest.NewUnstartedServer(target)
	// A rejected handshake is the outcome some tests want, and the
	// server's log line for it is noise.
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.StartTLS()
	t.Cleanup(secure.Close)
	roots := x509.NewCertPool()
	roots.AddCert(secure.Certificate())

	api := startFakeKube(t)
	api.create(secretsResource, secretWith("example", "probe-token", map[string][]byte{"header": []byte("Bearer abc")}))
	return &httpProbeHarness{
		target: target,
		api:    api,
		urls:   strings.NewReplacer("{http}", plain.URL, "{https}", secure.URL, "{localhost}", strings.Replace(plain.URL, "127.0.0.1", "localhost", 1)),
		roots:  roots,
		secure: secure.Listener.Addr().String(),
	}
}

// prober builds the prober for one request in the namespace example,
// through an Entrance with spec, with the servers' addresses filled in.
func (h *httpProbeHarness) prober(request KnockRequest, spec EntranceSpec, roots *x509.CertPool) *httpProber {
	request.URL = h.urls.Replace(request.URL)
	return newHTTPProber(expandedRequest{Namespace: "example", Knock: "site", Entrance: "direct", EntranceSpec: spec, Request: request}, h.api.client, roots)
}

// outcome is a result without its duration, which no test can know.
func outcome(result probeResult) probeResult {
	result.took = 0
	return result
}

func secretHeader(name, secret, key string) RequestHeader {
	return RequestHeader{Name: name, ValueFrom: &HeaderValueSource{SecretKeySelector{Name: secret, Key: key}}}
}

func TestHTTPProbeResults(t *testing.T) {
	cases := []struct {
		name    string
		request KnockRequest
		status  int
		reason  string
	}{
		{"a request that names no status fails a 5xx",
			KnockRequest{URL: "{http}/broken"}, 502, "status 502, want 2xx or 3xx"},
		{"a request that names no status passes a 3xx",
			KnockRequest{URL: "{http}/moved"}, 301, ""},
		{"status in the list",
			KnockRequest{URL: "{http}/", Response: ResponseExpectation{Status: []int32{200, 401}}}, 200, ""},
		{"status outside the list",
			KnockRequest{URL: "{http}/broken", Response: ResponseExpectation{Status: []int32{200, 401}}},
			502, "status 502, want 200 or 401"},
		{"status outside a list of three",
			KnockRequest{URL: "{http}/broken", Response: ResponseExpectation{Status: []int32{200, 204, 401}}},
			502, "status 502, want 200, 204, or 401"},
		{"a redirect that is not followed is the response the request reads",
			KnockRequest{URL: "{http}/moved", Response: ResponseExpectation{
				Status:  []int32{301},
				Headers: map[string]string{"Location": "https://example.com/"}}}, 301, ""},
		{"redirect is followed when the request asks",
			KnockRequest{URL: "{http}/sign-in", FollowRedirects: true,
				Headers:  []RequestHeader{{Name: "Host", Value: "example.com"}},
				Response: ResponseExpectation{Status: []int32{200}, BodyContains: "host=example.com"}}, 200, ""},
		{"an absolute redirect drops the Host header",
			KnockRequest{URL: "{http}/absolute", FollowRedirects: true,
				Headers:  []RequestHeader{{Name: "Host", Value: "example.com"}},
				Response: ResponseExpectation{BodyContains: "host=127.0.0.1"}}, 200, ""},
		{"headers stay off a redirect to another host",
			KnockRequest{URL: "{http}/elsewhere", FollowRedirects: true,
				Headers:  []RequestHeader{{Name: "X-Probe-Token", Value: "abc"}, secretHeader("Authorization", "probe-token", "header")},
				Response: ResponseExpectation{BodyContains: "authorization= token=|"}}, 200, ""},
		{"a redirect from https to http is refused, with the status that asked for it",
			KnockRequest{URL: "{https}/downgrade", FollowRedirects: true},
			302, "refused to follow a redirect from https to http, at {http}/echo"},
		{"a redirect loop names where it stopped, without the query",
			KnockRequest{URL: "{http}/loop", FollowRedirects: true},
			302, "stopped after 10 redirects, at {http}/loop"},
		{"a password in a redirect stays out of the reason, which names where the request landed",
			KnockRequest{URL: "{http}/userinfo", FollowRedirects: true, Response: ResponseExpectation{Status: []int32{200}}},
			502, "status 502, want 200, at {localhost}/broken"},
		{"a cookie set on a redirect comes back on the next hop",
			KnockRequest{URL: "{http}/session", FollowRedirects: true, Response: ResponseExpectation{BodyContains: "signed in"}}, 200, ""},
		{"redirect is the answer unless the request asks to follow it",
			KnockRequest{URL: "{http}/sign-in", Response: ResponseExpectation{Status: []int32{200}}},
			302, "status 302, want 200"},
		{"header differs",
			KnockRequest{URL: "{http}/moved", Response: ResponseExpectation{
				Headers: map[string]string{"Location": "https://example.net/"}}},
			301, `header Location is "https://example.com/", want "https://example.net/"`},
		{"header is missing",
			KnockRequest{URL: "{http}/", Response: ResponseExpectation{
				Headers: map[string]string{"Location": "https://example.com/"}}},
			200, `header Location is missing, want "https://example.com/"`},
		{"header repeated, the expected value is the second",
			KnockRequest{URL: "{http}/tagged", Response: ResponseExpectation{
				Headers: map[string]string{"x-tag": "second"}}}, 200, ""},
		{"header repeated, the expected value is the first",
			KnockRequest{URL: "{http}/tagged", Response: ResponseExpectation{
				Headers: map[string]string{"X-Tag": "first"}}}, 200, ""},
		{"header repeated, the expected value is neither",
			KnockRequest{URL: "{http}/tagged", Response: ResponseExpectation{
				Headers: map[string]string{"X-Tag": "third"}}},
			200, `header X-Tag has values "first", "second", want "third"`},
		{"body contains the text",
			KnockRequest{URL: "{http}/", Response: ResponseExpectation{BodyContains: "Welcome"}}, 200, ""},
		{"body lacks the text",
			KnockRequest{URL: "{http}/", Response: ResponseExpectation{BodyContains: "Goodbye"}},
			200, `body does not contain "Goodbye"`},
		{"text past the first MiB",
			KnockRequest{URL: "{http}/large", Response: ResponseExpectation{BodyContains: "Welcome"}},
			200, `the first 1 MiB of the body does not contain "Welcome"`},
		{"Host and a Secret header are sent",
			KnockRequest{URL: "{http}/echo",
				Headers:  []RequestHeader{{Name: "host", Value: "example.com"}, secretHeader("Authorization", "probe-token", "header")},
				Response: ResponseExpectation{BodyContains: "host=example.com authorization=Bearer abc"}}, 200, ""},
		{"certificate is trusted",
			KnockRequest{URL: "{https}/", Response: ResponseExpectation{Status: []int32{200}}}, 200, ""},
		{"every failed expectation is reported",
			KnockRequest{URL: "{http}/moved", Response: ResponseExpectation{
				Status:       []int32{200},
				Headers:      map[string]string{"Location": "https://example.net/", "X-Missing": "yes"},
				BodyContains: "Welcome"}},
			301, `status 301, want 200; ` +
				`header Location is "https://example.com/", want "https://example.net/"; ` +
				`header X-Missing is missing, want "yes"; ` +
				`body does not contain "Welcome"`},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			h := startProbeTargets(t)
			p := h.prober(one.request, EntranceSpec{}, h.roots)

			result := p.probe(t.Context())

			mustMatch(t, outcome(result), probeResult{passed: one.reason == "", status: one.status, reason: h.urls.Replace(one.reason)})
		})
	}
}

func TestHTTPProbeTimesTheRequest(t *testing.T) {
	h := startProbeTargets(t)

	result := h.prober(KnockRequest{URL: "{http}/"}, EntranceSpec{}, h.roots).probe(t.Context())

	mustMatch(t, result.took > 0, true)
}

func TestHTTPProbeGivesUpOnATargetThatDoesNotAnswer(t *testing.T) {
	h := startProbeTargets(t)
	p := h.prober(KnockRequest{URL: "{http}/slow"}, EntranceSpec{}, h.roots)
	p.timeout = 50 * time.Millisecond

	result := p.probe(t.Context())

	mustMatch(t, outcome(result), probeResult{reason: "no answer within 50ms"})
}

// A site that sends its headers and then stalls has not answered, so
// a gate request to it lands in KnockDown, not in KnockAnsweredOpen,
// which reads any status from 200 to 399 as an open gate.
func TestHTTPProbeCountsAStalledBodyAsNoAnswer(t *testing.T) {
	h := startProbeTargets(t)
	p := h.prober(KnockRequest{URL: "{http}/stalled", Response: ResponseExpectation{BodyContains: "Sign in"}}, EntranceSpec{}, h.roots)
	p.timeout = 50 * time.Millisecond

	result := p.probe(t.Context())

	mustMatch(t, outcome(result), probeResult{reason: "no answer within 50ms"})
}

// The probe trusts no root here, so only an Entrance that turns
// verification off reaches the HTTPS server.
func TestHTTPProbeVerifiesTheCertificateUnlessTheEntranceTurnsItOff(t *testing.T) {
	off, on := false, true
	cases := []struct {
		name   string
		verify *bool
		status int
		reason string
	}{
		{"default", nil, 0, "tls: failed to verify certificate: x509: certificate signed by unknown authority"},
		{"on", &on, 0, "tls: failed to verify certificate: x509: certificate signed by unknown authority"},
		{"off", &off, 200, ""},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			h := startProbeTargets(t)
			p := h.prober(KnockRequest{URL: "{https}/"}, EntranceSpec{TLSVerify: one.verify}, x509.NewCertPool())

			result := p.probe(t.Context())

			mustMatch(t, outcome(result), probeResult{passed: one.reason == "", status: one.status, reason: one.reason})
		})
	}
}

// httptest's certificate names example.com, so a request to
// https://example.com/ through an Entrance whose address is the TLS
// server verifies only when the server name stays example.com, and the
// echo shows the Host header did too.
func TestAnEntranceAddressKeepsTheHostAndTheServerName(t *testing.T) {
	cases := []struct {
		name    string
		address func(h *httpProbeHarness) string
	}{
		{"host:port", func(h *httpProbeHarness) string { return h.secure }},
		{"a host takes the URL's port", func(h *httpProbeHarness) string { host, _, _ := net.SplitHostPort(h.secure); return host }},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			h := startProbeTargets(t)
			_, port, _ := net.SplitHostPort(h.secure)
			request := KnockRequest{
				URL:      "https://example.com:" + port + "/echo",
				Response: ResponseExpectation{Status: []int32{200}, BodyContains: "host=example.com:" + port},
			}

			result := h.prober(request, EntranceSpec{Address: one.address(h)}, h.roots).probe(t.Context())

			mustMatch(t, outcome(result), probeResult{passed: true, status: 200})
		})
	}
}

// A hop to the request's own host goes through the Entrance, whether
// its Location is relative or absolute. Only the Entrance reaches the
// test's server for example.com, so a hop that resolved example.com
// would fail.
func TestARedirectToTheSameHostGoesThroughTheEntrance(t *testing.T) {
	cases := []struct {
		name string
		path string
		body string
	}{
		{"a relative Location", "/sign-in", "host=example.com authorization="},
		{"an absolute Location", "/moved", "Welcome to example.com"},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			h := startProbeTargets(t)
			request := KnockRequest{
				URL:             "https://example.com" + one.path,
				FollowRedirects: true,
				Response:        ResponseExpectation{Status: []int32{200}, BodyContains: one.body},
			}

			result := h.prober(request, EntranceSpec{Address: h.secure}, h.roots).probe(t.Context())

			mustMatch(t, outcome(result), probeResult{passed: true, status: 200})
		})
	}
}

// A hop to another host resolves that host. Through the Entrance it
// would reach the first server, which does not answer "elsewhere".
func TestARedirectToAnotherHostResolvesItNormally(t *testing.T) {
	h := startProbeTargets(t)
	elsewhere := startElsewhere(t)
	request := KnockRequest{
		URL:             "https://example.com/cross?to=" + url.QueryEscape(elsewhere.URL+"/sign-in"),
		FollowRedirects: true,
		Response:        ResponseExpectation{Status: []int32{200}, BodyContains: "elsewhere host=" + elsewhere.Listener.Addr().String()},
	}

	result := h.prober(request, EntranceSpec{Address: h.secure}, h.roots).probe(t.Context())

	mustMatch(t, outcome(result), probeResult{passed: true, status: 200})
}

func TestAnEntranceAddressThatIsNotAHostFails(t *testing.T) {
	h := startProbeTargets(t)

	result := h.prober(KnockRequest{URL: "https://example.com/"}, EntranceSpec{Address: "a:b:c"}, h.roots).probe(t.Context())

	mustMatch(t, outcome(result), probeResult{reason: `the Entrance address is not a host or host:port: "a:b:c"`, misconfigured: true})
}

// An Entrance that turns verification off does so for the request's own
// host alone. A redirect to another host checks that host's certificate,
// so it fails when the probe trusts no root, and passes when it trusts
// the test's.
func TestAnUnverifiedEntranceStillVerifiesAnotherHost(t *testing.T) {
	off := false
	cases := []struct {
		name    string
		trusted bool
		reason  string
	}{
		{"an untrusted certificate elsewhere", false, "tls: failed to verify certificate: x509: certificate signed by unknown authority"},
		{"a trusted certificate elsewhere", true, ""},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			h := startProbeTargets(t)
			elsewhere := startElsewhere(t)
			roots := x509.NewCertPool()
			if one.trusted {
				roots = h.roots
			}
			request := KnockRequest{
				URL:             "https://example.com/cross?to=" + url.QueryEscape(elsewhere.URL+"/sign-in"),
				FollowRedirects: true,
			}

			result := h.prober(request, EntranceSpec{Address: h.secure, TLSVerify: &off}, roots).probe(t.Context())

			mustMatch(t, result.passed, one.reason == "")
			mustMatch(t, strings.Contains(result.reason, one.reason), true)
		})
	}
}

// A failure's reason leaves out the local address, whose port changes
// on every connection, so a request that keeps failing the same way
// keeps the same reason.
func TestAReasonLeavesOutTheLocalAddress(t *testing.T) {
	p := &httpProber{timeout: probeTimeout}

	reason := p.describeError(errors.New("read tcp 10.0.0.5:51234->192.0.2.1:443: read: connection reset by peer"), nil)

	mustMatch(t, reason, "read tcp 192.0.2.1:443: read: connection reset by peer")
}

// A request knock cannot send because of its own configuration fails as
// misconfigured, which no outage alert reads.
func TestARequestKnockCannotSendIsMisconfigured(t *testing.T) {
	cases := []struct {
		name    string
		request KnockRequest
		reason  string
	}{
		{"a Secret that is missing",
			KnockRequest{URL: "{http}/echo", Headers: []RequestHeader{secretHeader("Authorization", "missing", "header")}},
			`header Authorization: reading key "header" of Secret example/missing: not found`},
		{"a Secret without the label",
			KnockRequest{URL: "{http}/echo", Headers: []RequestHeader{secretHeader("Authorization", "private", "header")}},
			`header Authorization: Secret example/private is not labelled knock.guid.foo/readable: "true", so knock does not send it`},
		{"a URL that cannot be sent",
			KnockRequest{URL: "http://example.com/%zz"},
			`parse "http://example.com/%zz": invalid URL escape "%zz"`},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			h := startProbeTargets(t)
			private := secretWith("example", "private", map[string][]byte{"header": []byte("Bearer abc")})
			delete(private["metadata"].(map[string]any), "labels")
			h.api.create(secretsResource, private)

			result := h.prober(one.request, EntranceSpec{}, h.roots).probe(t.Context())

			mustMatch(t, outcome(result), probeResult{reason: h.urls.Replace(one.reason), misconfigured: true})
		})
	}
}
