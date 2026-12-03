package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// probeTimeout bounds one HTTP request, body included, and the dial, so
// a target that stops answering fails the probe instead of hanging it. A
// Knock expands to one prober per request, so the timeout bounds a run
// once it starts. It does not bound the wait for a schedule slot.
const probeTimeout = 10 * time.Second

// bodyLimit is how much of a response body the probe reads to look for
// bodyContains. A page is smaller than this, and a target that streams
// without end cannot hold a run or its memory.
const bodyLimit = 1 << 20

// httpProber sends one expanded request. Header values from Secrets
// are read through secrets, in the Knock's namespace, on each run.
type httpProber struct {
	request   KnockRequest
	namespace string
	secrets   secretReader
	transport *http.Transport
	timeout   time.Duration
}

// newHTTPProber builds the prober for one expanded request. roots, when
// not nil, takes the place of the system roots, so a test trusts its
// own TLS server.
func newHTTPProber(expanded expandedRequest, secrets secretReader, roots *x509.CertPool) *httpProber {
	verify := expanded.EntranceSpec.TLSVerify == nil || *expanded.EntranceSpec.TLSVerify
	return &httpProber{
		request:   expanded.Request,
		namespace: expanded.Namespace,
		secrets:   secrets,
		transport: probeTransport(roots, verify, requestHost(expanded.Request.URL), expanded.EntranceSpec.Address),
		timeout:   probeTimeout,
	}
}

// probeTransport opens new connections for each probe, so a run
// measures what a new visitor gets, and no idle connection stays open
// between runs. DisableKeepAlives gives every probe a new connection,
// and the client config has no session cache, so every handshake is a
// full one that negotiates its key exchange.
//
// An address dials that host in place of host, the host of the
// request's URL. The URL is unchanged, so the Host header and the TLS
// server name stay the request's host, and the request reaches the same
// site by the Entrance's path. A followed redirect to the same host, on
// any port, dials the address too. A redirect to another host, such as
// a sign-in page on its own domain, resolves that host as any visitor
// would, because the Entrance is a path to the request's own site and
// may not route another. A dial of the address takes no proxy from the
// environment, which would dial the proxy in its place.
//
// verify false accepts any certificate from host alone, because it is
// the Entrance's address that cannot show the host's certificate. A
// redirect to another host does not go through the Entrance, so its
// certificate is verified. Each TLS connection is made here, where the
// host it is for is known, with the verification for that host.
func probeTransport(roots *x509.CertPool, verify bool, host, address string) *http.Transport {
	entered := func(hostname string) bool { return strings.EqualFold(hostname, host) }
	dialer := &net.Dialer{Timeout: probeTimeout}
	dial := func(ctx context.Context, network, requested string) (net.Conn, error) {
		hostname, port, err := net.SplitHostPort(requested)
		if err != nil {
			return nil, err
		}
		if address == "" || !entered(hostname) {
			return dialer.DialContext(ctx, network, requested)
		}
		target, ok := withDefaultPort(address, port)
		if !ok {
			return nil, fmt.Errorf("%w: %q", errEntranceAddress, address)
		}
		return dialer.DialContext(ctx, network, target)
	}
	transport := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			if address != "" && entered(req.URL.Hostname()) {
				return nil, nil
			}
			return http.ProxyFromEnvironment(req)
		},
		// A request through a proxy makes its TLS connection with this
		// config, and it never reaches the Entrance, so it verifies.
		TLSClientConfig: &tls.Config{RootCAs: roots},
		DialContext:     dial,
		DialTLSContext: func(ctx context.Context, network, requested string) (net.Conn, error) {
			hostname, _, err := net.SplitHostPort(requested)
			if err != nil {
				return nil, err
			}
			raw, err := dial(ctx, network, requested)
			if err != nil {
				return nil, err
			}
			conn := tls.Client(raw, &tls.Config{
				RootCAs:            roots,
				ServerName:         hostname,
				InsecureSkipVerify: !verify && entered(hostname),
				// The transport speaks HTTP/2 on a connection made here
				// only when the handshake agreed to it.
				NextProtos: []string{"h2", "http/1.1"},
			})
			if err := conn.HandshakeContext(ctx); err != nil {
				_ = raw.Close()
				return nil, err
			}
			return conn, nil
		},
		DisableKeepAlives: true,
		ForceAttemptHTTP2: true,
	}
	return transport
}

// errEntranceAddress is an Entrance whose address cannot be dialed,
// which is the Entrance's fault, not the site's.
var errEntranceAddress = errors.New("the Entrance address is not a host or host:port")

