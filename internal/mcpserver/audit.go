package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/just-salad-2712/kaio/internal/audit"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// audited are the methods that do work for a client; list and lifecycle
// methods are not audited.
var audited = map[string]bool{"tools/call": true, "resources/read": true, "prompts/get": true}

// audit is a receiving middleware: it bounds each call with the timeout
// and writes one audit record per call (spec 300 §4.5) with the hash of
// the canonical arguments, never the arguments.
func (s *server) audit(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if !audited[method] {
			return next(ctx, method, req)
		}
		ci := &callInfo{}
		ctx = context.WithValue(ctx, callInfoKey{}, ci)
		ctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
		defer cancel()
		start := s.opts.Now()
		res, err := next(ctx, method, req)
		ev := store.AuditEvent{
			Actor: s.opts.Actor, Command: "mcp " + method, Transport: s.opts.Transport, Result: store.AuditSuccess,
			DurationMs: s.opts.Now().Sub(start).Milliseconds(), KAIOVersion: s.opts.Version,
		}
		// Over HTTP the authenticated identity is the actor (kaio server
		// sets it as the token's user ID); over stdio, the OS user.
		if ex := req.GetExtra(); ex != nil && ex.TokenInfo != nil && ex.TokenInfo.UserID != "" {
			ev.Actor = ex.TokenInfo.UserID
		}
		ev.Tool, ev.ArgsHash = callTarget(req)
		if ss, ok := req.GetSession().(*mcp.ServerSession); ok && ss.InitializeParams() != nil && ss.InitializeParams().ClientInfo != nil {
			ci := ss.InitializeParams().ClientInfo
			ev.Client = Untrusted(ci.Name + "/" + ci.Version)
		}
		if res != nil {
			if b, mErr := json.Marshal(res); mErr == nil {
				ev.Bytes = len(b)
			}
		}
		if tr, ok := res.(*mcp.CallToolResult); ok && tr.IsError {
			ev.Result = store.AuditFailure
		}
		if err != nil {
			ev.Result = store.AuditFailure
			if ci.code == "" {
				ci.code = EInternal
			}
		}
		ev.Code = ci.code
		if wErr := s.opts.Audit.Write(context.WithoutCancel(ctx), ev); wErr != nil {
			fmt.Fprintf(s.opts.Warn, "kaio mcp: audit: %v\n", wErr)
		}
		return res, err
	}
}

// callTarget returns what was called (tool, resource URI or prompt name)
// and the hash of the canonical arguments.
func callTarget(req mcp.Request) (string, string) {
	switch p := req.GetParams().(type) {
	case *mcp.CallToolParamsRaw:
		return p.Name, hashJSON(p.Arguments)
	case *mcp.ReadResourceParams:
		return resourceName(p.URI), audit.HashArgs([]string{p.URI})
	case *mcp.GetPromptParams:
		b, _ := json.Marshal(p.Arguments)
		return p.Name, hashJSON(b)
	}
	return "", ""
}

// hashJSON hashes the canonical form of a JSON value: decoded and
// re-encoded, which sorts object keys.
func hashJSON(raw json.RawMessage) string {
	var v any
	if len(raw) > 0 && json.Unmarshal(raw, &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			raw = b
		}
	}
	return audit.HashArgs([]string{string(raw)})
}

// resourceName is the resource or template a URI reads, so that a record
// never carries a client-chosen path.
func resourceName(uri string) string {
	for _, prefix := range []string{"kaio://findings/", "kaio://knowledge/"} {
		if len(uri) > len(prefix) && uri[:len(prefix)] == prefix {
			return map[string]string{"kaio://findings/": ResourceFindings, "kaio://knowledge/": ResourceKnowledge}[prefix]
		}
	}
	if uri == ResourceConfig || uri == ResourceCatalog {
		return uri
	}
	return "unknown"
}
