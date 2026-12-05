package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/internal/engine"
)

// Not parallel: it replaces the package-level connect function.
func TestDoctor(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "kaio.yaml")
	if err := os.WriteFile(cfg, []byte(lifecycleConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	tagged := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "tagged", Namespace: "cert-manager", Labels: map[string]string{engine.LabelPlatform: "demo-cluster"}},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "c", Image: "registry.example.com/app:1.0"}},
		}}},
	}
	canApply := false
	useFakeCluster(t, &canApply, tagged)

	code, out, errOut := run("doctor", "-f", cfg)
	if code != ExitOK || !strings.Contains(out, "platform.image-not-pinned") || !strings.Contains(out, "Deployment/cert-manager/tagged") {
		t.Fatalf("table: %d %s %s", code, out, errOut)
	}
	// 001-AC9: --fail-on gates on the highest severity.
	if code, _, errOut = run("doctor", "-f", cfg, "--fail-on", "medium"); code != ExitFindings || !strings.Contains(errOut, "--fail-on") {
		t.Fatalf("fail-on medium: %d %s", code, errOut)
	}
	if code, _, errOut = run("doctor", "-f", cfg, "--fail-on", "high"); code != ExitOK {
		t.Fatalf("fail-on high: %d %s", code, errOut)
	}
	code, out, _ = run("doctor", "-f", cfg, "-o", "json")
	var rep doctor.Report
	if err := json.Unmarshal([]byte(out), &rep); code != ExitOK || err != nil || len(rep.Findings) != 2 ||
		rep.Findings[0].ID != "platform.image-not-pinned" || rep.Findings[0].Severity != doctor.Medium {
		t.Fatalf("json: %d %v %s", code, err, out)
	}
	// Without the monitoring addon, metric rules are one info finding.
	if f := rep.Findings[1]; f.ID != "platform.metrics-unavailable" || f.Severity != doctor.Info ||
		!strings.Contains(f.Evidence[0].Text, "monitoring addon is not enabled") {
		t.Fatalf("metrics: %+v", f)
	}
	code, out, _ = run("doctor", "-f", cfg, "-o", "yaml")
	if err := yaml.Unmarshal([]byte(out), &rep); code != ExitOK || err != nil || rep.Findings[0].ID != "platform.image-not-pinned" {
		t.Fatalf("yaml: %d %v %s", code, err, out)
	}
	// --addon narrows the rules; security rules only with --security.
	code, out, _ = run("doctor", "-f", cfg, "--addon", "keda", "-o", "json")
	if err := json.Unmarshal([]byte(out), &rep); code != ExitOK || err != nil || len(rep.Findings) != 0 || strings.Contains(out, "security.") {
		t.Fatalf("addon keda: %d %v %s", code, err, out)
	}
	code, out, _ = run("doctor", "-f", cfg, "--security", "-o", "sarif")
	var log map[string]any
	if err := json.Unmarshal([]byte(out), &log); code != ExitOK || err != nil {
		t.Fatalf("sarif: %d %v", code, err)
	}
	checkSARIF(t, log)
	validateSARIF(t, out)
	for _, args := range [][]string{
		{"doctor", "-f", cfg, "-o", "xml"},
		{"doctor", "-f", cfg, "--fail-on", "severe"},
		{"doctor", "-f", cfg, "--assume-time", "tomorrow"},
		{"doctor", "-f", cfg, "--addon", "nginx"},
	} {
		if code, _, _ := run(args...); code != ExitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, ExitUsage)
		}
	}
}

// validateSARIF validates a SARIF log against the OASIS SARIF 2.1.0 JSON
// schema (spec 001 AC8), vendored from docs.oasis-open.org (errata01).
func validateSARIF(t *testing.T, out string) {
	t.Helper()
	s, err := jsonschema.NewCompiler().Compile(filepath.Join("testdata", "sarif-schema-2.1.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(v); err != nil {
		t.Errorf("SARIF does not validate: %v", err)
	}
}

// checkSARIF checks the SARIF 2.1.0 properties a consumer (e.g. GitHub
// code scanning) requires: version, schema, a driver with rules, and
// results whose ruleId and ruleIndex point at a driver rule, with a level
// and a message.
func checkSARIF(t *testing.T, log map[string]any) {
	t.Helper()
	if log["version"] != "2.1.0" || !strings.Contains(log["$schema"].(string), "sarif-schema-2.1.0") {
		t.Fatalf("header: %v %v", log["version"], log["$schema"])
	}
	runs := log["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("runs: %d", len(runs))
	}
	run := runs[0].(map[string]any)
	driver := run["tool"].(map[string]any)["driver"].(map[string]any)
	rules := driver["rules"].([]any)
	if driver["name"] != "kaio" || len(rules) < 20 {
		t.Fatalf("driver: %v, %d rules", driver["name"], len(rules))
	}
	security := false
	for _, r := range rules {
		m := r.(map[string]any)
		security = security || strings.HasPrefix(m["id"].(string), "security.")
		if m["shortDescription"].(map[string]any)["text"] == "" {
			t.Errorf("rule %v without description", m["id"])
		}
	}
	if !security {
		t.Error("no security rules with --security")
	}
	results := run["results"].([]any)
	if len(results) == 0 {
		t.Fatal("no results")
	}
	for _, r := range results {
		m := r.(map[string]any)
		i := int(m["ruleIndex"].(float64))
		if rules[i].(map[string]any)["id"] != m["ruleId"] {
			t.Errorf("ruleIndex %d does not match %v", i, m["ruleId"])
		}
		if lvl := m["level"]; lvl != "error" && lvl != "warning" && lvl != "note" {
			t.Errorf("level %v", lvl)
		}
		if m["message"].(map[string]any)["text"] == "" {
			t.Error("empty message")
		}
	}
}
