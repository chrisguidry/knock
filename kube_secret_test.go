package main

import (
	"testing"
)

// secretWith is a Secret that knock may send, as the API server stores
// it: each value in data is base64, which encoding/json writes for a
// []byte.
func secretWith(namespace, name string, data map[string][]byte) map[string]any {
	return map[string]any{
		"metadata": map[string]any{"namespace": namespace, "name": name, "labels": map[string]any{readableLabel: "true"}},
		"data":     data,
	}
}

func TestSecretValueRefusesASecretWithoutTheLabel(t *testing.T) {
	cases := []struct {
		name   string
		labels map[string]any
	}{
		{"no label", nil},
		{"a label that is not true", map[string]any{readableLabel: "yes"}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			api := startFakeKube(t)
			secret := secretWith("example", "database", map[string][]byte{"password": []byte("hunter2")})
			secret["metadata"].(map[string]any)["labels"] = one.labels
			api.create(secretsResource, secret)

			_, err := api.client.secretValue(t.Context(), "example", "database", "password")

			mustMatch(t, err.Error(), `Secret example/database is not labelled knock.guid.foo/readable: "true", so knock does not send it`)
		})
	}
}

func TestSecretValueDecodesTheKey(t *testing.T) {
	api := startFakeKube(t)
	api.create(secretsResource, secretWith("example", "probe-token", map[string][]byte{"header": []byte("Bearer abc")}))

	value, err := api.client.secretValue(t.Context(), "example", "probe-token", "header")

	mustSucceed(t, err)
	mustMatch(t, value, "Bearer abc")
	mustMatch(t, api.requests()[0].Path, "/api/v1/namespaces/example/secrets/probe-token")
}

func TestSecretValueErrorsNameTheSecretAndKey(t *testing.T) {
	cases := []struct {
		name string
		key  string
		want string
	}{
		{"missing", "header", `reading key "header" of Secret example/missing: not found`},
		{"probe-token", "other", `Secret example/probe-token has no key "other"`},
	}
	for _, one := range cases {
		t.Run(one.want, func(t *testing.T) {
			api := startFakeKube(t)
			api.create(secretsResource, secretWith("example", "probe-token", map[string][]byte{"header": []byte("Bearer abc")}))

			_, err := api.client.secretValue(t.Context(), "example", one.name, one.key)

			mustMatch(t, err.Error(), one.want)
		})
	}
}
