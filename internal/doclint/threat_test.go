package doclint

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const root = "../.."

// specFile returns the path of spec n, e.g. 500 → specs/500-….md.
func specFile(t *testing.T, n string) string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(root, "specs", n+"-*.md"))
	if err != nil || len(m) != 1 {
		t.Fatalf("spec %s: %v %v", n, m, err)
	}
	return m[0]
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// acState maps "500-AC6" to whether it is ticked, for every spec.
func acState(t *testing.T) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "specs", "[0-9][0-9][0-9]-*.md"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^- \[( |x)\] AC(\d+)\b`)
	out := map[string]bool{}
	for _, f := range files {
		n := filepath.Base(f)[:3]
		for _, m := range re.FindAllStringSubmatch(read(t, f), -1) {
			out[n+"-AC"+m[2]] = m[1] == "x"
		}
	}
	return out
}

type threat struct {
	id, refs string
	acs      []string // "500-AC6"
	controls []string // CI controls by name
}

var (
	threatRow = regexp.MustCompile(`(?m)^\| (T\d+) \|.*\| ([^|]+) \|$`)
	acRef     = regexp.MustCompile(`(\d{3})-AC(\d+)(?:[–-]AC(\d+))?`)
)

// controls are the CI controls the threat table may cite, each with a
// check that it exists in the repository.
var controls = map[string]func(t *testing.T) error{
	// Actions pinned by SHA, least-privilege tokens (ADR-0002, ADR-0003).
	"CI policy (ADR-0002)": pinnedActions,
	// gitleaks in pre-commit and CI.
	"pre-commit + CI": func(t *testing.T) error {
		if !strings.Contains(read(t, filepath.Join(root, ".pre-commit-config.yaml")), "id: gitleaks") {
			return fmt.Errorf("no gitleaks hook in .pre-commit-config.yaml")
		}
		if !strings.Contains(read(t, filepath.Join(root, ".github/workflows/security.yml")), "gitleaks") {
			return fmt.Errorf("no gitleaks job in security.yml")
		}
		return nil
	},
}

func threats(t *testing.T) []threat {
	t.Helper()
	var out []threat
	for _, m := range threatRow.FindAllStringSubmatch(read(t, specFile(t, "400")), -1) {
		th := threat{id: m[1], refs: strings.TrimSpace(m[2])}
		for _, r := range acRef.FindAllStringSubmatch(th.refs, -1) {
			from, _ := strconv.Atoi(r[2])
			to := from
			if r[3] != "" {
				to, _ = strconv.Atoi(r[3])
			}
			for i := from; i <= to; i++ {
				th.acs = append(th.acs, fmt.Sprintf("%s-AC%d", r[1], i))
			}
		}
		for name := range controls {
			if strings.Contains(th.refs, name) {
				th.controls = append(th.controls, name)
			}
		}
		out = append(out, th)
	}
	return out
}

// Spec 400 AC1: every threat T1–T20 cites an acceptance criterion or a
// CI control that exists.
func TestThreatsReferenceExistingControls(t *testing.T) {
	ths := threats(t)
	acs := acState(t)
	var ids []string
	for _, th := range ths {
		ids = append(ids, th.id)
		if len(th.acs)+len(th.controls) == 0 {
			t.Errorf("%s cites no acceptance criterion or known CI control: %q", th.id, th.refs)
		}
		for _, ac := range th.acs {
			if _, ok := acs[ac]; !ok {
				t.Errorf("%s cites %s, which does not exist", th.id, ac)
			}
		}
		for _, c := range th.controls {
			if err := controls[c](t); err != nil {
				t.Errorf("%s cites %q: %v", th.id, c, err)
			}
		}
	}
	for i := 1; i <= 20; i++ {
		if !slices.Contains(ids, fmt.Sprintf("T%d", i)) {
			t.Errorf("threat T%d is missing from the table", i)
		}
	}
}

// Spec 400 AC3: before a beta tag, every acceptance criterion the threat
// table cites is ticked (implemented and tested). make threat-check runs
// this with KAIO_RELEASE_CHECK=1; the release skill requires it.
func TestThreatsVerified(t *testing.T) {
	if os.Getenv("KAIO_RELEASE_CHECK") == "" {
		t.Skip("release check: set KAIO_RELEASE_CHECK=1 (make threat-check)")
	}
	acs := acState(t)
	for _, th := range threats(t) {
		for _, ac := range th.acs {
			if !acs[ac] {
				t.Errorf("%s: %s is not verified yet", th.id, ac)
			}
		}
	}
}

var frontRelated = regexp.MustCompile(`(?m)^related: \[(.*)\]`)

// Spec 400 AC2: every feature spec (100 and up) links the threat model in
// related, unless its front matter declares security_surface: none.
func TestSpecsLinkThreatModel(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(root, "specs", "[0-9][0-9][0-9]-*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		n := filepath.Base(f)[:3]
		if n < "100" || n == "400" {
			continue
		}
		s := read(t, f)
		front, _, _ := strings.Cut(strings.TrimPrefix(s, "---\n"), "\n---")
		if strings.Contains(front, "\nsecurity_surface: none") {
			continue
		}
		m := frontRelated.FindStringSubmatch(front)
		if m == nil || !slices.Contains(strings.Split(strings.ReplaceAll(m[1], " ", ""), ","), "spec-400") {
			t.Errorf("%s adds a listener, credential or trust boundary but does not list spec-400 in related (or declare security_surface: none)", filepath.Base(f))
		}
	}
}

var usesLine = regexp.MustCompile(`(?m)^\s*-?\s*uses:\s*(\S+)(.*)$`)

// pinnedActions checks every workflow: actions pinned to a full commit SHA
// with a version comment, and a top-level read-only default token.
func pinnedActions(t *testing.T) error {
	files, err := filepath.Glob(filepath.Join(root, ".github/workflows/*.yml"))
	if err != nil {
		return err
	}
	sha := regexp.MustCompile(`@[0-9a-f]{40}$`)
	for _, f := range files {
		s := read(t, f)
		// scorecard.yml keeps scorecard-action's documented read-all, which
		// is read-only too; its one job narrows it further.
		if !strings.Contains(s, "\npermissions:\n  contents: read\n") &&
			(filepath.Base(f) != "scorecard.yml" || !strings.Contains(s, "\npermissions: read-all\n")) {
			return fmt.Errorf("%s: no top-level permissions: contents: read", filepath.Base(f))
		}
		for _, m := range usesLine.FindAllStringSubmatch(s, -1) {
			if strings.HasPrefix(m[1], "./") {
				continue
			}
			if !sha.MatchString(m[1]) || !regexp.MustCompile(`# v\d`).MatchString(m[2]) {
				return fmt.Errorf("%s: %s is not pinned to a SHA with a # vX.Y.Z comment", filepath.Base(f), m[1])
			}
		}
	}
	return nil
}
