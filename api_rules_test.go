package main

// The alert rules ship inside a PrometheusRule, and promtool reads only
// a plain rules file. This test copies the rule groups out into one,
// beside deploy/monitoring/rules_test.yaml, and runs promtool's checks
// and tests on them, so `make test` proves each alert fires when and
// only when its tests say.

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestTheAlertRulesPassTheirTests(t *testing.T) {
	promtool := os.Getenv("PROMTOOL")
	if promtool == "" {
		// make test sets PROMTOOL to the pinned promtool it downloads, so
		// the gate always runs this. A bare go test has no promtool.
		t.Skip("PROMTOOL is unset; make test sets it")
	}
	raw, err := os.ReadFile("deploy/monitoring/prometheusrule.yaml")
	mustSucceed(t, err)
	var rule struct {
		Spec struct {
			Groups []any `json:"groups"`
		} `json:"spec"`
	}
	mustSucceed(t, yaml.Unmarshal(raw, &rule))
	rules, err := yaml.Marshal(map[string]any{"groups": rule.Spec.Groups})
	mustSucceed(t, err)
	tests, err := os.ReadFile("deploy/monitoring/rules_test.yaml")
	mustSucceed(t, err)
	dir := t.TempDir()
	mustSucceed(t, os.WriteFile(filepath.Join(dir, "rules.yaml"), rules, 0o600))
	mustSucceed(t, os.WriteFile(filepath.Join(dir, "rules_test.yaml"), tests, 0o600))

	for _, args := range [][]string{
		{"check", "rules", "rules.yaml"},
		{"test", "rules", "rules_test.yaml"},
	} {
		command := exec.Command(promtool, args...)
		command.Dir = dir
		if output, err := command.CombinedOutput(); err != nil {
			t.Errorf("promtool %v: %v\n%s", args, err, output)
		}
	}
}
