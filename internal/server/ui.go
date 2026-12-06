package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/internal/knowledge"
	"github.com/just-salad-2712/kaio/internal/mcpserver"
	"github.com/just-salad-2712/kaio/internal/scan"
	"github.com/just-salad-2712/kaio/pkg/store"
	"github.com/just-salad-2712/kaio/web"
)

// uiPageSize is the number of findings per page.
const uiPageSize = 50

// uiPages are the page templates; each is parsed with layout.html.
var uiPages = []string{"message", "overview", "findings", "finding", "savings", "plan", "knowledge", "audit"}

type uiAssets struct {
	css     []byte
	cssPath string
	pages   map[string]*template.Template
}

// loadUI parses the embedded templates once. html/template escapes every
// value by context; no page converts data to template.HTML (ADR-0008).
var loadUI = sync.OnceValues(func() (*uiAssets, error) {
	css, err := web.Static.ReadFile("static/kaio.css")
	if err != nil {
		return nil, fmt.Errorf("ui: %w", err)
	}
	sum := sha256.Sum256(css)
	a := &uiAssets{css: css, cssPath: "/static/kaio-" + hex.EncodeToString(sum[:6]) + ".css", pages: map[string]*template.Template{}}
	base, err := template.ParseFS(web.Templates, "templates/layout.html")
	if err != nil {
		return nil, fmt.Errorf("ui: %w", err)
	}
	for _, name := range uiPages {
		t, err := base.Clone()
		if err == nil {
			t, err = t.ParseFS(web.Templates, "templates/"+name+".html")
		}
		if err != nil {
			return nil, fmt.Errorf("ui: %s: %w", name, err)
		}
		a.pages[name] = t
	}
	return a, nil
})

type navItem struct {
	Href, Label string
	Current     bool
}

// view is what layout.html renders.
type view struct {
	Title, CSS, Platform, User, CSRF, Version string
	Nav                                       []navItem
	Error                                     *mcpserver.Error
	Data                                      any
}

var navPages = []navItem{
	{Href: "/", Label: "Overview"}, {Href: "/findings", Label: "Findings"}, {Href: "/savings", Label: "Savings"},
	{Href: "/plan", Label: "Plan"}, {Href: "/knowledge", Label: "Knowledge"}, {Href: "/audit", Label: "Audit log"},
}

// render writes page name with status. A template error is a KAIO bug:
// logged, answered with a bare 500.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, v view) {
	a, err := loadUI()
	if err != nil {
		s.opts.Log.Error("ui templates", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	v.CSS, v.Version = a.cssPath, s.opts.Version
	if r != nil {
		if id, ok := identityFrom(r.Context()); ok {
			v.User, v.CSRF = id.Name, csrfToken(r.Context())
			for _, n := range navPages {
				n.Current = n.Href == r.URL.Path || (n.Href != "/" && strings.HasPrefix(r.URL.Path, n.Href+"/"))
				v.Nav = append(v.Nav, n)
			}
		}
	}
	var b bytes.Buffer
	if err := a.pages[name].ExecuteTemplate(&b, "layout", v); err != nil {
		s.opts.Log.Error("ui render", "page", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if rec, ok := w.(*statusRecorder); ok && status >= 400 && v.Error != nil {
		rec.errCode = v.Error.Code
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b.Bytes())
}

type messageData struct{ Text, Link string }

func discardLog() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }

// page writes a message page (sign-in, errors) without navigation.
func page(w http.ResponseWriter, status int, title, text, link string) {
	(&Server{opts: Options{Log: discardLog()}}).render(w, nil, status, "message", view{Title: title, Data: messageData{text, link}})
}

// uiError renders err on a message page titled title, with the API's status mapping.
func (s *Server) uiError(w http.ResponseWriter, r *http.Request, title string, err error) {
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
		code = http.StatusBadGateway
	}
	if code >= http.StatusInternalServerError {
		s.opts.Log.Error("ui page failed", "route", r.Pattern, "code", e.Code, "error", e.Message)
	}
	s.render(w, r, code, "message", view{Title: title, Error: e, Data: messageData{}})
}

func (s *Server) uiRoutes(mux *http.ServeMux) {
	ui := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, s.uiChain(pattern, h))
	}
	ui("GET /{$}", s.uiOverview)
	ui("GET /findings", s.uiFindings)
	ui("GET /findings/{id}", s.uiFinding)
	ui("GET /savings", s.uiSavings)
	ui("GET /plan", s.uiPlan)
	ui("GET /knowledge", s.uiKnowledge)
	ui("GET /audit", s.uiAudit)
	// The stylesheet is public: the sign-in page uses it, and it holds
	// nothing about the cluster.
	mux.HandleFunc("GET /static/{name}", s.static)
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	a, err := loadUI()
	if err != nil || "/static/"+r.PathValue("name") != a.cssPath {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(a.css)
}

