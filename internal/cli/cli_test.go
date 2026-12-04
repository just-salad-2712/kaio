package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/just-salad-2712/kaio/internal/buildinfo"
	"github.com/just-salad-2712/kaio/internal/config"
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

// 100-AC11.
func TestInitCommand(t *testing.T) {
	t.Parallel()
	for _, profile := range []string{"dev", "production"} {
		t.Run(profile, func(t *testing.T) {
			t.Parallel()
			f := filepath.Join(t.TempDir(), "kaio.yaml")
			if code, _, stderr := run("init", "--profile", profile, "-f", f); code != ExitOK {
				t.Fatalf("init exit %d: %s", code, stderr)
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(string(b), "# yaml-language-server: $schema=https://") {
				t.Errorf("missing $schema header")
			}
			if code, stdout, _ := run("validate", "-f", f); code != ExitOK {
				t.Fatalf("generated file is invalid:\n%s", stdout)
			}
			if code, stdout, _ := run("validate", "-f", f, "--effective"); code != ExitOK || !strings.Contains(stdout, "profile: "+profile) {
				t.Fatalf("effective: %d\n%s", code, stdout)
			}
			// Refuses to overwrite without --force.
			if code, _, stderr := run("init", "-f", f); code != ExitError || !strings.Contains(stderr, "--force") {
				t.Errorf("overwrite: exit %d, stderr %q", code, stderr)
			}
			if code, _, _ := run("init", "-f", f, "--force"); code != ExitOK {
				t.Errorf("--force failed")
			}
		})
	}
	if code, stdout, _ := run("init", "-f", "-", "--name", "demo-cluster"); code != ExitOK || !strings.Contains(stdout, "name: demo-cluster") {
		t.Errorf("stdout init failed: %d", code)
	}
	for _, args := range [][]string{{"init", "--profile", "staging", "-f", "-"}, {"init", "--name", "Bad_Name", "-f", "-"}} {
		if code, _, _ := run(args...); code != ExitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, ExitUsage)
		}
	}
}

// 100-AC14: -o json output validates against the published error schema,
// and the schema's code enum matches the implementation.
func TestValidateJSONMatchesErrorSchema(t *testing.T) {
	t.Parallel()
	schemaPath, err := filepath.Abs("../../schemas/v1alpha1/validate-errors.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := jsonschema.NewCompiler().Compile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cases := map[string]string{
		"valid.yaml":   "apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata: {name: x}\nspec: {}\n",
		"invalid.yaml": "apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata: {name: x}\nspec:\n  profile: prod\n  addons:\n    istio: {}\n    keda: {version: '0', values: {password: hunter2}, valuesFiles: [../x.yaml]}\n",
		"broken.yaml":  "a: [\n",
	}
	for name, content := range cases {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, stdout, _ := run("validate", "-f", f, "-o", "json")
		v, err := jsonschema.UnmarshalJSON(strings.NewReader(stdout))
		if err != nil {
			t.Fatalf("%s: not JSON: %v\n%s", name, err, stdout)
		}
		if err := s.Validate(v); err != nil {
			t.Errorf("%s: output does not match schema: %v\n%s", name, err, stdout)
		}
	}
	_, stdout, _ := run("validate", "-f", filepath.Join(dir, "nope.yaml"), "-o", "json")
	if v, err := jsonschema.UnmarshalJSON(strings.NewReader(stdout)); err != nil || s.Validate(v) != nil {
		t.Errorf("missing-file output does not match schema:\n%s", stdout)
	}

	raw, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Items struct {
			Properties struct {
				Code struct {
					Enum []string `json:"enum"`
				} `json:"code"`
			} `json:"properties"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, c := range config.AllCodes {
		codes = append(codes, string(c))
	}
	if strings.Join(doc.Items.Properties.Code.Enum, ",") != strings.Join(codes, ",") {
		t.Errorf("schema codes %v != implementation %v", doc.Items.Properties.Code.Enum, codes)
	}
}
