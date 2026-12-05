package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Fake secrets are assembled at runtime so the source never contains a
// string that secret scanners (or this package) would flag.
func fake(prefix string, n int) string { return prefix + strings.Repeat("A1b2", n/4+1)[:n] }

func fakeSecrets() map[string]string {
	return map[string]string{
		"github-token":      fake("gh"+"p_", 36),
		"aws-access-key-id": "AK" + "IA" + strings.Repeat("Q", 16),
		"gitlab-token":      fake("gl"+"pat-", 20),
		"slack-token":       fake("xo"+"xb-", 24),
		"gcp-api-key":       fake("AI"+"za", 35),
		"stripe-key":        fake("sk"+"_live_", 24),
		"npm-token":         fake("np"+"m_", 36),
		"anthropic-key":     fake("sk-"+"ant-", 40),
		"jwt":               fake("ey"+"J", 12) + "." + fake("ey"+"J", 12) + "." + fake("", 12),
		"private-key":       "-----BEGIN " + "RSA PRIVATE KEY-----",
		"kubeconfig":        "users:\n- name: x\n  user:\n    client-key" + "-data: " + fake("", 20),
		"url-credentials":   "https://user:" + fake("", 8) + "@git.example.com/repo.git",
		"slack-webhook":     "https://hooks.slack" + ".com/services/" + fake("T0", 44),
	}
}

func TestSecretValueRules(t *testing.T) {
	t.Parallel()
	for id, v := range fakeSecrets() {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			r, ok := matchSecretValue(v)
			if !ok || r.ID != id {
				t.Fatalf("rule = %q (matched %v), want %q", r.ID, ok, id)
			}
		})
	}
	for _, benign := range []string{"registry.example.com/kaio", "https://kubernetes.default.svc", "15d", "demo-cluster", "ghp_short", "oci://registry.example.com/charts", "https://nothooks.slack.com/services/" + fake("T0", 44)} {
		if r, ok := matchSecretValue(benign); ok {
			t.Errorf("%q matched rule %s", benign, r.ID)
		}
	}
}

