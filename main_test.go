package main

import "testing"

// environment is a getenv over a fixed set of variables.
func environment(variables map[string]string) func(string) string {
	return func(name string) string { return variables[name] }
}

func TestReadSettingsTakesTheEnvironment(t *testing.T) {
	config, err := readSettings(environment(map[string]string{
		"OPERATOR_NAMESPACE": "knock",
		"METRICS_PORT":       "9300",
		"PROBE_CONCURRENCY":  "32",
	}))

	mustSucceed(t, err)
	mustMatch(t, config, settings{namespace: "knock", metricsPort: 9300, probeConcurrency: 32})
}

func TestReadSettingsDefaultsThePortAndTheConcurrency(t *testing.T) {
	config, err := readSettings(environment(map[string]string{"OPERATOR_NAMESPACE": "knock"}))

	mustSucceed(t, err)
	mustMatch(t, config, settings{namespace: "knock", metricsPort: 9200, probeConcurrency: defaultProbeConcurrency})
}

func TestReadSettingsRefusesABadEnvironment(t *testing.T) {
	cases := []struct {
		name      string
		variables map[string]string
	}{
		{"no namespace", map[string]string{}},
		{"a port that is not a number", map[string]string{"OPERATOR_NAMESPACE": "knock", "METRICS_PORT": "metrics"}},
		{"a port out of range", map[string]string{"OPERATOR_NAMESPACE": "knock", "METRICS_PORT": "70000"}},
		{"a concurrency that is not a number", map[string]string{"OPERATOR_NAMESPACE": "knock", "PROBE_CONCURRENCY": "many"}},
		{"a concurrency of zero", map[string]string{"OPERATOR_NAMESPACE": "knock", "PROBE_CONCURRENCY": "0"}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			_, err := readSettings(environment(one.variables))

			mustMatch(t, err != nil, true)
		})
	}
}

func TestRunStopsOnABadEnvironment(t *testing.T) {
	cases := []struct {
		name      string
		namespace string
		host      string
	}{
		{"no namespace", "", "10.0.0.1"},
		{"not in a cluster", "knock", ""},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Setenv("OPERATOR_NAMESPACE", one.namespace)
			t.Setenv("KUBERNETES_SERVICE_HOST", one.host)

			mustMatch(t, run() != nil, true)
		})
	}
}
