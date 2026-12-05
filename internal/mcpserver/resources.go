package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/internal/redact"
)

// Resource URIs (spec 300 §4.1).
const (
	ResourceConfig    = "kaio://config"
	ResourceCatalog   = "kaio://catalog"
	ResourceFindings  = "kaio://findings/{id}"
	ResourceKnowledge = "kaio://knowledge/{+path}"
)

func (s *server) addResources(srv *mcp.Server) {
	srv.AddResource(&mcp.Resource{URI: ResourceConfig, Name: "config", MIMEType: "application/json",
		Description: "The effective kaio.yaml: every default applied, secrets redacted."},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			b, err := s.opts.Backend.Config(ctx)
			if err != nil {
				return nil, s.resourceError(ctx, err)
			}
			return textResource(req.Params.URI, "application/json", string(b)), nil
		})
	srv.AddResource(&mcp.Resource{URI: ResourceCatalog, Name: "catalog", MIMEType: "application/json",
		Description: "The built-in addons and how kaio.yaml configures them."},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			c, err := s.opts.Backend.Catalog(ctx)
			if err != nil {
				return nil, s.resourceError(ctx, err)
			}
			return textResource(req.Params.URI, "application/json", mustJSON(c)), nil
		})
	srv.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: ResourceFindings, Name: "findings", MIMEType: "application/json",
		Description: "The current findings of one doctor rule, in the kaio_doctor envelope."},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			id := strings.TrimPrefix(req.Params.URI, "kaio://findings/")
			if !knownRule(id) {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			rep, err := s.opts.Backend.Doctor(ctx, doctor.Options{Rule: id})
			if err != nil {
				return nil, s.resourceError(ctx, err)
			}
			data := DoctorData{Platform: rep.Platform, RulesRun: len(rep.Rules), TotalFindings: len(rep.Findings), Findings: []FindingData{}, RuleErrors: []RuleError{}}
			for _, e := range rep.Errors {
				data.RuleErrors = append(data.RuleErrors, RuleError{Rule: e.Rule, Error: Untrusted(e.Error)})
			}
			var items []Item
			used := jsonSize(NewEnvelope(data, nil))
			truncated := false
			for i, f := range rep.Findings {
				fd, its := SplitFinding(i+1, f)
				n := jsonSize(fd) + jsonSize(its)
				if i > 0 && used+n > pageBudget {
					truncated = true
					break
				}
				used += n
				data.Findings = append(data.Findings, fd)
				items = append(items, its...)
			}
			env := NewEnvelope(data, items)
			env.Truncated = truncated
			env, err = redactValue(env)
			if err != nil {
				return nil, s.resourceError(ctx, err)
			}
			return textResource(req.Params.URI, "application/json", mustJSON(env)), nil
		})
	srv.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: ResourceKnowledge, Name: "knowledge", MIMEType: "text/markdown",
		Description: "A document of KAIO's knowledge pack (rules/<rule-id>, runbooks/<addon>) or a local runbook (local/...)."},
		func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			d, ok := s.opts.Knowledge.Get(req.Params.URI)
			if !ok {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			return textResource(req.Params.URI, "text/markdown", d.Markdown()), nil
		})
}

func knownRule(id string) bool {
	for _, r := range doctor.AllRules() {
		if r.ID == id {
			return true
		}
	}
	return false
}

// textResource redacts and bounds a resource's text.
func textResource(uri, mime, text string) *mcp.ReadResourceResult {
	text, _ = redact.String(text)
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: mime, Text: truncate(text, MaxResponseBytes-1024)}}}
}

// resourceError reports a failed read as a JSON-RPC error carrying the
// tool error's code and message.
func (s *server) resourceError(ctx context.Context, err error) error {
	e := ToError(ctx, err)
	setCode(ctx, e.Code)
	return fmt.Errorf("%s: %s", e.Code, e.Message)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"code":"E_INTERNAL","message":"encode response"}`
	}
	return string(b)
}
