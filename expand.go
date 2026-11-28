package main

// Expansion turns one Knock into the requests knock runs: every request
// of every class it uses, on every path it gives that class, and its
// inline requests, each on every host of its Ingress, through every
// Entrance that carries the request's scheme and that neither the
// request leaves out nor the Knock skips. A pass expands every Knock
// again, so a change to its Ingress, a class, or an Entrance takes
// effect on the next pass without a watch of its own.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"text/template"
	"time"
)

// The reasons of a Knock's Accepted condition.
const (
	reasonAccepted             = "Accepted"
	reasonClassNotFound        = "ClassNotFound"
	reasonEntranceNotFound     = "EntranceNotFound"
	reasonIngressNotFound      = "IngressNotFound"
	reasonDuplicateRequestName = "DuplicateRequestName"
	reasonNoRequests           = "NoRequests"
	// reasonInvalidSpec covers what the CRD's schema cannot refuse: an
	// interval under the minimum, a template that does not parse or run,
	// and a URL that is not http or https once its template has run.
	reasonInvalidSpec = "InvalidSpec"
)

// defaultInterval and minInterval bound how often a request runs. The
// minimum keeps a run well inside its interval, since one request can
// take up to the probe timeout.
const (
	defaultInterval = 5 * time.Minute
	minInterval     = time.Minute
)

// defaultPath is the .Path of an inline request, and of a class that
// the Knock names with no paths.
const defaultPath = "/"

// expandedRequest is one request on one host through one Entrance. Its
// templates have run, so it is what the prober sends.
type expandedRequest struct {
	Namespace    string       `json:"namespace"`
	Knock        string       `json:"knock"`
	Host         string       `json:"host"`
	Entrance     string       `json:"entrance"`
	EntranceSpec EntranceSpec `json:"entranceSpec"`
	Request      KnockRequest `json:"request"`
}

// key names the request in the probe schedule and in the controller's
// maps. The parts are joined with a byte that no name or host holds.
func (r expandedRequest) key() string {
	return strings.Join([]string{r.Namespace, r.Knock, r.Host, r.Entrance, r.Request.Name}, "\x00")
}

// identity is everything the prober depends on, so a pass builds a new
// prober only when it changes.
func (r expandedRequest) identity() string {
	encoded, _ := json.Marshal(r)
	return string(encoded)
}

// expansion is a Knock's requests and interval, or the reason it
// expanded to nothing. reason is reasonAccepted when it expanded.
type expansion struct {
	requests []expandedRequest
	interval time.Duration
	reason   string
	message  string
	// notes are what an accepted Knock declares that does nothing.
	notes []string
}

func refused(reason, format string, args ...any) expansion {
	return expansion{reason: reason, message: fmt.Sprintf(format, args...)}
}

// catalog is one pass's read of what Knocks refer to: Entrances and
// KnockClasses by name, and Ingresses by namespace/name.
type catalog struct {
	entrances map[string]Entrance
	classes   map[string]KnockClass
	ingresses map[string]Ingress
}

// templated is a request before its templates run, with the path it
// runs on.
type templated struct {
	request KnockRequest
	path    string
	// origin names where the request came from in a message.
	origin string
}

// expand runs a Knock's templates and crosses its requests with its
// hosts and Entrances. The first problem it finds refuses the whole
// Knock, so a Knock never runs part of what it declares.
func expand(knock Knock, from catalog) expansion {
	interval, problem := knockInterval(knock.Spec.Interval)
	if problem != "" {
		return refused(reasonInvalidSpec, "%s", problem)
	}
	hosts := []string{""}
	if ref := knock.Spec.IngressRef; ref != "" {
		ingress, found := from.ingresses[knock.Metadata.Namespace+"/"+ref]
		if !found {
			return refused(reasonIngressNotFound, "Ingress %s/%s does not exist", knock.Metadata.Namespace, ref)
		}
		hosts = ingress.hosts()
	}
	// A skip of an Entrance that does not exist skips nothing, and an
	// Entrance that is deleted before the Knocks that skip it would
	// otherwise refuse each of them, so it is a note, not a refusal.
	var notes []string
	for _, name := range sortedKeys(knock.Spec.SkipEntrances) {
		if _, found := from.entrances[name]; !found {
			notes = append(notes, fmt.Sprintf("skipEntrances names Entrance %s, which does not exist", name))
		}
	}
	var requests []templated
	for _, use := range knock.Spec.Classes {
		class, found := from.classes[use.Name]
		if !found {
			return refused(reasonClassNotFound, "KnockClass %s does not exist", use.Name)
		}
		paths := use.Paths
		if len(paths) == 0 {
			paths = []string{defaultPath}
		}
		for _, path := range paths {
			for _, request := range class.Spec.Requests {
				requests = append(requests, templated{request, path, "class " + use.Name})
			}
		}
	}
	for _, request := range knock.Spec.Requests {
		requests = append(requests, templated{request, defaultPath, "requests"})
	}

	result := expansion{interval: interval, reason: reasonAccepted, notes: notes}
	seen := map[string]bool{}
	for _, host := range hosts {
		for _, one := range requests {
			rendered, err := render(one.request, templateData{Host: host, Path: one.path})
			if err != nil {
				return refused(reasonInvalidSpec, "%s: %v", one.origin, err)
			}
			target, err := url.Parse(rendered.URL)
			if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Hostname() == "" {
				return refused(reasonInvalidSpec, "%s: %q of request %q is not an http or https URL with a host", one.origin, rendered.URL, rendered.Name)
			}
			entrances, problem := entrancesFor(rendered, target.Scheme, knock.Spec.SkipEntrances, from.entrances)
			if problem != "" {
				return refused(reasonEntranceNotFound, "%s: %s", one.origin, problem)
			}
			for _, entrance := range entrances {
				expanded := expandedRequest{
					Namespace:    knock.Metadata.Namespace,
					Knock:        knock.Metadata.Name,
					Host:         target.Hostname(),
					Entrance:     entrance,
					EntranceSpec: from.entrances[entrance].Spec,
					Request:      rendered,
				}
				if seen[expanded.key()] {
					return refused(reasonDuplicateRequestName, "two requests on %s through %s are named %q", expanded.Host, entrance, rendered.Name)
				}
				seen[expanded.key()] = true
				result.requests = append(result.requests, expanded)
			}
		}
	}
	if len(result.requests) == 0 {
		return refused(reasonNoRequests, "the Knock expands to no requests: it needs hosts, requests, and an Entrance that carries each request's scheme")
	}
	return result
}

