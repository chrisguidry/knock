package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// houseCatalog has three Entrances, the way a site is reached from the
// internet, from the LAN, and through a public proxy that carries only
// https, two classes, and the Ingress site with two hosts.
func houseCatalog() catalog {
	return catalog{
		entrances: map[string]Entrance{
			"direct": entrance("direct", EntranceSpec{}),
			"lan":    entrance("lan", EntranceSpec{Address: "ingress.example.net"}),
			"proxy":  entrance("proxy", EntranceSpec{Address: "proxy.example.net", Schemes: []string{"https"}}),
		},
		classes: map[string]KnockClass{
			"https-redirect": knockClass("https-redirect", KnockRequest{
				Name: "http redirects", URL: "http://{{.Host}}/",
				Response: ResponseExpectation{Status: []int32{301}, Headers: map[string]string{"Location": "https://{{.Host}}/"}},
			}),
			"sign-in-gate": knockClass("sign-in-gate", gateRequest()),
		},
		ingresses: map[string]Ingress{
			"example/site": ingressOf("example", "site", "example.com", "www.example.com", "example.com"),
		},
	}
}

// expandedLines names each expanded request as host, entrance, and
// name, in the order expansion gives them.
func expandedLines(expanded expansion) string {
	var lines []string
	for _, request := range expanded.requests {
		lines = append(lines, request.Host+" "+request.Entrance+" "+request.Request.Name+" "+request.Request.URL)
	}
	return strings.Join(lines, "\n")
}

func TestExpansionCrossesClassesPathsHostsAndEntrances(t *testing.T) {
	cases := []struct {
		name string
		spec KnockSpec
		want []string
	}{
		{"a class with no paths runs on /",
			KnockSpec{IngressRef: "site", Classes: []ClassUse{{Name: "sign-in-gate"}}},
			[]string{
				"example.com direct / is behind the sign-in gate https://example.com/",
				"example.com lan / is behind the sign-in gate https://example.com/",
				"example.com proxy / is behind the sign-in gate https://example.com/",
				"www.example.com direct / is behind the sign-in gate https://www.example.com/",
				"www.example.com lan / is behind the sign-in gate https://www.example.com/",
				"www.example.com proxy / is behind the sign-in gate https://www.example.com/",
			}},
		{"each path of a class runs on each host",
			KnockSpec{IngressRef: "site", Classes: []ClassUse{{Name: "sign-in-gate", Paths: []string{"/", "/api"}}}, SkipEntrances: map[string]string{"lan": "a test", "proxy": "a test"}},
			[]string{
				"example.com direct / is behind the sign-in gate https://example.com/",
				"example.com direct /api is behind the sign-in gate https://example.com/api",
				"www.example.com direct / is behind the sign-in gate https://www.example.com/",
				"www.example.com direct /api is behind the sign-in gate https://www.example.com/api",
			}},
		{"an Entrance that does not carry http is left out",
			KnockSpec{IngressRef: "site", Classes: []ClassUse{{Name: "https-redirect"}}},
			[]string{
				"example.com direct http redirects http://example.com/",
				"example.com lan http redirects http://example.com/",
				"www.example.com direct http redirects http://www.example.com/",
				"www.example.com lan http redirects http://www.example.com/",
			}},
		{"a skipped Entrance is left out",
			KnockSpec{IngressRef: "site", Classes: []ClassUse{{Name: "https-redirect"}}, SkipEntrances: map[string]string{"lan": "LAN-only"}},
			[]string{
				"example.com direct http redirects http://example.com/",
				"www.example.com direct http redirects http://www.example.com/",
			}},
		{"a request that names Entrances goes through those alone",
			KnockSpec{IngressRef: "site", Requests: []KnockRequest{{Name: "health", URL: "https://{{.Host}}/healthz", Entrances: []string{"proxy", "lan"}}}},
			[]string{
				"example.com lan health https://example.com/healthz",
				"example.com proxy health https://example.com/healthz",
				"www.example.com lan health https://www.example.com/healthz",
				"www.example.com proxy health https://www.example.com/healthz",
			}},
		{"an Entrance a request names still needs the scheme",
			KnockSpec{IngressRef: "site", Requests: []KnockRequest{{Name: "plain", URL: "http://{{.Host}}/", Entrances: []string{"proxy", "direct"}}}},
			[]string{
				"example.com direct plain http://example.com/",
				"www.example.com direct plain http://www.example.com/",
			}},
		{"an inline request's path is /",
			KnockSpec{IngressRef: "site", Requests: []KnockRequest{{Name: "home at {{.Path}}", URL: "https://{{.Host}}{{.Path}}", Entrances: []string{"direct"}}}},
			[]string{
				"example.com direct home at / https://example.com/",
				"www.example.com direct home at / https://www.example.com/",
			}},
		{"without an Ingress, the URL names the host",
			KnockSpec{Requests: []KnockRequest{{Name: "home", URL: "https://example.org/", Entrances: []string{"direct"}}}},
			[]string{"example.org direct home https://example.org/"}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			expanded := expand(knockOf("example", "site", one.spec), houseCatalog())

			mustMatch(t, expanded.reason+": "+expanded.message, reasonAccepted+": ")
			mustMatch(t, expandedLines(expanded), strings.Join(one.want, "\n"))
		})
	}
}