type severityCount struct {
	Severity string
	N        int
}

type overviewData struct {
	Scan                     *scan.Meta
	Status                   *mcpserver.Status
	Counts                   []severityCount
	Total, Rules, RuleErrors int
}

func (s *Server) uiOverview(w http.ResponseWriter, r *http.Request) {
	rep, err := s.opts.Backend.Doctor(r.Context(), doctor.Options{Security: true})
	if err != nil {
		s.uiError(w, r, "Overview", err)
		return
	}
	d := overviewData{Scan: s.latestScan(r), Total: len(rep.Findings), Rules: len(rep.Rules), RuleErrors: len(rep.Errors)}
	for sev := doctor.Critical; sev >= doctor.Info; sev-- {
		n := 0
		for _, f := range rep.Findings {
			if f.Severity == sev {
				n++
			}
		}
		d.Counts = append(d.Counts, severityCount{sev.String(), n})
	}
	v := view{Title: "Overview", Platform: rep.Platform, Data: d}
	if st, err := s.opts.Backend.Status(r.Context()); err == nil {
		d.Status = st
		v.Data = d
	} else {
		v.Error = mcpserver.ToError(r.Context(), err)
	}
	s.render(w, r, http.StatusOK, "overview", v)
}

type option struct {
	Value, Label string
	Selected     bool
}

type findingRow struct {
	Ref, Rule, Severity, Resource, Message string
}

type findingsData struct {
	Addon                string
	Severities, Security []option
	Total, From, To      int
	Rows                 []findingRow
	Prev, Next           string
}

func resourceName(res *doctor.Resource) string {
	if res == nil {
		return ""
	}
	if res.Namespace != "" {
		return res.Kind + " " + res.Namespace + "/" + res.Name
	}
	return res.Kind + " " + res.Name
}

func (s *Server) uiFindings(w http.ResponseWriter, r *http.Request) {
	offset, err := intParam(r, "offset", 0, 0, 1<<30)
	if err != nil {
		s.uiError(w, r, "Findings", err)
		return
	}
	rep, idx, err := s.report(r)
	if err != nil {
		s.uiError(w, r, "Findings", err)
		return
	}
	q := r.URL.Query()
	d := findingsData{Addon: q.Get("addon"), Total: len(idx)}
	d.Severities = append(d.Severities, option{Value: "", Label: "Any", Selected: q.Get("minSeverity") == ""})
	for sev := doctor.Info; sev <= doctor.Critical; sev++ {
		d.Severities = append(d.Severities, option{Value: sev.String(), Label: sev.String(), Selected: q.Get("minSeverity") == sev.String()})
	}
	d.Security = []option{
		{Value: "true", Label: "Include", Selected: q.Get("security") != "false"},
		{Value: "false", Label: "Hide", Selected: q.Get("security") == "false"},
	}
	ids := FindingIDs(rep.Findings)
	page := idx[min(offset, len(idx)):min(offset+uiPageSize, len(idx))]
	for _, i := range page {
		f := rep.Findings[i]
		d.Rows = append(d.Rows, findingRow{Ref: ids[i], Rule: f.ID, Severity: f.Severity.String(), Resource: resourceName(f.Resource), Message: f.Message})
	}
	if len(page) > 0 {
		d.From, d.To = offset+1, offset+len(page)
	}
	link := func(off int) string {
		v := url.Values{}
		for _, k := range []string{"addon", "minSeverity", "security"} {
			if q.Get(k) != "" {
				v.Set(k, q.Get(k))
			}
		}
		v.Set("offset", strconv.Itoa(off))
		return "/findings?" + v.Encode()
	}
	if offset > 0 {
		d.Prev = link(max(0, offset-uiPageSize))
	}
	if offset+uiPageSize < len(idx) {
		d.Next = link(offset + uiPageSize)
	}
	s.render(w, r, http.StatusOK, "findings", view{Title: "Findings", Platform: rep.Platform, Data: d})
}

type findingPage struct {
	Finding   mcpserver.FindingData
	Items     []mcpserver.Item
	Knowledge *knowledge.Doc
}

func (s *Server) uiFinding(w http.ResponseWriter, r *http.Request) {
	rep, err := s.opts.Backend.Doctor(r.Context(), doctor.Options{Security: true})
	if err != nil {
		s.uiError(w, r, "Finding", err)
		return
	}
	want := r.PathValue("id")
	i := slices.Index(FindingIDs(rep.Findings), want)
	if i < 0 {
		s.uiError(w, r, "Finding", &mcpserver.Error{Code: mcpserver.ENotFound,
			Message: "no finding with this ID in the latest scan", Hint: "resolved findings disappear; go back to the list"})
		return
	}
	f := rep.Findings[i]
	fd, items := split(f, want)
	d := findingPage{Finding: fd, Items: items}
	if doc, ok := s.opts.Knowledge.Rule(f.ID); ok {
		d.Knowledge = &doc
	}
	s.render(w, r, http.StatusOK, "finding", view{Title: f.ID, Platform: rep.Platform, Data: d})
}