// knockInterval reads a Knock's interval, or says what is wrong with it.
func knockInterval(text string) (time.Duration, string) {
	if text == "" {
		return defaultInterval, ""
	}
	interval, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Sprintf("interval %q is not a duration", text)
	}
	if interval < minInterval {
		return 0, fmt.Sprintf("interval %s is shorter than %s", interval, minInterval)
	}
	return interval, ""
}

// entrancesFor lists, in name order, the Entrances a request goes
// through. A request that names Entrances goes through those alone, and
// each must exist. Either way, an Entrance that does not carry the
// request's scheme, or that the Knock skips, is left out.
func entrancesFor(request KnockRequest, scheme string, skipped map[string]string, entrances map[string]Entrance) ([]string, string) {
	candidates := request.Entrances
	if len(candidates) == 0 {
		candidates = sortedKeys(entrances)
	}
	var chosen []string
	for _, name := range candidates {
		entrance, found := entrances[name]
		if !found {
			return nil, fmt.Sprintf("request %q names Entrance %s, which does not exist", request.Name, name)
		}
		if _, skip := skipped[name]; skip || !entrance.Spec.carries(scheme) {
			continue
		}
		chosen = append(chosen, name)
	}
	slices.Sort(chosen)
	return slices.Compact(chosen), ""
}

// carries reports whether the Entrance takes a URL of scheme. An
// Entrance that names no schemes takes both.
func (spec EntranceSpec) carries(scheme string) bool {
	return len(spec.Schemes) == 0 || slices.Contains(spec.Schemes, scheme)
}

// templateData is all a template can read. A template that names any
// other field fails to run, so a typo refuses the Knock instead of
// sending a request to an empty host.
type templateData struct {
	Host string
	Path string
}

// render runs every template of a request. A request with an empty name
// after its template ran is refused, because the name is what tells
// its series and its failures apart.
func render(request KnockRequest, data templateData) (KnockRequest, error) {
	var err error
	run := func(field, text string) string {
		if err != nil || !strings.Contains(text, "{{") {
			return text
		}
		var parsed *template.Template
		if parsed, err = parseTemplate(field, text); err != nil {
			return ""
		}
		var out bytes.Buffer
		if err = parsed.Execute(&out, data); err != nil {
			return ""
		}
		return out.String()
	}
	rendered := request
	rendered.Name = run("name", request.Name)
	rendered.URL = run("url", request.URL)
	rendered.Headers = make([]RequestHeader, len(request.Headers))
	for i, header := range request.Headers {
		header.Value = run("header "+header.Name, header.Value)
		rendered.Headers[i] = header
	}
	if len(request.Headers) == 0 {
		rendered.Headers = nil
	}
	if request.Response.Headers != nil {
		rendered.Response.Headers = map[string]string{}
		for name, value := range request.Response.Headers {
			rendered.Response.Headers[name] = run("response header "+name, value)
		}
	}
	rendered.Response.BodyContains = run("bodyContains", request.Response.BodyContains)
	if err != nil {
		return KnockRequest{}, fmt.Errorf("request %q: %w", request.Name, err)
	}
	if strings.TrimSpace(rendered.Name) == "" {
		return KnockRequest{}, fmt.Errorf("a request of %s has an empty name", request.URL)
	}
	return rendered, nil
}

// parsedTemplates holds each template text that parsed, by its field
// and text, so a pass parses a class's templates once and not once for
// each host and path. A text that no longer appears stays, and costs
// only its own size.
var parsedTemplates sync.Map

// parseTemplate parses text as the template of field, or returns the one
// it parsed before. A parsed template is safe to execute from several
// goroutines.
func parseTemplate(field, text string) (*template.Template, error) {
	key := field + "\x00" + text
	if held, found := parsedTemplates.Load(key); found {
		return held.(*template.Template), nil
	}
	parsed, err := template.New(field).Option("missingkey=error").Parse(text)
	if err != nil {
		return nil, err
	}
	parsedTemplates.Store(key, parsed)
	return parsed, nil
}

// sortedKeys returns a map's keys in order, so expansion and its
// messages do not change from one pass to the next.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