// requestHost is the host of a request's URL, or "" for a URL that does
// not parse, which fails when the probe sends it.
func requestHost(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

// probeClient returns the response to a request as it is, so a request
// can expect a 301 and its Location, unless the request follows
// redirects.
//
// A request that follows redirects keeps its Host header only on a
// relative redirect: an absolute Location names its host, as Go's client
// does. A redirect to another host carries none of the request's own
// headers, because they may hold a Secret meant for the first host, and
// a redirect from https to http is refused, because it would send them
// in the clear. A cookie jar lasts for the one request, so a sign-in
// page that sets a cookie and redirects back sees it.
//
// hop holds the URL of the last redirect the client followed, so a
// failure after a redirect can name where it happened.
func probeClient(transport *http.Transport, request KnockRequest, hop **url.URL) *http.Client {
	client := &http.Client{Transport: transport}
	if !request.FollowRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		return client
	}
	client.Jar, _ = cookiejar.New(nil)
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		*hop = next.URL
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		first := via[0].URL
		if first.Scheme == "https" && next.URL.Scheme == "http" {
			return errors.New("refused to follow a redirect from https to http")
		}
		if next.URL.Host != first.Host {
			for _, header := range request.Headers {
				next.Header.Del(header.Name)
			}
			// Go sets Referer to the previous hop, query included.
			next.Header.Del("Referer")
		}
		return nil
	}
	return client
}

// maxRedirects is the number of redirects a request follows, the same
// limit as Go's client.
const maxRedirects = 10

// probe sends the request and times it on the wall clock.
func (p *httpProber) probe(ctx context.Context) probeResult {
	began := time.Now()
	result := p.send(ctx)
	result.took = time.Since(began)
	return result
}

// send makes the request and returns what is wrong with the answer, or
// a passing result when the answer meets every expectation.
func (p *httpProber) send(ctx context.Context) probeResult {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.request.URL, nil)
	if err != nil {
		return probeResult{reason: err.Error(), misconfigured: true}
	}
	for _, header := range p.request.Headers {
		value, err := p.headerValue(ctx, header)
		if err != nil {
			return probeResult{reason: fmt.Sprintf("header %s: %v", header.Name, err), misconfigured: true}
		}
		// Go writes the Host header from req.Host and ignores a Host
		// entry in req.Header.
		if http.CanonicalHeaderKey(header.Name) == "Host" {
			req.Host = value
		} else {
			req.Header.Add(header.Name, value)
		}
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "knock")
	}
	var hop *url.URL
	resp, err := probeClient(p.transport, p.request, &hop).Do(req)
	if err != nil {
		// A redirect the client refused to follow still has the response
		// that asked for it.
		result := probeResult{reason: p.describeError(err, hop), misconfigured: errors.Is(err, errEntranceAddress)}
		if resp != nil {
			result.status = resp.StatusCode
		}
		return result
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := readBody(resp, p.request.Response.BodyContains)
	if err != nil {
		// A site that sends its headers and then stalls has not
		// answered. Keeping its status would make KnockAnsweredOpen read
		// a slow gate as an open one.
		return probeResult{reason: p.describeError(fmt.Errorf("reading the body: %w", err), hop)}
	}
	if problem := p.compare(resp, body, p.request.Response); problem != "" {
		return probeResult{status: resp.StatusCode, reason: problem + landedAt(hop)}
	}
	return probeResult{passed: true, status: resp.StatusCode}
}

// landedAt names where a followed request landed, for a reason that would
// otherwise blame the URL it started from. It leaves out the userinfo,
// the query, and the fragment, because a sign-in redirect carries
// passwords and tokens there.
func landedAt(hop *url.URL) string {
	if hop == nil {
		return ""
	}
	landed := *hop
	landed.User, landed.RawQuery, landed.Fragment = nil, "", ""
	return ", at " + landed.String()
}

// headerValue reads a Secret on every call, so a rotated token takes
// effect on the next probe without a watch on Secrets.
func (p *httpProber) headerValue(ctx context.Context, header RequestHeader) (string, error) {
	if header.ValueFrom == nil {
		return header.Value, nil
	}
	ref := header.ValueFrom.SecretKeyRef
	return p.secrets.secretValue(ctx, p.namespace, ref.Name, ref.Key)
}

// describeError drops the method and URL that net/http puts in front
// of its errors, because the reason already starts with the URL.
func (p *httpProber) describeError(err error, hop *url.URL) string {
	problem := err.Error()
	if errors.Is(err, context.DeadlineExceeded) {
		problem = fmt.Sprintf("no answer within %s", p.timeout)
	} else if urlError, ok := errors.AsType[*url.Error](err); ok {
		problem = urlError.Err.Error()
	}
	// A network error names the local address, whose port changes on
	// every connection, so a reason that kept it would rewrite the
	// Passing condition on every run of a request that keeps failing.
	problem = localHalf.ReplaceAllString(problem, "")
	// After a redirect, the error belongs to the hop, not to the URL the
	// reason starts with.
	return problem + landedAt(hop)
}

