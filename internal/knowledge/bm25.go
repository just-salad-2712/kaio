package knowledge

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
)

// Okapi BM25 parameters (ADR-0016).
const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// stopWords are dropped from documents and queries.
var stopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true, "by": true,
	"for": true, "from": true, "has": true, "how": true, "i": true, "in": true, "is": true, "it": true,
	"its": true, "my": true, "of": true, "on": true, "or": true, "that": true, "the": true, "this": true,
	"to": true, "was": true, "what": true, "when": true, "why": true, "with": true,
}

// tokenize splits text into lower-cased words of letters and digits; dots,
// dashes and every other character separate words.
func tokenize(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if !stopWords[w] {
			out = append(out, w)
		}
	}
	return out
}

type posting struct {
	chunk int
	tf    int
}

type chunk struct {
	path    string
	section int
	length  int
}

type index struct {
	chunks   []chunk
	postings map[string][]posting
	avgLen   float64
}

type hit struct {
	path    string
	section int
	score   float64
}

// newIndex indexes every section of every document; a section's text is
// its document title (twice), its heading and its body.
func newIndex(docs map[string]Doc) *index {
	ix := &index{postings: map[string][]posting{}}
	paths := make([]string, 0, len(docs))
	for p := range docs {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	total := 0
	for _, p := range paths {
		d := docs[p]
		for i, s := range d.Sections {
			toks := tokenize(d.Title + " " + d.Title + " " + s.Heading + " " + s.Body)
			tf := map[string]int{}
			for _, t := range toks {
				tf[t]++
			}
			id := len(ix.chunks)
			ix.chunks = append(ix.chunks, chunk{path: p, section: i, length: len(toks)})
			for t, n := range tf {
				ix.postings[t] = append(ix.postings[t], posting{chunk: id, tf: n})
			}
			total += len(toks)
		}
	}
	if len(ix.chunks) > 0 {
		ix.avgLen = float64(total) / float64(len(ix.chunks))
	}
	return ix
}

// search returns the limit best sections; keep, when set, selects the
// documents searched.
func (ix *index) search(query string, limit int, keep func(path string) bool) []hit {
	scores := map[int]float64{}
	n := float64(len(ix.chunks))
	seen := map[string]bool{}
	for _, t := range tokenize(query) {
		if seen[t] {
			continue
		}
		seen[t] = true
		ps := ix.postings[t]
		if len(ps) == 0 {
			continue
		}
		df := float64(len(ps))
		idf := math.Log(1 + (n-df+0.5)/(df+0.5))
		for _, p := range ps {
			if keep != nil && !keep(ix.chunks[p.chunk].path) {
				continue
			}
			tf := float64(p.tf)
			norm := bm25K1 * (1 - bm25B + bm25B*float64(ix.chunks[p.chunk].length)/ix.avgLen)
			scores[p.chunk] += idf * tf * (bm25K1 + 1) / (tf + norm)
		}
	}
	hits := make([]hit, 0, len(scores))
	for id, s := range scores {
		c := ix.chunks[id]
		hits = append(hits, hit{path: c.path, section: c.section, score: math.Round(s*1000) / 1000})
	}
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(b.score, a.score), strings.Compare(a.path, b.path), cmp.Compare(a.section, b.section))
	})
	return hits[:min(len(hits), limit)]
}
