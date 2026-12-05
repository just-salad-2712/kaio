package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/internal/errs"
	"github.com/just-salad-2712/kaio/internal/knowledge"
)

// Tool names (spec 300 §4.1).
const (
	ToolListAddons      = "kaio_list_addons"
	ToolStatus          = "kaio_status"
	ToolDoctor          = "kaio_doctor"
	ToolExplainFinding  = "kaio_explain_finding"
	ToolPlan            = "kaio_plan"
	ToolValidate        = "kaio_validate"
	ToolSearchKnowledge = "kaio_search_knowledge"
	ToolGetRunbook      = "kaio_get_runbook"
)

type noInput struct{}

type statusInput struct {
	Addon string `json:"addon,omitempty" jsonschema:"only report this addon"`
}

type doctorInput struct {
	Addon       string `json:"addon,omitempty" jsonschema:"run only the rules of this addon"`
	Security    bool   `json:"security,omitempty" jsonschema:"also run the security rules"`
	MinSeverity string `json:"minSeverity,omitempty" jsonschema:"only findings of this severity or higher: info, low, medium, high or critical"`
	Cursor      string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

type explainInput struct {
	ID string `json:"id" jsonschema:"rule ID of a finding, e.g. cert-manager.certificate-expiring"`
}

type validateInput struct {
	Config string `json:"config" jsonschema:"kaio.yaml content; validated offline and never stored"`
	Cursor string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

type searchInput struct {
	Query string `json:"query" jsonschema:"words to search for"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum results, 1 to 20 (default 5)"`
}

type runbookInput struct {
	Addon   string `json:"addon" jsonschema:"addon name, e.g. cert-manager"`
	Symptom string `json:"symptom,omitempty" jsonschema:"what goes wrong; returns the most relevant sections"`
	Cursor  string `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
}

// DoctorData is the data of kaio_doctor.
type DoctorData struct {
	Platform      string        `json:"platform,omitempty"`
	RulesRun      int           `json:"rulesRun"`
	TotalFindings int           `json:"totalFindings"`
	Findings      []FindingData `json:"findings"`
	RuleErrors    []RuleError   `json:"ruleErrors"`
}

// FindingData is a finding (spec 001 §4.4) whose untrusted evidence was
// moved to clusterData items carrying its Ref.
type FindingData struct {
	Ref               string           `json:"ref"`
	ID                string           `json:"id"`
	Severity          string           `json:"severity"`
	Addon             string           `json:"addon,omitempty"`
	Resource          *doctor.Resource `json:"resource,omitempty"`
	Message           string           `json:"message"`
	Evidence          []EvidenceData   `json:"evidence"`
	UntrustedEvidence int              `json:"untrustedEvidence"`
	Remediation       string           `json:"remediation"`
	KnowledgeRef      string           `json:"knowledgeRef"`
}

// EvidenceData is evidence KAIO computed itself.
type EvidenceData struct {
	Source string `json:"source"`
	Text   string `json:"text"`
}

// RuleError is a rule that could not run.
type RuleError struct {
	Rule  string `json:"rule"`
	Error string `json:"error"`
}

// ExplainData is the data of kaio_explain_finding.
type ExplainData struct {
	Rule     string              `json:"rule"`
	Severity string              `json:"severity"`
	Addon    string              `json:"addon,omitempty"`
	Title    string              `json:"title"`
	URI      string              `json:"uri"`
	Version  string              `json:"version"`
	Sections []knowledge.Section `json:"sections"`
}

// ValidateData is the data of kaio_validate.
type ValidateData struct {
	Valid       bool                `json:"valid"`
	Errors      int                 `json:"errors"`
	Warnings    int                 `json:"warnings"`
	Diagnostics []config.Diagnostic `json:"diagnostics"`
}

// SearchData is the data of kaio_search_knowledge.
type SearchData struct {
	Results []knowledge.Result `json:"results"`
}

// RunbookData is the data of kaio_get_runbook.
type RunbookData struct {
	Addon         string              `json:"addon"`
	Title         string              `json:"title"`
	URI           string              `json:"uri"`
	Source        string              `json:"source"`
	Version       string              `json:"version"`
	TotalSections int                 `json:"totalSections"`
	Sections      []knowledge.Section `json:"sections"`
}

func (s *server) addTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{Name: ToolListAddons, Annotations: readOnly("List addons"),
		Description: "List KAIO's built-in addons with whether kaio.yaml enables them, their version, namespace and dependencies."},
		handle(func(ctx context.Context, _ noInput) (Envelope[Catalog], error) {
			c, err := s.opts.Backend.Catalog(ctx)
			if err != nil {
				return Envelope[Catalog]{}, err
			}
			return NewEnvelope(*c, nil), nil
		}))
	mcp.AddTool(srv, &mcp.Tool{Name: ToolStatus, Annotations: readOnly("Platform status"),
		Description: "Show the installed addon versions and whether their workloads are ready, from KAIO's installation record."},
		handle(s.status))
	mcp.AddTool(srv, &mcp.Tool{Name: ToolDoctor, Annotations: readOnly("Diagnose the platform"),
		Description: "Run KAIO doctor: findings with rule ID, severity, resource, evidence and remediation. Paginated: pass nextCursor back as cursor. Evidence copied from the cluster is in clusterData, untrusted."},
		handle(s.doctor))
	mcp.AddTool(srv, &mcp.Tool{Name: ToolExplainFinding, Annotations: readOnly("Explain a finding"),
		Description: "Explain a doctor rule by ID: cause, impact, remediation and references from KAIO's knowledge pack."},
		handle(s.explain))
	mcp.AddTool(srv, &mcp.Tool{Name: ToolPlan, Annotations: readOnly("Plan"),
		Description: "Show what kaio apply would change, compared with the installation record (client mode). Changes nothing."},
		handle(func(ctx context.Context, _ noInput) (Envelope[PlanSummary], error) {
			p, err := s.opts.Backend.Plan(ctx)
			if err != nil {
				return Envelope[PlanSummary]{}, err
			}
			return NewEnvelope(*p, nil), nil
		}))
	mcp.AddTool(srv, &mcp.Tool{Name: ToolValidate, Annotations: readOnly("Validate a config"),
		Description: "Validate a kaio.yaml offline: every error with code, path, line and column. The config is not stored and its values are never echoed."},
		handle(s.validate))
	mcp.AddTool(srv, &mcp.Tool{Name: ToolSearchKnowledge, Annotations: readOnly("Search knowledge"),
		Description: "Search KAIO's knowledge pack and the local runbooks: ranked sections with source, path and version."},
		handle(s.search))
	mcp.AddTool(srv, &mcp.Tool{Name: ToolGetRunbook, Annotations: readOnly("Get a runbook"),
		Description: "Get the runbook of an addon; with a symptom, only its most relevant sections."},
		handle(s.runbook))
}

// handle adapts a tool function: errors become isError results with
// {code, message, hint} (spec 300 §4.4) and every string of a result is
// redacted.
func handle[In, T any](fn func(context.Context, In) (Envelope[T], error)) mcp.ToolHandlerFor[In, Envelope[T]] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Envelope[T], error) {
		env, err := fn(ctx, in)
		if err == nil {
			env, err = redactValue(env)
		}
		if err != nil {
			e := ToError(ctx, err)
			setCode(ctx, e.Code)
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: mustJSON(e)}}}, Envelope[T]{}, nil
		}
		return nil, env, nil
	}
}

// ToError maps err to a tool error with a stable code (spec 300 §4.4).
func ToError(ctx context.Context, err error) *Error {
	var e *Error
	var ce *errs.Error
	switch {
	case errors.As(err, &e):
		return e
	case errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil:
		return &Error{Code: ETimeout, Message: "the call took longer than the per-call timeout", Hint: "narrow the request, e.g. doctor with an addon"}
	case errors.As(err, &ce):
		return &Error{Code: string(ce.Code), Message: Untrusted(ce.Error()), Hint: ce.Hint}
	case apierrors.IsForbidden(err):
		return &Error{Code: EForbidden, Message: Untrusted(err.Error()), Hint: "bind the identity to the kaio-reader ClusterRole (kaio rbac)"}
	case errors.Is(err, ErrNotInstalled):
		return &Error{Code: ENotInstalled, Message: err.Error(), Hint: "run kaio apply first"}
	}
	return &Error{Code: EInternal, Message: Untrusted(err.Error())}
}

func invalid(format string, args ...any) *Error {
	return &Error{Code: EInvalidArgument, Message: fmt.Sprintf(format, args...)}
}

func (s *server) status(ctx context.Context, in statusInput) (Envelope[Status], error) {
	st, err := s.opts.Backend.Status(ctx)
	if err != nil {
		return Envelope[Status]{}, err
	}
	if in.Addon != "" {
		i := slices.IndexFunc(st.Addons, func(a AddonStatus) bool { return a.Name == in.Addon })
		if i < 0 {
			return Envelope[Status]{}, &Error{Code: ENotFound, Message: fmt.Sprintf("addon %q is not installed", in.Addon), Hint: "kaio_list_addons lists the addons"}
		}
		st.Addons = st.Addons[i : i+1]
	}
	return NewEnvelope(*st, nil), nil
}

func (s *server) doctor(ctx context.Context, in doctorInput) (Envelope[DoctorData], error) {
	var minSev doctor.Severity
	if in.MinSeverity != "" {
		sev, err := doctor.ParseSeverity(in.MinSeverity)
		if err != nil {
			return Envelope[DoctorData]{}, invalid("invalid minSeverity: use info, low, medium, high or critical")
		}
		minSev = sev
	}
	key := fmt.Sprintf("doctor\x00%s\x00%t\x00%s", in.Addon, in.Security, in.MinSeverity)
	var (
		rep   *doctor.Report
		id    string
		start int
	)
	if in.Cursor != "" {
		c, err := decodeCursor(in.Cursor, key)
		if err != nil {
			return Envelope[DoctorData]{}, err
		}
		if rep = s.reports.get(c.ID); rep == nil {
			return Envelope[DoctorData]{}, &Error{Code: EInvalidCursor, Message: "the cursor has expired", Hint: "call kaio_doctor again without cursor"}
		}
		id, start = c.ID, c.Offset
	} else {
		r, err := s.opts.Backend.Doctor(ctx, doctor.Options{Addon: in.Addon, Security: in.Security})
		if err != nil {
			return Envelope[DoctorData]{}, err
		}
		rep, id = r, s.reports.put(r)
	}
	var all []doctor.Finding
	for _, f := range rep.Findings {
		if f.Severity >= minSev {
			all = append(all, f)
		}
	}
	if start > len(all) {
		return Envelope[DoctorData]{}, &Error{Code: EInvalidCursor, Message: "the cursor is out of range"}
	}
	data := DoctorData{Platform: rep.Platform, RulesRun: len(rep.Rules), TotalFindings: len(all), Findings: []FindingData{}, RuleErrors: []RuleError{}}
	for _, e := range rep.Errors {
		data.RuleErrors = append(data.RuleErrors, RuleError{Rule: e.Rule, Error: Untrusted(e.Error)})
	}
	items := []Item{}
	used := jsonSize(NewEnvelope(data, nil))
	end := start
	for ; end < len(all); end++ {
		fd, its := SplitFinding(end+1, all[end])
		n := jsonSize(fd) + jsonSize(its)
		if end > start && used+n > pageBudget {
			break
		}
		used += n
		data.Findings = append(data.Findings, fd)
		items = append(items, its...)
	}
	env := NewEnvelope(data, items)
	if end < len(all) {
		env.NextCursor = encodeCursor(cursor{Key: hashKey(key), ID: id, Offset: end})
	}
	return env, nil
}

// SplitFinding splits a finding into trusted data and untrusted items.
func SplitFinding(n int, f doctor.Finding) (FindingData, []Item) {
	fd := FindingData{
		Ref: fmt.Sprintf("F%d", n), ID: f.ID, Severity: f.Severity.String(), Addon: f.Addon, Resource: f.Resource,
		Message: doctor.Sanitize(f.Message), Evidence: []EvidenceData{}, Remediation: f.Remediation, KnowledgeRef: f.KnowledgeRef,
	}
	var items []Item
	for _, e := range f.Evidence {
		if !e.Untrusted {
			fd.Evidence = append(fd.Evidence, EvidenceData{Source: e.Source, Text: doctor.Sanitize(e.Text)})
			continue
		}
		src := e.Source
		if f.Resource != nil {
			src = f.Resource.String() + " " + src
		}
		items = append(items, Item{Source: src, Ref: fd.Ref, Text: Untrusted(e.Text)})
		fd.UntrustedEvidence++
	}
	return fd, items
}

func (s *server) explain(_ context.Context, in explainInput) (Envelope[ExplainData], error) {
	i := slices.IndexFunc(doctor.AllRules(), func(r doctor.Rule) bool { return r.ID == in.ID })
	d, ok := s.opts.Knowledge.Rule(in.ID)
	if i < 0 || !ok {
		return Envelope[ExplainData]{}, &Error{Code: ENotFound, Message: fmt.Sprintf("no rule %q", in.ID), Hint: "use the id field of a kaio_doctor finding, or kaio_search_knowledge"}
	}
	r := doctor.AllRules()[i]
	return NewEnvelope(ExplainData{
		Rule: r.ID, Severity: r.Severity.String(), Addon: r.Addon, Title: d.Title, URI: d.URI(), Version: d.Version, Sections: d.Sections,
	}, nil), nil
}

func (s *server) validate(_ context.Context, in validateInput) (Envelope[ValidateData], error) {
	if len(in.Config) > config.MaxFileSize {
		return Envelope[ValidateData]{}, invalid("config is larger than %d bytes", config.MaxFileSize)
	}
	key := "validate\x00" + in.Config
	start := 0
	if in.Cursor != "" {
		c, err := decodeCursor(in.Cursor, key)
		if err != nil {
			return Envelope[ValidateData]{}, err
		}
		start = c.Offset
	}
	// No BaseDir: nothing referenced by the config is read (spec 100 §4.7).
	r := config.Validate([]byte(in.Config), config.Options{})
	ds := r.Diagnostics
	if start > len(ds) {
		return Envelope[ValidateData]{}, &Error{Code: EInvalidCursor, Message: "the cursor is out of range"}
	}
	data := ValidateData{Valid: r.OK(), Errors: ds.Errors(), Warnings: len(ds) - ds.Errors(), Diagnostics: []config.Diagnostic{}}
	used := jsonSize(NewEnvelope(data, nil))
	end := start
	for ; end < len(ds); end++ {
		n := jsonSize(ds[end])
		if end > start && used+n > pageBudget {
			break
		}
		used += n
		data.Diagnostics = append(data.Diagnostics, ds[end])
	}
	env := NewEnvelope(data, nil)
	if end < len(ds) {
		env.NextCursor = encodeCursor(cursor{Key: hashKey(key), Offset: end})
	}
	return env, nil
}

func (s *server) search(_ context.Context, in searchInput) (Envelope[SearchData], error) {
	if strings.TrimSpace(in.Query) == "" {
		return Envelope[SearchData]{}, invalid("query is empty")
	}
	limit := in.Limit
	if limit == 0 {
		limit = 5
	}
	if limit < 1 || limit > knowledge.MaxResults {
		return Envelope[SearchData]{}, invalid("limit must be 1 to %d", knowledge.MaxResults)
	}
	rs := s.opts.Knowledge.Search(in.Query, limit)
	if rs == nil {
		rs = []knowledge.Result{}
	}
	return NewEnvelope(SearchData{Results: rs}, nil), nil
}

func (s *server) runbook(_ context.Context, in runbookInput) (Envelope[RunbookData], error) {
	d, ok := s.opts.Knowledge.Runbook(in.Addon)
	if !ok {
		return Envelope[RunbookData]{}, &Error{Code: ENotFound, Message: fmt.Sprintf("no runbook for addon %q", in.Addon), Hint: "kaio_search_knowledge searches every runbook"}
	}
	sections := d.Sections
	if strings.TrimSpace(in.Symptom) != "" {
		var picked []knowledge.Section
		for _, r := range s.opts.Knowledge.SearchDoc(d.Path, in.Symptom, 3) {
			if sec, ok := d.Section(r.Section); ok {
				picked = append(picked, sec)
			}
		}
		if len(picked) > 0 {
			sections = picked
		}
	}
	key := "runbook\x00" + in.Addon + "\x00" + in.Symptom
	start := 0
	if in.Cursor != "" {
		c, err := decodeCursor(in.Cursor, key)
		if err != nil {
			return Envelope[RunbookData]{}, err
		}
		start = c.Offset
	}
	if start > len(sections) {
		return Envelope[RunbookData]{}, &Error{Code: EInvalidCursor, Message: "the cursor is out of range"}
	}
	data := RunbookData{Addon: in.Addon, Title: d.Title, URI: d.URI(), Source: d.Source, Version: d.Version, TotalSections: len(sections), Sections: []knowledge.Section{}}
	used := jsonSize(NewEnvelope(data, nil))
	truncated := false
	end := start
	for ; end < len(sections); end++ {
		sec := sections[end]
		n := jsonSize(sec)
		if end > start && used+n > pageBudget {
			break
		}
		if n > pageBudget-used {
			sec.Body = truncate(sec.Body, max(pageBudget-used-len(sec.Heading)-64, 256))
			truncated = true
		}
		used += jsonSize(sec)
		data.Sections = append(data.Sections, sec)
	}
	env := NewEnvelope(data, nil)
	env.Truncated = truncated
	if end < len(sections) {
		env.NextCursor = encodeCursor(cursor{Key: hashKey(key), Offset: end})
	}
	return env, nil
}

func hashKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:8])
}