func TestExpansionRunsEveryTemplate(t *testing.T) {
	request := KnockRequest{
		Name:     "{{.Path}} on {{.Host}}",
		URL:      "https://{{.Host}}{{.Path}}",
		Headers:  []RequestHeader{{Name: "X-Forwarded-Host", Value: "{{.Host}}"}, secretHeader("Authorization", "token", "header")},
		Response: ResponseExpectation{Status: []int32{200}, Headers: map[string]string{"Link": "https://{{.Host}}{{.Path}}; rel=self"}, BodyContains: "{{.Path}}"},
	}
	from := houseCatalog()
	from.classes["templated"] = knockClass("templated", request)

	expanded := expand(knockOf("example", "site", KnockSpec{Classes: []ClassUse{{Name: "templated", Paths: []string{"/api"}}}, IngressRef: "site", SkipEntrances: map[string]string{"lan": "x", "proxy": "x"}}), from)

	encoded, err := json.Marshal(expanded.requests[0].Request)
	mustSucceed(t, err)
	mustMatch(t, string(encoded), `{"name":"/api on example.com","url":"https://example.com/api",`+
		`"headers":[{"name":"X-Forwarded-Host","value":"example.com"},{"name":"Authorization","valueFrom":{"secretKeyRef":{"name":"token","key":"header"}}}],`+
		`"response":{"status":[200],"headers":{"Link":"https://example.com/api; rel=self"},"bodyContains":"/api"}}`)
}

func TestExpansionKeepsTheIntervalAndTheEntranceSpec(t *testing.T) {
	expanded := expand(knockOf("example", "site", KnockSpec{Interval: "90s", Requests: []KnockRequest{{Name: "home", URL: "https://example.org/", Entrances: []string{"lan"}}}}), houseCatalog())

	mustMatch(t, expanded.interval, 90*time.Second)
	mustMatch(t, expanded.requests[0].EntranceSpec.Address, "ingress.example.net")
}

func TestExpansionDefaultsTheInterval(t *testing.T) {
	expanded := expand(knockOf("example", "site", KnockSpec{Requests: []KnockRequest{{Name: "home", URL: "https://example.org/"}}}), houseCatalog())

	mustMatch(t, expanded.interval, defaultInterval)
}

