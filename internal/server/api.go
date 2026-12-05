package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/internal/knowledge"
	"github.com/just-salad-2712/kaio/internal/mcpserver"
	"github.com/just-salad-2712/kaio/internal/redact"
	"github.com/just-salad-2712/kaio/internal/scan"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// API page sizes.
const (
	defaultFindingsLimit = 100
	maxFindingsLimit     = 500
)

// FindingsData is the data of GET /api/v1alpha1/findings. Findings carry
// a stable ID (a hash of rule and resource) as their ref; their untrusted
// evidence is in the envelope's clusterData, as over MCP.
type FindingsData struct {
	Scan          *scan.Meta              `json:"scan,omitempty"`
	Platform      string                  `json:"platform,omitempty"`
	RulesRun      int                     `json:"rulesRun"`
	TotalFindings int                     `json:"totalFindings"`
	Offset        int                     `json:"offset"`
	Findings      []mcpserver.FindingData `json:"findings"`
	RuleErrors    []mcpserver.RuleError   `json:"ruleErrors"`
}

// AuditData is the data of GET /api/v1alpha1/audit: the newest records
// of every replica, oldest first. Records never hold argument values.
type AuditData struct {
	Records []store.AuditEvent `json:"records"`
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	e := mcpserver.ToError(r.Context(), err)
	code := http.StatusInternalServerError
	switch e.Code {
	case mcpserver.EInvalidArgument:
		code = http.StatusBadRequest
	case mcpserver.ENotFound, mcpserver.ENotInstalled:
		code = http.StatusNotFound
	case mcpserver.ETimeout:
		code = http.StatusGatewayTimeout
	case mcpserver.EForbidden:
		// The server's own identity was refused by the API server.
		code = http.StatusBadGateway
	}
	if code == http.StatusInternalServerError || code == http.StatusBadGateway {
		s.opts.Log.Error("api call failed", "route", r.Pattern, "code", e.Code, "error", e.Message)
	}
	writeError(w, code, e)
}

// ok redacts the envelope (spec 300 §4.3) and writes it.
func ok[T any](s *Server, w http.ResponseWriter, r *http.Request, env mcpserver.Envelope[T]) {
	env, err := redact.Value(env)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, env)
}

func invalid(msg string) *mcpserver.Error {
	return &mcpserver.Error{Code: mcpserver.EInvalidArgument, Message: msg}
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	st, err := s.opts.Backend.Status(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(s, w, r, mcpserver.NewEnvelope(*st, nil))
}

// report reads the findings selected by the addon, minSeverity and
// security query parameters. The stored scan holds all rules, so
// security findings are included unless security=false.
func (s *Server) report(r *http.Request) (*doctor.Report, []int, error) {
	q := r.URL.Query()
	opts := doctor.Options{Addon: q.Get("addon"), Security: q.Get("security") != "false"}
	var minSev doctor.Severity
	if v := q.Get("minSeverity"); v != "" {
		sev, err := doctor.ParseSeverity(v)
		if err != nil {
			return nil, nil, invalid("invalid minSeverity: use info, low, medium, high or critical")
		}
		minSev = sev
	}
	rep, err := s.opts.Backend.Doctor(r.Context(), opts)
	if err != nil {
		return nil, nil, err
	}
	var out []int
	for i, f := range rep.Findings {
		if f.Severity >= minSev {
			out = append(out, i)
		}
	}
	return rep, out, nil
}

func intParam(r *http.Request, name string, def, lo, hi int) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, invalid(name + " must be an integer from " + strconv.Itoa(lo) + " to " + strconv.Itoa(hi))
	}
	return n, nil
}

func (s *Server) findings(w http.ResponseWriter, r *http.Request) {
	limit, err := intParam(r, "limit", defaultFindingsLimit, 1, maxFindingsLimit)
	if err == nil {
		var offset int
		if offset, err = intParam(r, "offset", 0, 0, 1<<30); err == nil {
			s.findingsPage(w, r, limit, offset)
			return
		}
	}
	s.fail(w, r, err)
}

