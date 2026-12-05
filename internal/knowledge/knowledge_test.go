package knowledge

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/internal/doctor"
)

func load(t *testing.T) *Base {
	t.Helper()
	b, err := Load(Options{Version: "v0.1.0-test"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// spec 001 AC15, spec 300 AC9: every rule ID in the build, and the
// synthetic platform.metrics-unavailable, has a document with cause,
// impact and remediation.
func TestEveryRuleHasADocument(t *testing.T) {
	t.Parallel()
	b := load(t)
	var ids []string
	for _, r := range doctor.AllRules() {
		ids = append(ids, r.ID)
	}
	for _, id := range ids {
		d, ok := b.Rule(id)
		if !ok {
			t.Errorf("%s: no document", id)
			continue
		}
		if d.URI() != doctor.KnowledgeRef(id) || d.Source != SourceKAIO || d.Version != "v0.1.0-test" || d.Title == "" {
			t.Errorf("%s: %s %s %s %q", id, d.URI(), d.Source, d.Version, d.Title)
		}
		for _, h := range []string{"Cause", "Impact"} {
			if s, ok := d.Section(h); !ok || s.Body == "" {
				t.Errorf("%s: no %s section", id, h)
			}
		}
		if s, ok := d.Section("Remediation"); !ok || s.Body == "" || d.Rule != id {
			t.Errorf("%s: remediation not merged from the registry", id)
		}
	}
	// No document for a rule that does not exist.
	for _, p := range b.Paths() {
		if id, ok := strings.CutPrefix(p, "rules/"); ok && !slices.Contains(ids, id) {
			t.Errorf("document %s explains no rule", p)
		}
	}
}

// Every addon has a runbook, and every kaio://knowledge/ link in rule
// remediations and documents resolves.
func TestRunbooksAndLinks(t *testing.T) {
	t.Parallel()
	b := load(t)
	reg, err := registry.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range reg.Names() {
		if _, ok := b.Runbook(name); !ok {
			t.Errorf("addon %s: no runbook", name)
		}
	}
	link := regexp.MustCompile(`kaio://knowledge/[a-z0-9./-]+[a-z0-9]`)
	check := func(where, text string) {
		for _, l := range link.FindAllString(text, -1) {
			if _, ok := b.Get(l); !ok {
				t.Errorf("%s: dead link %s", where, l)
			}
		}
	}
	for _, r := range doctor.AllRules() {
		check(r.ID, r.Remediation+" "+r.Summary)
	}
	for _, p := range b.Paths() {
		d, _ := b.Get(p)
		check(p, d.Markdown())
	}
}

func TestSearchRanksTheRightDocument(t *testing.T) {
	t.Parallel()
	b := load(t)
	for q, want := range map[string]string{
		"certificate expires soon renew":           "rules/cert-manager.certificate-expiring",
		"cert-manager.certificate-renewal-failing": "rules/cert-manager.certificate-renewal-failing",
		"migrate ingress-nginx to Gateway API":     "runbooks/ingress-nginx-to-gateway-api",
		"kubeadm certs renew":                      "runbooks/kubeadm-certs-renew",
		"PVC stuck Pending":                        "rules/storage.pvc-pending",
		"KEDA prometheus query error":              "rules/keda.trigger-query-error",
	} {
		rs := b.Search(q, 3)
		if !slices.ContainsFunc(rs, func(r Result) bool { return r.Path == want }) {
			t.Errorf("%q: %s not in the top 3: %+v", q, want, rs)
		}
	}
	if got := b.Search("zzqxv qqvzx", 5); len(got) != 0 {
		t.Errorf("unexpected hits: %+v", got)
	}
	if got := b.Search("certificate", 100); len(got) != MaxResults {
		t.Errorf("limit: %d results", len(got))
	}
	a, c := b.Search("volume", 20), b.Search("volume", 20)
	if !slices.Equal(a, c) {
		t.Error("ranking is not deterministic")
	}
	for _, r := range a {
		if r.URI != "kaio://knowledge/"+r.Path || r.Snippet == "" || len([]rune(r.Snippet)) > snippetLen+1 {
			t.Errorf("result %+v", r)
		}
	}
}

func TestTokenize(t *testing.T) {
	t.Parallel()
	got := tokenize("Why is cert-manager.certificate-expiring firing? Zürich_2026")
	want := []string{"cert", "manager", "certificate", "expiring", "firing", "zürich", "2026"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestParse(t *testing.T) {
	t.Parallel()
	d, err := parse("local/x/doc", []byte("# Heading title\r\nintro\r\n## One\r\nbody one\r\n\r\n## Two\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Section{{Body: "intro"}, {Heading: "One", Body: "body one"}, {Heading: "Two"}}
	if d.Title != "Heading title" || !slices.Equal(d.Sections, want) {
		t.Errorf("%+v", d)
	}
	if _, err := parse("x", []byte("---\ntitle: x\n")); err == nil {
		t.Error("unterminated front matter accepted")
	}
	d, _ = parse("dir/name", []byte("no heading"))
	if d.Title != "name" {
		t.Errorf("title %q", d.Title)
	}
}

// spec 001 AC16: local runbooks are searchable; symlinks, oversized and
// non-Markdown files are skipped; nothing is written.
func TestLocalRunbooks(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "team")
	outside := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "oncall", "database.md"), "# Database failover\n\n## Steps\n\nPromote the replica named quokka-db.\n")
	write(filepath.Join(dir, "notes.txt"), "quokka text file")
	write(filepath.Join(dir, "big.md"), "quokka "+strings.Repeat("x", MaxLocalFileSize))
	write(filepath.Join(outside, "secret.md"), "# Outside\n\nquokka outside the directory\n")
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}
	before := listing(t, dir)
	var warn strings.Builder
	b, err := Load(Options{Version: "v0", Dirs: []string{dir}, Warn: &warn})
	if err != nil {
		t.Fatal(err)
	}
	rs := b.Search("quokka", 10)
	if len(rs) != 1 || rs[0].Path != "local/team/oncall/database" || rs[0].Source != SourceLocal || rs[0].Section != "Steps" {
		t.Fatalf("results %+v", rs)
	}
	if !strings.Contains(warn.String(), "symlink") || !strings.Contains(warn.String(), "larger than") {
		t.Errorf("warnings: %s", warn.String())
	}
	if after := listing(t, dir); !slices.Equal(before, after) {
		t.Errorf("directory changed: %v -> %v", before, after)
	}
	if _, err := Load(Options{Dirs: []string{filepath.Join(dir, "missing")}}); err == nil {
		t.Error("missing directory accepted")
	}
}

func listing(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, p+" "+fi.ModTime().String())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// ADR-0016: building the index stays well below 100 ms.
func BenchmarkLoad(b *testing.B) {
	for b.Loop() {
		if _, err := Load(Options{Version: "v0"}); err != nil {
			b.Fatal(err)
		}
	}
}

func TestSearchDoc(t *testing.T) {
	t.Parallel()
	b := load(t)
	rs := b.SearchDoc("kaio://knowledge/runbooks/keda", "certificate prometheus", 20)
	if len(rs) == 0 {
		t.Fatal("no sections")
	}
	for _, r := range rs {
		if r.Path != "runbooks/keda" {
			t.Errorf("result from %s", r.Path)
		}
	}
	if rs := b.SearchDoc("runbooks/nope", "certificate", 5); len(rs) != 0 {
		t.Errorf("unknown document: %v", rs)
	}
}
