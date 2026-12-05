package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/mcpserver"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// Not parallel: it replaces the package-level connect and mcpTransport.
// Spec 001 AC14: an MCP client over stdio lists and calls every tool, and
// no tool writes to the cluster.
func TestMCPServe(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "kaio.yaml")
	if err := os.WriteFile(cfg, []byte(lifecycleConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	auditLog := filepath.Join(dir, "mcp.audit.jsonl")
	s, err := scheme()
	if err != nil {
		t.Fatal(err)
	}
	var writes, connects atomic.Int32
	count := func() { writes.Add(1) }
	c := fake.NewClientBuilder().WithScheme(s).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			count()
			return nil
		},
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
			count()
			return nil
		},
		Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
			count()
			return nil
		},
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
			count()
			return nil
		},
		DeleteAllOf: func(context.Context, client.WithWatch, client.Object, ...client.DeleteAllOfOption) error {
			count()
			return nil
		},
	}).Build()
	fc := &fakeCluster{releases: map[string]bool{}}
	prevConnect, prevTransport := connect, mcpTransport
	connect = func(context.Context, *clusterFlags, *v1alpha1.Platform) (*clusterConn, error) {
		connects.Add(1)
		return &clusterConn{Client: c, Cluster: fc, Version: "1.36", Actor: "kaio-reader",
			Fetch: func(context.Context, addon.ChartRef) ([]byte, error) { return []byte("chart"), nil }}, nil
	}
	serverT, clientT := mcp.NewInMemoryTransports()
	mcpTransport = func() mcp.Transport { return serverT }
	t.Cleanup(func() { connect, mcpTransport = prevConnect, prevTransport })

	done := make(chan struct{})
	var code int
	var stdout, stderr string
	go func() {
		defer close(done)
		code, stdout, stderr = run("mcp", "serve", "-f", cfg, "--audit-log", auditLog)
	}()
	ctx := context.Background()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "cli-test", Version: "1"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 8 {
		t.Fatalf("tools: %v %d", err, len(tools.Tools))
	}
	if connects.Load() != 0 {
		t.Error("connected before a tool needed the cluster")
	}
	args := map[string]map[string]any{
		mcpserver.ToolExplainFinding:  {"id": "platform.image-not-pinned"},
		mcpserver.ToolValidate:        {"config": lifecycleConfig},
		mcpserver.ToolSearchKnowledge: {"query": "certificate"},
		mcpserver.ToolGetRunbook:      {"addon": "cert-manager"},
	}
	results := map[string]*mcp.CallToolResult{}
	for _, tl := range tools.Tools {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tl.Name, Arguments: args[tl.Name]})
		if err != nil {
			t.Fatalf("%s: %v", tl.Name, err)
		}
		results[tl.Name] = res
	}
	for name, res := range results {
		// kaio_status fails: nothing is installed on the fake cluster.
		if res.IsError != (name == mcpserver.ToolStatus) {
			t.Errorf("%s: isError=%v %+v", name, res.IsError, res.Content)
		}
	}
	if e := results[mcpserver.ToolStatus].Content[0].(*mcp.TextContent).Text; !strings.Contains(e, mcpserver.ENotInstalled) {
		t.Errorf("status: %s", e)
	}
	plan, _ := json.Marshal(results[mcpserver.ToolPlan].StructuredContent)
	if !strings.Contains(string(plan), `"action":"install"`) || !strings.Contains(string(plan), `"diffMode":"client"`) {
		t.Errorf("plan: %s", plan)
	}
	cat, _ := json.Marshal(results[mcpserver.ToolListAddons].StructuredContent)
	if !strings.Contains(string(cat), `"enabled":true,"name":"cert-manager"`) {
		t.Errorf("catalog: %s", cat)
	}
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: mcpserver.ResourceConfig}); err != nil {
		t.Error(err)
	}
	_ = cs.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop when the client closed")
	}
	if code != ExitOK || stdout != "" {
		t.Errorf("exit %d, stdout %q, stderr %s", code, stdout, stderr)
	}
	if n := writes.Load(); n != 0 || len(fc.releases) != 0 {
		t.Errorf("%d writes, releases %v", n, fc.releases)
	}
	if connects.Load() != 1 {
		t.Errorf("connected %d times", connects.Load())
	}
	f, err := os.Open(auditLog)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := 0
	for sc := bufio.NewScanner(f); sc.Scan(); n++ {
		if strings.Contains(sc.Text(), "kaio.io/v1alpha1") {
			t.Error("config in audit record")
		}
	}
	if n != len(tools.Tools)+1 {
		t.Errorf("%d audit records, want %d", n, len(tools.Tools)+1)
	}
}

func TestMCPServeInvalidConfig(t *testing.T) {
	t.Parallel()
	if code, _, errOut := run("mcp", "serve", "-f", filepath.Join(t.TempDir(), "missing.yaml")); code != ExitError || !strings.Contains(errOut, "E_FILE_NOT_FOUND") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}