func (s *Server) findingsPage(w http.ResponseWriter, r *http.Request, limit, offset int) {
	rep, fs, err := s.report(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data := FindingsData{Platform: rep.Platform, RulesRun: len(rep.Rules), TotalFindings: len(fs), Offset: offset,
		Findings: []mcpserver.FindingData{}, RuleErrors: []mcpserver.RuleError{}}
	data.Scan = s.latestScan(r)
	for _, e := range rep.Errors {
		data.RuleErrors = append(data.RuleErrors, mcpserver.RuleError{Rule: e.Rule, Error: mcpserver.Untrusted(e.Error)})
	}
	ids := FindingIDs(rep.Findings)
	items := []mcpserver.Item{}
	for _, i := range fs[min(offset, len(fs)):min(offset+limit, len(fs))] {
		fd, its := split(rep.Findings[i], ids[i])
		data.Findings = append(data.Findings, fd)
		items = append(items, its...)
	}
	env := mcpserver.NewEnvelope(data, items)
	env.Truncated = offset+limit < len(fs)
	ok(s, w, r, env)
}

func (s *Server) latestScan(r *http.Request) *scan.Meta {
	if s.opts.LatestScan == nil {
		return nil
	}
	m, err := s.opts.LatestScan(r.Context())
	if err != nil {
		if !errors.Is(err, scan.ErrNoScan) {
			s.opts.Log.Warn("reading the latest scan failed", "error", err)
		}
		return nil
	}
	return m
}

func split(f doctor.Finding, id string) (mcpserver.FindingData, []mcpserver.Item) {
	fd, items := mcpserver.SplitFinding(0, f)
	fd.Ref = id
	for i := range items {
		items[i].Ref = id
	}
	return fd, items
}

// FindingDetail is the data of GET /api/v1alpha1/findings/{id}: the
// finding and its knowledge document.
type FindingDetail struct {
	Finding   mcpserver.FindingData `json:"finding"`
	Knowledge *knowledge.Doc        `json:"knowledge,omitempty"`
}

func (s *Server) finding(w http.ResponseWriter, r *http.Request) {
	want := r.PathValue("id")
	rep, err := s.opts.Backend.Doctor(r.Context(), doctor.Options{Security: true})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for i, id := range FindingIDs(rep.Findings) {
		if id != want {
			continue
		}
		f := rep.Findings[i]
		fd, items := split(f, id)
		d := FindingDetail{Finding: fd}
		if doc, found := s.opts.Knowledge.Rule(f.ID); found {
			d.Knowledge = &doc
		}
		ok(s, w, r, mcpserver.NewEnvelope(d, items))
		return
	}
	s.fail(w, r, &mcpserver.Error{Code: mcpserver.ENotFound, Message: "no finding with this ID in the latest scan", Hint: "list findings again; IDs of resolved findings disappear"})
}

// FindingIDs returns a stable ID for each finding: a hash of its rule
// and resource, so the same problem keeps its ID across scans. Findings
// sharing rule and resource are numbered in order.
func FindingIDs(fs []doctor.Finding) []string {
	out := make([]string, len(fs))
	seen := map[string]int{}
	for i, f := range fs {
		k := f.ID + "\x00" + f.Addon
		if f.Resource != nil {
			k += "\x00" + f.Resource.Kind + "\x00" + f.Resource.Namespace + "\x00" + f.Resource.Name
		}
		n := seen[k]
		seen[k]++
		if n > 0 {
			k += "\x00" + strconv.Itoa(n)
		}
		sum := sha256.Sum256([]byte(k))
		out[i] = hex.EncodeToString(sum[:8])
	}
	return out
}

func (s *Server) plan(w http.ResponseWriter, r *http.Request) {
	p, err := s.opts.Backend.Plan(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(s, w, r, mcpserver.NewEnvelope(*p, nil))
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if strings.TrimSpace(q) == "" {
		s.fail(w, r, invalid("q is empty"))
		return
	}
	limit, err := intParam(r, "limit", 5, 1, knowledge.MaxResults)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rs := s.opts.Knowledge.Search(q, limit)
	if rs == nil {
		rs = []knowledge.Result{}
	}
	ok(s, w, r, mcpserver.NewEnvelope(mcpserver.SearchData{Results: rs}, nil))
}

func (s *Server) auditRecords(w http.ResponseWriter, r *http.Request) {
	data := AuditData{Records: []store.AuditEvent{}}
	if s.opts.Ring != nil {
		recs, err := s.opts.Ring.Records(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		data.Records = append(data.Records, recs...)
	}
	ok(s, w, r, mcpserver.NewEnvelope(data, nil))
}