// localHalf matches the local half of a connection in a network
// error, such as the "10.0.0.5:51234->" of "read tcp
// 10.0.0.5:51234->192.0.2.1:443: connection reset by peer".
var localHalf = regexp.MustCompile(`\S+:\d+->`)

// compare checks the status, then each expected header in name order,
// then the body, and returns every problem it finds, joined with
// semicolons. A wrong status with the right body is a different fault
// from a wrong status with an error page, so one problem does not hide
// the next.
func (p *httpProber) compare(resp *http.Response, body []byte, expect ResponseExpectation) string {
	var problems []string
	switch {
	case len(expect.Status) == 0 && (resp.StatusCode < 200 || resp.StatusCode > 399):
		// A request that names no status still fails on an error, so a
		// check of a header or the body alone does not pass a 502.
		problems = append(problems, fmt.Sprintf("status %d, want 2xx or 3xx", resp.StatusCode))
	case len(expect.Status) > 0 && !slices.Contains(expect.Status, int32(resp.StatusCode)):
		problems = append(problems, fmt.Sprintf("status %d, want %s", resp.StatusCode, eitherStatus(expect.Status)))
	}
	for _, name := range slices.Sorted(maps.Keys(expect.Headers)) {
		want := expect.Headers[name]
		got := resp.Header.Values(name)
		if len(got) == 0 {
			problems = append(problems, fmt.Sprintf("header %s is missing, want %q", name, want))
		} else if !slices.Contains(got, want) {
			problems = append(problems, fmt.Sprintf("header %s %s, want %q", name, seenValues(got), want))
		}
	}
	if problem := compareBody(body, expect.BodyContains); problem != "" {
		problems = append(problems, problem)
	}
	if problem := compareKeyExchange(resp.TLS, expect.KeyExchange); problem != "" {
		problems = append(problems, problem)
	}
	return strings.Join(problems, "; ")
}

// compareKeyExchange checks the group the handshake negotiated, by the
// name tls.CurveID.String gives it. It reads the response's connection
// state, not the dial, so a request through an HTTP proxy is checked too,
// and a followed request is checked on its last connection. A response
// with no TLS state has no key exchange to check, so it fails.
func compareKeyExchange(state *tls.ConnectionState, want []string) string {
	if len(want) == 0 {
		return ""
	}
	if state == nil {
		return fmt.Sprintf("no TLS handshake to check the key exchange of, expected one of %v", want)
	}
	got := state.CurveID.String()
	if slices.Contains(want, got) {
		return ""
	}
	// TLS 1.2 may negotiate an RSA key exchange, which names no group.
	kind := "key exchange " + got
	if state.CurveID == 0 {
		kind = "RSA key exchange"
	}
	return fmt.Sprintf("%s %s, expected one of %v", tls.VersionName(state.Version), kind, want)
}

// seenValues describes the values a response sent for one header. A
// header that appears more than once passes when any value matches, so a
// reason lists all of them.
func seenValues(values []string) string {
	if len(values) == 1 {
		return fmt.Sprintf("is %q", values[0])
	}
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = strconv.Quote(value)
	}
	return "has values " + strings.Join(quoted, ", ")
}

// readBody reads the body only when a request checks it, and reads one
// byte past the limit to tell a body of exactly the limit from a longer
// one.
func readBody(resp *http.Response, contains string) ([]byte, error) {
	if contains == "" {
		return nil, nil
	}
	return io.ReadAll(io.LimitReader(resp.Body, bodyLimit+1))
}

// compareBody returns what is wrong with the body, or an empty string
// when it contains the text or no text is expected.
func compareBody(body []byte, contains string) string {
	if contains == "" {
		return ""
	}
	if bytes.Contains(body[:min(len(body), bodyLimit)], []byte(contains)) {
		return ""
	}
	if len(body) > bodyLimit {
		return fmt.Sprintf("the first 1 MiB of the body does not contain %q", contains)
	}
	return fmt.Sprintf("body does not contain %q", contains)
}

// eitherStatus lists the statuses a request accepts the way a person
// says it: "200", "200 or 401", or "200, 204, or 401".
func eitherStatus(statuses []int32) string {
	words := make([]string, len(statuses))
	for i, status := range statuses {
		words[i] = fmt.Sprint(status)
	}
	switch len(words) {
	case 1:
		return words[0]
	case 2:
		return words[0] + " or " + words[1]
	}
	return strings.Join(words[:len(words)-1], ", ") + ", or " + words[len(words)-1]
}
