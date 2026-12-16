package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// startKeyExchangeServer serves HTTPS with the TLS config given. A
// request to /moved redirects to redirectTo.
func startKeyExchangeServer(t *testing.T, config *tls.Config, http2 bool, redirectTo string) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, redirectTo, http.StatusFound) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })
	server := httptest.NewUnstartedServer(mux)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = config
	server.EnableHTTP2 = http2
	server.StartTLS()
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return server, roots
}

func keyExchangeProber(request KnockRequest, roots *x509.CertPool) *httpProber {
	return newHTTPProber(expandedRequest{Namespace: "example", Knock: "site", Entrance: "direct", Request: request}, nil, roots)
}

func TestHTTPProbeChecksTheKeyExchange(t *testing.T) {
	hybrid := []tls.CurveID{tls.X25519MLKEM768}
	classical := []tls.CurveID{tls.X25519}
	cases := []struct {
		name   string
		server *tls.Config
		http2  bool
		expect []string
		reason string
	}{
		{"a hybrid group in the list passes",
			&tls.Config{CurvePreferences: hybrid}, false, []string{"X25519MLKEM768"}, ""},
		{"a hybrid group passes over HTTP/2",
			&tls.Config{CurvePreferences: hybrid}, true, []string{"X25519MLKEM768"}, ""},
		{"any group in the list passes",
			&tls.Config{CurvePreferences: classical}, false, []string{"X25519MLKEM768", "X25519"}, ""},
		{"a classical fallback fails",
			&tls.Config{CurvePreferences: classical}, false, []string{"X25519MLKEM768"},
			"TLS 1.3 key exchange X25519, expected one of [X25519MLKEM768]"},
		{"a classical fallback fails over HTTP/2",
			&tls.Config{CurvePreferences: classical}, true, []string{"X25519MLKEM768"},
			"TLS 1.3 key exchange X25519, expected one of [X25519MLKEM768]"},
		{"TLS 1.2 fails",
			&tls.Config{MaxVersion: tls.VersionTLS12, CurvePreferences: classical}, false, []string{"X25519MLKEM768"},
			"TLS 1.2 key exchange X25519, expected one of [X25519MLKEM768]"},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			server, roots := startKeyExchangeServer(t, one.server, one.http2, "/")
			request := KnockRequest{URL: server.URL, Response: ResponseExpectation{KeyExchange: one.expect}}

			result := keyExchangeProber(request, roots).probe(t.Context())

			mustMatch(t, result.passed, one.reason == "")
			mustMatch(t, result.reason, one.reason)
		})
	}
}

// A request that follows a redirect from a classical-only server to a
// hybrid-only one passes only if the check reads the last connection.
func TestHTTPProbeChecksTheKeyExchangeOfTheLastHop(t *testing.T) {
	last, roots := startKeyExchangeServer(t, &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}}, false, "/")
	first, _ := startKeyExchangeServer(t, &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519}}, false, last.URL)
	roots.AddCert(first.Certificate())
	request := KnockRequest{URL: first.URL + "/moved", FollowRedirects: true,
		Response: ResponseExpectation{KeyExchange: []string{"X25519MLKEM768"}}}

	result := keyExchangeProber(request, roots).probe(t.Context())

	mustMatch(t, result.reason, "")
	mustMatch(t, result.passed, true)
}

// A request through an HTTP proxy tunnels with CONNECT, and the TLS
// handshake it checks is the origin's, not the proxy's.
func TestHTTPProbeChecksTheKeyExchangeThroughAProxy(t *testing.T) {
	cases := []struct {
		name   string
		groups []tls.CurveID
		reason string
	}{
		{"hybrid", []tls.CurveID{tls.X25519MLKEM768}, ""},
		{"classical", []tls.CurveID{tls.X25519}, "TLS 1.3 key exchange X25519, expected one of [X25519MLKEM768]"},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			origin, roots := startKeyExchangeServer(t, &tls.Config{CurvePreferences: one.groups}, false, "/")
			proxy := startConnectProxy(t, origin.Listener.Addr().String())
			// httptest's certificate is valid for example.com, which the
			// proxy resolves to the origin.
			request := KnockRequest{URL: "https://example.com/", Response: ResponseExpectation{KeyExchange: []string{"X25519MLKEM768"}}}
			p := keyExchangeProber(request, roots)
			p.transport.Proxy = http.ProxyURL(proxy)

			result := p.probe(t.Context())

			mustMatch(t, result.passed, one.reason == "")
			mustMatch(t, result.reason, one.reason)
		})
	}
}

// startConnectProxy answers every CONNECT by tunnelling to target.
func startConnectProxy(t *testing.T, target string) *url.URL {
	t.Helper()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream, err := net.Dial("tcp", target)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		client, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		_, _ = client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() { _, _ = io.Copy(upstream, client); _ = upstream.Close() }()
		go func() { _, _ = io.Copy(client, upstream); _ = client.Close() }()
	}))
	t.Cleanup(proxy.Close)
	parsed, err := url.Parse(proxy.URL)
	mustSucceed(t, err)
	return parsed
}

func TestHTTPProbeFailsAKeyExchangeExpectationOnPlainHTTP(t *testing.T) {
	plain := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(plain.Close)
	request := KnockRequest{URL: plain.URL, Response: ResponseExpectation{Status: []int32{404}, KeyExchange: []string{"X25519MLKEM768"}}}

	result := keyExchangeProber(request, nil).probe(t.Context())

	mustMatch(t, result.passed, false)
	mustMatch(t, result.reason, "no TLS handshake to check the key exchange of, expected one of [X25519MLKEM768]")
}