type savingsRow struct {
	Ref, Rule, Resource, Savings, Message string
}

type savingsTotal struct {
	Currency, Amount string
}

type savingsNamespace struct {
	Name, Savings string
	N             int
}

type savingsData struct {
	Rows       []savingsRow
	Totals     []savingsTotal
	Namespaces []savingsNamespace
}

// estimate reads KAIO's own "estimated savings" evidence ("12.34 USD/month
// ..."); cluster text is never parsed.
func estimate(f doctor.Finding) (text string, amount float64, currency string) {
	for _, e := range f.Evidence {
		if e.Untrusted || e.Source != "estimated savings" {
			continue
		}
		fields := strings.Fields(e.Text)
		if len(fields) >= 2 {
			if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
				return e.Text, v, strings.TrimSuffix(fields[1], "/month")
			}
		}
		return e.Text, 0, ""
	}
	return "", 0, ""
}

func sums(m map[string]float64) string {
	var parts []string
	for _, c := range slices.Sorted(maps.Keys(m)) {
		parts = append(parts, strconv.FormatFloat(m[c], 'f', 2, 64)+" "+c+"/month")
	}
	return strings.Join(parts, ", ")
}

// uiSavings is spec 230 §4.5's Savings view: the cost.* findings with
// their estimates, summed per currency and per namespace.
func (s *Server) uiSavings(w http.ResponseWriter, r *http.Request) {
	rep, err := s.opts.Backend.Doctor(r.Context(), doctor.Options{Security: true})
	if err != nil {
		s.uiError(w, r, "Savings", err)
		return
	}
	var d savingsData
	total := map[string]float64{}
	perNS := map[string]map[string]float64{}
	count := map[string]int{}
	ids := FindingIDs(rep.Findings)
	for i, f := range rep.Findings {
		if f.Area() != "cost" {
			continue
		}
		text, amount, cur := estimate(f)
		d.Rows = append(d.Rows, savingsRow{Ref: ids[i], Rule: f.ID, Resource: resourceName(f.Resource), Savings: text, Message: f.Message})
		ns := "(cluster-wide)"
		if f.Resource != nil && f.Resource.Namespace != "" {
			ns = f.Resource.Namespace
		}
		count[ns]++
		if cur != "" {
			total[cur] += amount
			if perNS[ns] == nil {
				perNS[ns] = map[string]float64{}
			}
			perNS[ns][cur] += amount
		}
	}
	for _, c := range slices.Sorted(maps.Keys(total)) {
		d.Totals = append(d.Totals, savingsTotal{Currency: c, Amount: strconv.FormatFloat(total[c], 'f', 2, 64)})
	}
	nss := make([]string, 0, len(count))
	for ns := range count {
		nss = append(nss, ns)
	}
	slices.Sort(nss)
	for _, ns := range nss {
		d.Namespaces = append(d.Namespaces, savingsNamespace{Name: ns, N: count[ns], Savings: sums(perNS[ns])})
	}
	s.render(w, r, http.StatusOK, "savings", view{Title: "Savings", Platform: rep.Platform, Data: d})
}

func (s *Server) uiPlan(w http.ResponseWriter, r *http.Request) {
	p, err := s.opts.Backend.Plan(r.Context())
	if err != nil {
		s.uiError(w, r, "Plan preview", err)
		return
	}
	s.render(w, r, http.StatusOK, "plan", view{Title: "Plan preview", Platform: p.Platform, Data: p})
}

type knowledgeData struct {
	Query   string
	Results []knowledge.Result
}

func (s *Server) uiKnowledge(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	d := knowledgeData{Query: q}
	if q != "" {
		d.Results = s.opts.Knowledge.Search(q, knowledge.MaxResults)
	}
	s.render(w, r, http.StatusOK, "knowledge", view{Title: "Knowledge", Data: d})
}

type auditData struct {
	Records []store.AuditEvent
}

func (s *Server) uiAudit(w http.ResponseWriter, r *http.Request) {
	var d auditData
	if s.opts.Ring != nil {
		recs, err := s.opts.Ring.Records(r.Context())
		if err != nil {
			s.uiError(w, r, "Audit log", err)
			return
		}
		slices.Reverse(recs)
		d.Records = recs
	}
	s.render(w, r, http.StatusOK, "audit", view{Title: "Audit log", Data: d})
}
