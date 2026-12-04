package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/just-salad-2712/kaio/internal/buildinfo"
)

func run(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = Execute(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestExecute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout []string
		wantStderr []string
	}{
		{name: "no args prints help", args: nil, wantCode: ExitOK, wantStdout: []string{"Usage:", "version"}},
		{name: "help flag", args: []string{"--help"}, wantCode: ExitOK, wantStdout: []string{"Usage:"}},
		{name: "version text", args: []string{"version"}, wantCode: ExitOK, wantStdout: []string{"kaio ", "commit:", "go:", "platform:"}},
		{name: "unknown command", args: []string{"frobnicate"}, wantCode: ExitUsage, wantStderr: []string{"unknown command", "--help"}},
		{name: "unknown flag", args: []string{"--nope"}, wantCode: ExitUsage, wantStderr: []string{"unknown flag"}},
		{name: "version extra arg", args: []string{"version", "extra"}, wantCode: ExitUsage, wantStderr: []string{"unknown command"}},
		{name: "version bad output", args: []string{"version", "-o", "yaml"}, wantCode: ExitUsage, wantStderr: []string{"invalid --output"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := run(tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d (stdout=%q stderr=%q)", code, tc.wantCode, stdout, stderr)
			}
			for _, s := range tc.wantStdout {
				if !strings.Contains(stdout, s) {
					t.Errorf("stdout missing %q:\n%s", s, stdout)
				}
			}
			for _, s := range tc.wantStderr {
				if !strings.Contains(stderr, s) {
					t.Errorf("stderr missing %q:\n%s", s, stderr)
				}
			}
		})
	}
}

func TestVersionJSON(t *testing.T) {
	t.Parallel()
	code, stdout, stderr := run("version", "--output", "json")
	if code != ExitOK {
		t.Fatalf("exit code = %d, stderr=%q", code, stderr)
	}
	var got buildinfo.Info
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", stdout, err)
	}
	if want := buildinfo.Get(); got != want {
		t.Errorf("version JSON = %+v, want %+v", got, want)
	}
}

func TestValidateCommand(t *testing.T) {
	t.Parallel()
	example := "../config/testdata/spec-example.yaml"
	dir := t.TempDir()
	bad := dir + "/bad.yaml"
	if err := os.WriteFile(bad, []byte("apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata: {name: x}\nspec:\n  addons:\n    keda: {replicaz: 2}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout []string
	}{
		{"valid text", []string{"validate", "-f", example}, ExitOK, []string{"is valid"}},
		{"valid json", []string{"validate", "-f", example, "-o", "json"}, ExitOK, []string{"[]"}},
		{"invalid text", []string{"validate", "-f", bad}, ExitError, []string{"bad.yaml:6:12: E_UNKNOWN_FIELD spec.addons.keda.replicaz"}},
		{"invalid json", []string{"validate", "--file", bad, "-o", "json"}, ExitError, []string{`"code": "E_UNKNOWN_FIELD"`, `"line": 6`}},
		{"missing file", []string{"validate", "-f", dir + "/none.yaml"}, ExitError, []string{"E_FILE_NOT_FOUND"}},
		{"bad output flag", []string{"validate", "-o", "xml"}, ExitUsage, nil},
		{"yaml needs effective", []string{"validate", "-f", example, "-o", "yaml"}, ExitUsage, nil},
		{"effective yaml", []string{"validate", "-f", example, "--effective"}, ExitOK, []string{"podSecurityStandard: baseline", "digest: sha256:"}},
		{"effective json", []string{"validate", "-f", example, "--effective", "-o", "json"}, ExitOK, []string{`"validationFailureAction": "Audit"`}},
		{"effective invalid prints diagnostics", []string{"validate", "-f", bad, "--effective"}, ExitError, []string{"E_UNKNOWN_FIELD"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := run(tc.args...)
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d\nstdout=%s\nstderr=%s", code, tc.wantCode, stdout, stderr)
			}
			for _, s := range tc.wantStdout {
				if !strings.Contains(stdout, s) {
					t.Errorf("stdout missing %q:\n%s", s, stdout)
				}
			}
		})
	}
}
