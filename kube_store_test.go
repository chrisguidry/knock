package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// storedVersions returns the resourceVersion of each stored object,
// keyed by namespace/name.
func storedVersions(t *testing.T, store *objectStore) map[string]string {
	t.Helper()
	versions := map[string]string{}
	for _, object := range store.snapshot() {
		meta, err := readStoredMeta(object)
		mustSucceed(t, err)
		versions[meta.key()] = meta.Metadata.ResourceVersion
	}
	return versions
}

// newTestStore builds a store that trims with trim, and returns it
// with the keys of the objects it skipped. An object with no readable
// metadata has an empty key.
func newTestStore(trim func(json.RawMessage) (json.RawMessage, error)) (*objectStore, *[]string) {
	skipped := &[]string{}
	store := newObjectStore(trim, func(key, _ string) {
		*skipped = append(*skipped, key)
	})
	return store, skipped
}

func storedObject(namespace, name, version string) json.RawMessage {
	return json.RawMessage(`{"metadata":{"name":"` + name + `","namespace":"` + namespace + `","resourceVersion":"` + version + `"}}`)
}

// A list holds the whole collection, so replace drops what the list
// does not hold.
func TestReplaceDropsWhatTheListDoesNotHold(t *testing.T) {
	store, _ := newTestStore(trimTo[storedMeta])
	store.put("shop/gear", storedObject("shop", "gear", "1"))
	store.put("shop/bolt", storedObject("shop", "bolt", "2"))

	store.replace([]json.RawMessage{storedObject("shop", "gear", "3")})

	mustMatchMap(t, storedVersions(t, store), map[string]string{"shop/gear": "3"})
}

// ingressObject is an Ingress whose spec.rules is rules, as JSON. Rules
// that are not a list do not decode into Ingress.
func ingressObject(name, version, rules string) json.RawMessage {
	return json.RawMessage(`{"metadata":{"name":"` + name + `","namespace":"example","resourceVersion":"` + version + `"},"spec":{"rules":` + rules + `}}`)
}

const (
	goodRules = `[{"host":"example.com"}]`
	badRules  = `"example.com"`
)

// An Ingress that does not decode costs only itself: the list's others
// reach the store, and a relist that finds the same fault reports
// nothing new.
func TestReplaceSkipsAnObjectThatDoesNotDecode(t *testing.T) {
	store, skipped := newTestStore(trimTo[Ingress])
	list := []json.RawMessage{
		ingressObject("site-1", "7", badRules),
		ingressObject("site-2", "8", goodRules),
		json.RawMessage(`{"metadata":"site-3"}`),
	}

	store.replace(list)
	store.replace(list)

	mustMatchMap(t, storedVersions(t, store), map[string]string{"example/site-2": "8"})
	mustMatch(t, strings.Join(*skipped, ","), ",example/site-1")
}

// A snapshot is the caller's to keep: a later change to the store does
// not reach it.
func TestASnapshotKeepsWhatItRead(t *testing.T) {
	store, _ := newTestStore(trimTo[storedMeta])
	store.put("shop/gear", storedObject("shop", "gear", "1"))
	store.put("house/bolt", storedObject("house", "bolt", "2"))
	snapshot := store.snapshot()

	store.remove("shop/gear")
	store.put("house/bolt", storedObject("house", "bolt", "3"))

	mustMatch(t, string(snapshot[0]), string(storedObject("house", "bolt", "2")))
	mustMatch(t, string(snapshot[1]), string(storedObject("shop", "gear", "1")))
}

// fullIngress is an Ingress as the API server sends it, with
// managedFields, a backend, and a status that knock does not read.
const fullIngress = `{
  "apiVersion": "networking.k8s.io/v1",
  "kind": "Ingress",
  "metadata": {
    "name": "site",
    "namespace": "example",
    "uid": "0f6a1c2e-6d0b-4a8e-9a55-1f2d3c4b5a69",
    "resourceVersion": "48213",
    "generation": 2,
    "creationTimestamp": "2026-11-27T12:00:00Z",
    "annotations": {"knock.guid.foo/exempt": "a test site", "kubectl.kubernetes.io/last-applied-configuration": "{}"},
    "labels": {"app": "site"},
    "managedFields": [
      {"manager": "kubectl", "operation": "Update", "apiVersion": "networking.k8s.io/v1", "time": "2026-11-27T12:00:00Z", "fieldsType": "FieldsV1", "fieldsV1": {"f:spec": {"f:rules": {}}}}
    ]
  },
  "spec": {
    "ingressClassName": "traefik",
    "tls": [{"hosts": ["example.com"], "secretName": "example-com-tls"}],
    "rules": [
      {"host": "example.com", "http": {"paths": [{"path": "/", "pathType": "Prefix", "backend": {"service": {"name": "site", "port": {"number": 80}}}}]}},
      {"host": "www.example.com", "http": {"paths": [{"path": "/", "pathType": "Prefix", "backend": {"service": {"name": "site", "port": {"number": 80}}}}]}}
    ]
  },
  "status": {"loadBalancer": {"ingress": [{"ip": "192.0.2.10"}]}}
}`

// The store holds an Ingress at the size of what knock reads, and the
// stored Ingress decodes to what the whole Ingress decodes to.
func TestTheStoreTrimsAnIngress(t *testing.T) {
	var whole Ingress
	mustSucceed(t, json.Unmarshal([]byte(fullIngress), &whole))
	store, _ := newTestStore(trimTo[Ingress])

	store.put("example/site", json.RawMessage(fullIngress))

	stored := store.snapshot()[0]
	var trimmed Ingress
	mustSucceed(t, json.Unmarshal(stored, &trimmed))
	mustMatch(t, reflect.DeepEqual(trimmed, whole), true)
	mustMatch(t, len(stored) < len(fullIngress)/2, true)
}

// A Knock keeps what the status write and the pass read.
func TestTheStoreKeepsAKnocksVersionAndStatus(t *testing.T) {
	knock := knockOf("example", "site", KnockSpec{IngressRef: "site", Interval: "5m", Classes: []ClassUse{{Name: "gate", Paths: []string{"/"}}}})
	knock.Metadata.UID = "uid-1"
	knock.Metadata.ResourceVersion = "42"
	knock.Metadata.Generation = 3
	knock.Status = KnockStatus{
		Conditions: []Condition{{Type: acceptedCondition, Status: ConditionTrue, Reason: reasonAccepted, LastTransitionTime: "2026-11-27T12:00:00Z"}},
		Requests:   []ExpandedRequestStatus{{Name: "/ is gated", Host: "example.com", Entrance: "direct", URL: "https://example.com/"}},
	}
	object, err := json.Marshal(knock)
	mustSucceed(t, err)
	store, _ := newTestStore(trimTo[Knock])

	store.put("example/site", object)

	stored, err := decodeSnapshot[Knock](store)
	mustSucceed(t, err)
	mustMatch(t, reflect.DeepEqual(stored, []Knock{knock}), true)
}
