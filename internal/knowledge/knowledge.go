// Package knowledge is KAIO's knowledge base: the embedded pack (one
// document per doctor rule, runbooks) and local runbooks from the
// directories the user configures, searchable with an in-memory BM25 index
// (spec 001 §4.6, ADR-0016). Nothing is written to disk.
package knowledge

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/just-salad-2712/kaio/internal/doctor"
)

//go:embed pack
var pack embed.FS

// Sources of a document.
const (
	SourceKAIO  = "kaio"
	SourceLocal = "local"
)

// Limits for local runbooks (ADR-0016).
const (
	MaxLocalFiles    = 1000
	MaxLocalFileSize = 256 << 10
)

// Doc is one knowledge document.
type Doc struct {
	// Path is the document's path without extension, e.g.
	// "rules/cert-manager.certificate-expiring" or "local/team/oncall".
	Path    string `json:"path"`
	Title   string `json:"title"`
	Source  string `json:"source"`
	Version string `json:"version"`
	// Rule is the doctor rule ID the document explains, if any.
	Rule     string    `json:"rule,omitempty"`
	Addon    string    `json:"addon,omitempty"`
	Sections []Section `json:"sections"`
}

// Section is a "## " section of a document; the text before the first
// heading has an empty heading.
type Section struct {
	Heading string `json:"heading"`
	Body    string `json:"body"`
}

// URI is the document's kaio://knowledge/ URI.
func (d Doc) URI() string { return "kaio://knowledge/" + d.Path }

// Markdown renders the document.
func (d Doc) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", d.Title)
	for _, s := range d.Sections {
		if s.Heading != "" {
			fmt.Fprintf(&b, "\n## %s\n", s.Heading)
		}
		if s.Body != "" {
			fmt.Fprintf(&b, "\n%s\n", s.Body)
		}
	}
	return b.String()
}

// Section returns the section with heading h (case-insensitive).
func (d Doc) Section(h string) (Section, bool) {
	i := slices.IndexFunc(d.Sections, func(s Section) bool { return strings.EqualFold(s.Heading, h) })
	if i < 0 {
		return Section{}, false
	}
	return d.Sections[i], true
}

// Base is the loaded knowledge: documents by path and their index.
type Base struct {
	docs  map[string]Doc
	index *index
}

// Options configure Load.
type Options struct {
	// Version is the KAIO version, the version of the embedded pack.
	Version string
	// Dirs are local runbook directories.
	Dirs []string
	// Warn receives one line per skipped local file; nil discards them.
	Warn io.Writer
}

// Load reads the embedded pack, merged with the doctor rule registry, and
// the local runbook directories, and indexes them.
func Load(o Options) (*Base, error) {
	if o.Warn == nil {
		o.Warn = io.Discard
	}
	b := &Base{docs: map[string]Doc{}}
	err := fs.WalkDir(pack, "pack", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := pack.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}
		doc, err := parse(strings.TrimSuffix(strings.TrimPrefix(p, "pack/"), ".md"), data)
		if err != nil {
			return err
		}
		doc.Source, doc.Version = SourceKAIO, o.Version
		b.docs[doc.Path] = doc
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("knowledge pack: %w", err)
	}
	if err := b.mergeRules(); err != nil {
		return nil, err
	}
	n := 0
	for _, dir := range o.Dirs {
		if err := b.loadDir(dir, &n, o.Warn); err != nil {
			return nil, err
		}
	}
	b.index = newIndex(b.docs)
	return b, nil
}

// mergeRules adds each rule's summary, severity and remediation from the
// registry to its document, so the two never disagree.
func (b *Base) mergeRules() error {
	for _, r := range doctor.AllRules() {
		p := "rules/" + r.ID
		d, ok := b.docs[p]
		if !ok {
			return fmt.Errorf("knowledge pack: no document for rule %s", r.ID)
		}
		d.Rule, d.Addon = r.ID, r.Addon
		head := []Section{{Body: fmt.Sprintf("Rule `%s`, severity %s. %s", r.ID, r.Severity, r.Summary)}}
		rem := Section{Heading: "Remediation", Body: r.Remediation}
		var refs []Section
		rest := d.Sections[:0:0]
		for _, s := range d.Sections {
			switch {
			case s.Heading == "" && strings.TrimSpace(s.Body) == "":
			case s.Heading == "References":
				refs = append(refs, s)
			default:
				rest = append(rest, s)
			}
		}
		d.Sections = slices.Concat(head, rest, []Section{rem}, refs)
		b.docs[p] = d
	}
	return nil
}