func TestExpansionRefusesAKnockItCannotRun(t *testing.T) {
	home := KnockRequest{Name: "home", URL: "https://{{.Host}}/"}
	cases := []struct {
		name    string
		spec    KnockSpec
		reason  string
		message string
	}{
		{"a class that does not exist",
			KnockSpec{IngressRef: "site", Classes: []ClassUse{{Name: "missing"}}},
			reasonClassNotFound, "KnockClass missing does not exist"},
		{"a request's Entrance that does not exist",
			KnockSpec{IngressRef: "site", Requests: []KnockRequest{{Name: "home", URL: "https://{{.Host}}/", Entrances: []string{"backdoor"}}}},
			reasonEntranceNotFound, `requests: request "home" names Entrance backdoor, which does not exist`},
		{"an Ingress that does not exist",
			KnockSpec{IngressRef: "gone", Requests: []KnockRequest{home}},
			reasonIngressNotFound, "Ingress example/gone does not exist"},
		{"two requests with one name on a host and Entrance",
			KnockSpec{IngressRef: "site", Requests: []KnockRequest{home, {Name: "home", URL: "https://{{.Host}}/other"}}},
			reasonDuplicateRequestName, `two requests on example.com through direct are named "home"`},
		{"a class on two paths whose name leaves the path out",
			KnockSpec{IngressRef: "site", Classes: []ClassUse{{Name: "https-redirect", Paths: []string{"/", "/api"}}}},
			reasonDuplicateRequestName, `two requests on example.com through direct are named "http redirects"`},
		{"no requests",
			KnockSpec{IngressRef: "site"},
			reasonNoRequests, "the Knock expands to no requests: it needs hosts, requests, and an Entrance that carries each request's scheme"},
		{"an Ingress with no hosts",
			KnockSpec{IngressRef: "empty", Requests: []KnockRequest{home}},
			reasonNoRequests, "the Knock expands to no requests: it needs hosts, requests, and an Entrance that carries each request's scheme"},
		{"every Entrance skipped",
			KnockSpec{IngressRef: "site", Requests: []KnockRequest{home}, SkipEntrances: map[string]string{"direct": "x", "lan": "x", "proxy": "x"}},
			reasonNoRequests, "the Knock expands to no requests: it needs hosts, requests, and an Entrance that carries each request's scheme"},
		{"an interval that is not a duration",
			KnockSpec{Interval: "often", Requests: []KnockRequest{home}},
			reasonInvalidSpec, `interval "often" is not a duration`},
		{"an interval under the minimum",
			KnockSpec{Interval: "30s", Requests: []KnockRequest{home}},
			reasonInvalidSpec, "interval 30s is shorter than 1m0s"},
		{"a template that does not parse",
			KnockSpec{IngressRef: "site", Requests: []KnockRequest{{Name: "home", URL: "https://{{.Host}/"}}},
			reasonInvalidSpec, `requests: request "home": template: url:1: bad character U+007D '}'`},
		{"a template that reads a field there is not",
			KnockSpec{IngressRef: "site", Requests: []KnockRequest{{Name: "home", URL: "https://{{.Hostname}}/"}}},
			reasonInvalidSpec, `requests: request "home": template: url:1:10: executing "url" at <.Hostname>: can't evaluate field Hostname in type main.templateData`},
		{"a name that is empty once its template runs",
			KnockSpec{IngressRef: "site", Requests: []KnockRequest{{Name: `{{""}}`, URL: "https://{{.Host}}/"}}},
			reasonInvalidSpec, "requests: a request of https://{{.Host}}/ has an empty name"},
		{"a URL with another scheme",
			KnockSpec{IngressRef: "site", Requests: []KnockRequest{{Name: "files", URL: "ftp://{{.Host}}/"}}},
			reasonInvalidSpec, `requests: "ftp://example.com/" of request "files" is not an http or https URL with a host`},
		{"a URL with no host",
			KnockSpec{Requests: []KnockRequest{{Name: "home", URL: "https://{{.Host}}/"}}},
			reasonInvalidSpec, `requests: "https:///" of request "home" is not an http or https URL with a host`},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			from := houseCatalog()
			from.ingresses["example/empty"] = ingressOf("example", "empty")

			expanded := expand(knockOf("example", "site", one.spec), from)

			mustMatch(t, expanded.reason, one.reason)
			mustMatch(t, expanded.message, one.message)
			mustMatch(t, len(expanded.requests), 0)
		})
	}
}

func TestAClassUseDecodesFromANameOrAnObject(t *testing.T) {
	cases := []struct {
		name string
		json string
		want ClassUse
	}{
		{"a name", `"https-redirect"`, ClassUse{Name: "https-redirect"}},
		{"an object", `{"name":"sign-in-gate","paths":["/","/api"]}`, ClassUse{Name: "sign-in-gate", Paths: []string{"/", "/api"}}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			var use ClassUse

			mustSucceed(t, json.Unmarshal([]byte(one.json), &use))

			mustMatch(t, strings.Join(append([]string{use.Name}, use.Paths...), ","), strings.Join(append([]string{one.want.Name}, one.want.Paths...), ","))
		})
	}
}

func TestAClassUseOfAnotherShapeDoesNotDecode(t *testing.T) {
	var use ClassUse

	mustMatch(t, json.Unmarshal([]byte(`42`), &use) != nil, true)
}

func TestAnIngressLeavesOutHostsItDoesNotName(t *testing.T) {
	ingress := ingressOf("example", "site", "example.com", "*.example.com", "", "www.example.com", "example.com")

	mustDeepEqual(t, ingress.hosts(), []string{"example.com", "www.example.com"})
}

// A skip of an Entrance that does not exist skips nothing, so the Knock
// runs, and the expansion notes the skip for its Accepted message.
func TestASkipOfAMissingEntranceIsANote(t *testing.T) {
	spec := KnockSpec{IngressRef: "site", Requests: []KnockRequest{{Name: "home", URL: "https://{{.Host}}/", Entrances: []string{"direct"}}}, SkipEntrances: map[string]string{"backdoor": "typo"}}

	expanded := expand(knockOf("example", "site", spec), houseCatalog())

	mustMatch(t, expanded.reason, reasonAccepted)
	mustMatch(t, len(expanded.requests), 2)
	mustDeepEqual(t, expanded.notes, []string{"skipEntrances names Entrance backdoor, which does not exist"})
}

func TestATemplateIsParsedOnce(t *testing.T) {
	first, err := parseTemplate("url", "https://{{.Host}}/once")
	mustSucceed(t, err)

	second, err := parseTemplate("url", "https://{{.Host}}/once")

	mustSucceed(t, err)
	mustMatch(t, first, second)
}
