package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKnowledgeSearch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	runbooks := filepath.Join(dir, "runbooks")
	if err := os.MkdirAll(runbooks, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runbooks, "oncall.md"), []byte("# On-call\n\n## Wombat restart\n\nRestart the wombat queue.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "kaio.yaml")
	if err := os.WriteFile(cfg, []byte("apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata:\n  name: demo-cluster\nspec:\n  knowledge:\n    dirs: [runbooks]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, out, _ := run("knowledge", "search", "certificate", "expiring", "--limit", "3")
	if code != ExitOK || !strings.Contains(out, "kaio://knowledge/rules/cert-manager.certificate-expiring") {
		t.Fatalf("table: %d\n%s", code, out)
	}
	for name, args := range map[string][]string{
		"flag":   {"knowledge", "search", "wombat", "--knowledge-dir", runbooks, "-o", "json"},
		"config": {"knowledge", "search", "wombat", "-f", cfg, "-o", "json"},
	} {
		code, out, _ := run(args...)
		var got struct {
			Results []struct{ Path, Source, Section string }
		}
		if err := json.Unmarshal([]byte(out), &got); code != ExitOK || err != nil || len(got.Results) != 1 ||
			got.Results[0].Path != "local/runbooks/oncall" || got.Results[0].Source != "local" || got.Results[0].Section != "Wombat restart" {
			t.Errorf("%s: %d %v %s", name, code, err, out)
		}
	}
	code, out, _ = run("knowledge", "search", "zzqxv", "-o", "json")
	if code != ExitOK || !strings.Contains(out, `"results": []`) {
		t.Errorf("no results: %d %s", code, out)
	}
	for _, args := range [][]string{
		{"knowledge", "search"},
		{"knowledge", "search", "x", "--limit", "0"},
		{"knowledge", "search", "x", "-o", "yaml"},
	} {
		if code, _, _ := run(args...); code != ExitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, ExitUsage)
		}
	}
	if code, _, _ := run("knowledge", "search", "x", "--knowledge-dir", filepath.Join(dir, "missing")); code != ExitError {
		t.Errorf("missing dir: exit %d", code)
	}
}