// AC4 + AC5.
func TestSecretInConfig(t *testing.T) {
	t.Parallel()
	const pw = "hunter2"
	secrets := fakeSecrets()
	tests := []struct {
		name   string
		spec   string
		wants  []want
		values []string // must not appear in any output
	}{
		{
			name:   "sensitive key with literal value (AC4)",
			spec:   "  addons:\n    keda:\n      values: {adminPassword: " + pw + "}\n",
			wants:  []want{{code: ESecretInConfig, path: "spec.addons.keda.values.adminPassword", line: 8, col: 31}},
			values: []string{pw},
		},
		{
			name:   "token matching rules anywhere (AC4)",
			spec:   "  addons:\n    keda:\n      values:\n        env: [{name: X, value: " + secrets["github-token"] + "}]\n",
			wants:  []want{{code: ESecretInConfig, path: "spec.addons.keda.values.env[0].value", msgContain: "GitHub"}},
			values: []string{secrets["github-token"]},
		},
		{
			name:   "number values under sensitive keys count",
			spec:   "  addons:\n    keda:\n      values: {auth: {token: 123456}}\n",
			wants:  []want{{code: ESecretInConfig, path: "spec.addons.keda.values.auth.token"}},
			values: []string{"123456"},
		},
		{
			name:  "references are allowed (AC5)",
			spec:  "  registry:\n    pullSecretRef: {name: registry-pull}\n  addons:\n    keda:\n      values: {tlsSecretRef: my-tls, passwordRef: {name: db}, adminPassword: \"\", token: null, existing: {name: x}}\n",
			wants: nil,
		},
		{
			name:  "typed secretName is a reference (spec 500)",
			spec:  "  server:\n    tls: {secretName: kaio-tls}\n",
			wants: nil,
		},
		{
			name:  "value rules still apply to typed reference fields",
			spec:  "  server:\n    tls: {secretName: " + secrets["npm-token"] + "}\n",
			wants: []want{{code: ESchemaType, path: "spec.server.tls.secretName"}, {code: ESecretInConfig, path: "spec.server.tls.secretName"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := Validate([]byte(header+"spec:\n"+tc.spec), Options{})
			check(t, r.Diagnostics, tc.wants)
			js, err := json.Marshal(r.Diagnostics)
			if err != nil {
				t.Fatal(err)
			}
			for _, out := range []string{dump(r.Diagnostics), string(js)} {
				for _, v := range tc.values {
					if strings.Contains(out, v) {
						t.Errorf("output contains the secret value:\n%s", out)
					}
				}
			}
		})
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// AC13 and values-file secret scanning.
func TestPathsAndValuesFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cfgDir := filepath.Join(root, "repo", "platform")
	// A file outside the config directory that would trigger a secret error if read.
	writeFile(t, filepath.Join(root, "outside.yaml"), "adminPassword: hunter2\n")
	writeFile(t, filepath.Join(cfgDir, "values", "keda.yaml"), "resources:\n  limits: {cpu: 1}\n")
	writeFile(t, filepath.Join(cfgDir, "values", "leaky.yaml"), "a:\n  b:\n    clientSecret: hunter2\n")
	writeFile(t, filepath.Join(cfgDir, "values", "list.yaml"), "- a\n")
	if err := os.Symlink(filepath.Join(root, "outside.yaml"), filepath.Join(cfgDir, "values", "link.yaml")); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name          string
		valuesFiles   string
		knowledge     string
		allowExternal bool
		wants         []want
		wantFile      string
	}{
		{name: "relative file inside", valuesFiles: `["values/keda.yaml"]`},
		{name: "parent traversal rejected without reading (AC13)", valuesFiles: `["../../etc/passwd"]`, wants: []want{{code: EPathExternal, path: "spec.addons.keda.valuesFiles[0]"}}},
		{name: "traversal to existing secret file is not read", valuesFiles: `["../../outside.yaml"]`, wants: []want{{code: EPathExternal}}},
		{name: "absolute path outside rejected", valuesFiles: `["/etc/passwd"]`, wants: []want{{code: EPathExternal}}},
		{name: "symlink escaping rejected", valuesFiles: `["values/link.yaml"]`, wants: []want{{code: EPathExternal}}},
		{name: "external allowed with flag", valuesFiles: `["../../outside.yaml"]`, allowExternal: true, wants: []want{{code: ESecretInConfig, path: "adminPassword", line: 1, col: 16}}},
		{name: "missing file", valuesFiles: `["values/none.yaml"]`, wants: []want{{code: EFileNotFound, path: "spec.addons.keda.valuesFiles[0]"}}},
		{name: "secret inside values file", valuesFiles: `["values/leaky.yaml"]`, wants: []want{{code: ESecretInConfig, path: "a.b.clientSecret", line: 3, col: 19}}, wantFile: "values/leaky.yaml"},
		{name: "values file must be a mapping", valuesFiles: `["values/list.yaml"]`, wants: []want{{code: ESchemaType}}},
		{name: "knowledge dir may not exist yet", knowledge: `["./runbooks"]`},
		{name: "knowledge dir outside rejected", knowledge: `["../../"]`, wants: []want{{code: EPathExternal, path: "spec.knowledge.dirs[0]"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec := "spec:\n  addons:\n    keda:\n      enabled: true\n"
			if tc.valuesFiles != "" {
				spec += "      valuesFiles: " + tc.valuesFiles + "\n"
			}
			if tc.knowledge != "" {
				spec += "  knowledge:\n    dirs: " + tc.knowledge + "\n"
			}
			r := Validate([]byte(header+spec), Options{BaseDir: cfgDir, AllowExternalPaths: tc.allowExternal})
			check(t, r.Diagnostics, tc.wants)
			if strings.Contains(dump(r.Diagnostics), "hunter2") {
				t.Error("output contains the secret value")
			}
			if tc.wantFile != "" && r.Diagnostics[0].File != tc.wantFile {
				t.Errorf("file = %q, want %q", r.Diagnostics[0].File, tc.wantFile)
			}
		})
	}
}

func TestLoadFileReportsValuesFilePaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "v.yaml"), "password: hunter2\n")
	writeFile(t, filepath.Join(dir, "kaio.yaml"), header+"spec:\n  addons:\n    keda: {valuesFiles: [v.yaml]}\n")
	r := LoadFile(filepath.Join(dir, "kaio.yaml"), Options{})
	if len(r.Diagnostics) != 1 || r.Diagnostics[0].File != filepath.Join(dir, "v.yaml") || r.Diagnostics[0].Code != ESecretInConfig {
		t.Fatalf("got %s", dump(r.Diagnostics))
	}
}