func (b *Base) loadDir(dir string, n *int, warn io.Writer) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("knowledge dir %s: %w", dir, err)
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return fmt.Errorf("knowledge dir %s: not a readable directory", dir)
	}
	name := filepath.Base(root)
	//nolint:wrapcheck // every error returned by the callback is wrapped with the directory
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("knowledge dir %s: %w", dir, err)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			fmt.Fprintf(warn, "knowledge: skipping symlink %s\n", p)
			return nil
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".md") {
			return nil
		}
		if *n >= MaxLocalFiles {
			fmt.Fprintf(warn, "knowledge: more than %d local files, skipping %s\n", MaxLocalFiles, p)
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return fmt.Errorf("knowledge dir %s: %w", dir, err)
		}
		if fi.Size() > MaxLocalFileSize {
			fmt.Fprintf(warn, "knowledge: %s is larger than %d KiB, skipping\n", p, MaxLocalFileSize>>10)
			return nil
		}
		data, err := os.ReadFile(p) //nolint:gosec // a file under a directory the user configured, read only
		if err != nil {
			return fmt.Errorf("knowledge dir %s: %w", dir, err)
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return fmt.Errorf("knowledge dir %s: %w", dir, err)
		}
		doc, err := parse(path.Join("local", name, strings.TrimSuffix(filepath.ToSlash(rel), filepath.Ext(rel))), data)
		if err != nil {
			fmt.Fprintf(warn, "knowledge: skipping %s: %v\n", p, err)
			return nil
		}
		doc.Source = SourceLocal
		b.docs[doc.Path] = doc
		*n++
		return nil
	})
}

type frontMatter struct {
	Title string `json:"title"`
	Rule  string `json:"rule"`
	Addon string `json:"addon"`
}

// parse reads optional YAML front matter and splits the Markdown body into
// "## " sections. Without a title, the first "# " heading or the path is
// the title.
func parse(p string, data []byte) (Doc, error) {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	doc := Doc{Path: p}
	body := string(data)
	if rest, ok := strings.CutPrefix(body, "---\n"); ok {
		fm, after, found := strings.Cut(rest, "\n---\n")
		if !found {
			return Doc{}, errors.New("unterminated front matter")
		}
		var m frontMatter
		if err := yaml.Unmarshal([]byte(fm), &m); err != nil {
			return Doc{}, fmt.Errorf("front matter: %w", err)
		}
		doc.Title, doc.Rule, doc.Addon = m.Title, m.Rule, m.Addon
		body = after
	}
	cur := Section{}
	var lines []string
	flush := func() {
		cur.Body = strings.TrimSpace(strings.Join(lines, "\n"))
		if cur.Heading != "" || cur.Body != "" {
			doc.Sections = append(doc.Sections, cur)
		}
		lines = nil
	}
	for _, l := range strings.Split(body, "\n") {
		switch {
		case strings.HasPrefix(l, "## "):
			flush()
			cur = Section{Heading: strings.TrimSpace(l[3:])}
		case strings.HasPrefix(l, "# ") && doc.Title == "" && len(doc.Sections) == 0 && len(lines) == 0:
			doc.Title = strings.TrimSpace(l[2:])
		default:
			lines = append(lines, l)
		}
	}
	flush()
	if doc.Title == "" {
		doc.Title = path.Base(p)
	}
	return doc, nil
}

// Get returns the document at path (with or without the
// kaio://knowledge/ prefix).
func (b *Base) Get(p string) (Doc, bool) {
	d, ok := b.docs[strings.TrimPrefix(p, "kaio://knowledge/")]
	return d, ok
}

// Rule returns the document explaining a doctor rule.
func (b *Base) Rule(id string) (Doc, bool) { return b.Get("rules/" + id) }

// Runbook returns the runbook of an addon.
func (b *Base) Runbook(addon string) (Doc, bool) { return b.Get("runbooks/" + addon) }

// Paths lists every document path, sorted.
func (b *Base) Paths() []string {
	ps := make([]string, 0, len(b.docs))
	for p := range b.docs {
		ps = append(ps, p)
	}
	slices.Sort(ps)
	return ps
}

// Result is one search hit: a section of a document.
type Result struct {
	Path    string  `json:"path"`
	URI     string  `json:"uri"`
	Title   string  `json:"title"`
	Section string  `json:"section,omitempty"`
	Snippet string  `json:"snippet"`
	Source  string  `json:"source"`
	Version string  `json:"version,omitempty"`
	Score   float64 `json:"score"`
}

// MaxResults bounds a search.
const MaxResults = 20

// snippetLen bounds a result's snippet, in runes.
const snippetLen = 300

// Search ranks sections by BM25 against query and returns at most limit
// results (1..MaxResults).
func (b *Base) Search(query string, limit int) []Result {
	return b.search(query, limit, nil)
}

// SearchDoc ranks the sections of one document against query.
func (b *Base) SearchDoc(path, query string, limit int) []Result {
	path = strings.TrimPrefix(path, "kaio://knowledge/")
	return b.search(query, limit, func(p string) bool { return p == path })
}

func (b *Base) search(query string, limit int, keep func(string) bool) []Result {
	limit = min(max(limit, 1), MaxResults)
	var out []Result
	for _, h := range b.index.search(query, limit, keep) {
		d := b.docs[h.path]
		s := d.Sections[h.section]
		out = append(out, Result{
			Path: d.Path, URI: d.URI(), Title: d.Title, Section: s.Heading,
			Snippet: snippet(s.Body), Source: d.Source, Version: d.Version, Score: h.score,
		})
	}
	return out
}

func snippet(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > snippetLen {
		return string(r[:snippetLen]) + "…"
	}
	return s
}
