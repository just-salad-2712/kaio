package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"slices"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/internal/audit"
	"github.com/just-salad-2712/kaio/internal/buildinfo"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/internal/engine"
	"github.com/just-salad-2712/kaio/internal/kube"
	"github.com/just-salad-2712/kaio/internal/mcpserver"
	"github.com/just-salad-2712/kaio/internal/record"
)

// mcpTransport is the stdio transport; tests replace it.
var mcpTransport = func() mcp.Transport { return &mcp.StdioTransport{} }

func newMCPCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Model Context Protocol server for AI assistants (read-only)",
		Args:  usageArgs(cobra.NoArgs),
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newMCPServeCommand())
	return cmd
}

func newMCPServeCommand() *cobra.Command {
	var (
		f        clusterFlags
		dirs     []string
		auditLog string
		at       string
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve KAIO's read-only MCP tools over stdio",
		Long: `Serve runs an MCP server on stdin/stdout (spec 300). Its tools, resources
and prompts only read: diagnostics, status, a client-mode plan, offline
validation and the knowledge pack. There is no write tool, whatever the
identity can do; use the read-only kaio-reader identity.

Every response separates KAIO's data from text copied from the cluster,
which is marked untrusted, and is redacted and size-bounded. Every call is
audit-logged without its arguments: to --audit-log, else to the file of
spec.audit, else to stderr (stdout carries the protocol).

The cluster is contacted on the first call that needs it.`,
		Example: `  kaio mcp serve -f kaio.yaml
  kaio mcp serve -f kaio.yaml --knowledge-dir ./runbooks --audit-log kaio-mcp.audit.jsonl`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			errOut := cmd.ErrOrStderr()
			clock := now
			if at != "" {
				t, err := time.Parse(time.RFC3339, at)
				if err != nil {
					return usageError{err: fmt.Errorf("invalid --assume-time: %w", err)}
				}
				clock = func() time.Time { return t }
			}
			r := config.LoadFile(f.file, config.Options{AllowExternalPaths: f.allowExternal})
			if !r.OK() {
				return reportInvalid(errOut, r, f.file)
			}
			k := knowledgeFlags{dirs: dirs, file: f.file, allowExternal: f.allowExternal}
			kb, err := k.load(errOut)
			if err != nil {
				return err
			}
			sink, closeSink, err := mcpAuditSink(auditLog, r.Platform, errOut)
			if err != nil {
				return err
			}
			defer func() { _ = closeSink() }()
			b := &mcpBackend{flags: &f, cfg: r, warn: errOut, now: clock}
			srv, err := mcpserver.New(mcpserver.Options{
				Backend: b, Knowledge: kb, Audit: sink, Actor: osUser(), Transport: "stdio",
				Version: buildinfo.Get().Version, Warn: errOut,
			})
			if err != nil {
				return fmt.Errorf("mcp: %w", err)
			}
			if err := srv.Run(cmd.Context(), mcpTransport()); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
				return fmt.Errorf("mcp: %w", err)
			}
			return nil
		},
	}
	f.add(cmd, false)
	cmd.Flags().StringArrayVar(&dirs, "knowledge-dir", nil, "directory of local Markdown runbooks to index (repeatable; never uploaded, never written)")
	cmd.Flags().StringVar(&auditLog, "audit-log", "", "append audit records to this file (default: spec.audit file, else stderr)")
	// Like doctor's: e2e scenarios judge time-based rules without waiting.
	cmd.Flags().StringVar(&at, "assume-time", "", "evaluate time-based doctor rules as of this RFC 3339 time (testing)")
	_ = cmd.Flags().MarkHidden("assume-time")
	return cmd
}

// mcpAuditSink picks the audit destination; never stdout, which carries
// the protocol.
func mcpAuditSink(path string, p *v1alpha1.Platform, stderr io.Writer) (*audit.Writer, func() error, error) {
	if path == "" && p.Spec.Audit != nil && p.Spec.Audit.Sink == v1alpha1.AuditFile {
		path = p.Spec.Audit.Path
	}
	if path == "" {
		return audit.NewWriter(stderr), func() error { return nil }, nil
	}
	f, err := audit.OpenFile(path)
	if err != nil {
		return nil, nil, err
	}
	return audit.NewWriter(f), f.Close, nil
}

func osUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	if n := os.Getenv("USER"); n != "" {
		return n
	}
	return "unknown"
}

// mcpBackend serves the tools from the config and, once a tool needs it,
// a read-only cluster session.
type mcpBackend struct {
	flags *clusterFlags
	cfg   *config.Result
	warn  io.Writer
	now   func() time.Time

	mu   sync.Mutex
	sess *session
}

var _ mcpserver.Backend = (*mcpBackend)(nil)

// session connects on first use; a failed attempt is retried on the next call.
func (b *mcpBackend) session(ctx context.Context) (*session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sess != nil {
		return b.sess, nil
	}
	s, err := open(ctx, b.flags, io.Discard)
	if errors.Is(err, errInvalid) {
		return nil, &mcpserver.Error{Code: mcpserver.EConfig, Message: "kaio.yaml is invalid for the live cluster", Hint: "run kaio validate and kaio plan"}
	}
	if err != nil {
		return nil, err
	}
	if s.conn.CanApply {
		// Spec 300 §4.6: only read-only tools exist, whatever the identity.
		fmt.Fprintf(b.warn, "Warning: kaio mcp serve runs as %s, which can apply; the server stays read-only, but bind kaio-reader instead\n", s.conn.Actor)
	}
	b.sess = s
	return s, nil
}

func (b *mcpBackend) Catalog(context.Context) (*mcpserver.Catalog, error) {
	reg, err := registry.Builtin()
	if err != nil {
		return nil, fmt.Errorf("built-in addon registry: %w", err)
	}
	c := &mcpserver.Catalog{Platform: b.cfg.Platform.Metadata.Name, Addons: []mcpserver.Addon{}}
	names := reg.Names()
	slices.Sort(names)
	for _, n := range names {
		a := mcpserver.Addon{Name: n, Dependencies: []mcpserver.Dependency{}}
		if e, ok := b.cfg.Effective.Spec.Addons[n]; ok {
			a.Enabled, a.Version, a.Namespace = e.Enabled, e.Version, e.Namespace
		}
		ad, _ := reg.Get(n)
		for _, d := range ad.Dependencies(b.cfg.Platform) {
			a.Dependencies = append(a.Dependencies, mcpserver.Dependency{Name: d.Name, Kind: string(d.Kind)})
		}
		c.Addons = append(c.Addons, a)
	}
	return c, nil
}

func (b *mcpBackend) Config(context.Context) ([]byte, error) {
	out, err := b.cfg.Effective.MarshalJSONIndent()
	if err != nil {
		return nil, fmt.Errorf("render effective config: %w", err)
	}
	return out, nil
}

func (b *mcpBackend) Status(ctx context.Context) (*mcpserver.Status, error) {
	s, err := b.session(ctx)
	if err != nil {
		return nil, err
	}
	rec, err := record.Load(ctx, s.readStore(), s.platform)
	if errors.Is(err, record.ErrNoRecord) {
		return nil, fmt.Errorf("%w: %s has no installation record", mcpserver.ErrNotInstalled, s.platform)
	}
	if err != nil {
		return nil, err
	}
	rep, err := buildStatus(ctx, kube.NewReadClient(s.conn.Client), rec)
	if err != nil {
		return nil, err
	}
	st := &mcpserver.Status{Platform: rep.Platform, KAIOVersion: rep.KAIOVersion, AppliedAt: rep.AppliedAt.UTC().Format("2006-01-02T15:04:05Z"), PlanHash: rep.PlanHash, Addons: []mcpserver.AddonStatus{}}
	for _, a := range rep.Addons {
		st.Addons = append(st.Addons, mcpserver.AddonStatus(a))
	}
	return st, nil
}

func (b *mcpBackend) Doctor(ctx context.Context, opts doctor.Options) (*doctor.Report, error) {
	s, err := b.session(ctx)
	if err != nil {
		return nil, err
	}
	return runDoctor(ctx, s, b.now(), doctor.Select(doctor.Builtin(), opts))
}

func (b *mcpBackend) Plan(ctx context.Context) (*mcpserver.PlanSummary, error) {
	s, err := b.session(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.runner(false, nil).Plan(ctx, s.desired, engine.DiffClient)
	if err != nil {
		return nil, err
	}
	return planSummary(p), nil
}

func planSummary(p *engine.Plan) *mcpserver.PlanSummary {
	sum := &mcpserver.PlanSummary{
		Platform: p.Platform, DiffMode: string(p.DiffMode), BaseRecord: p.BaseRecord, Hash: p.Hash,
		Releases: []mcpserver.PlannedRelease{}, Notes: append([]string{}, p.Notes...),
		Wiring: mcpserver.PlannedWiring{Action: string(p.Wiring.Action), Objects: len(p.Wiring.Objects), Prune: len(p.Wiring.Prune)},
	}
	for _, r := range p.Releases {
		sum.Releases = append(sum.Releases, mcpserver.PlannedRelease{
			Addon: r.Addon, Release: r.Release, Namespace: r.Namespace, Action: string(r.Action),
			Chart: r.Chart.Name, ChartVersion: r.Chart.Version, FromVersion: r.FromVersion,
		})
		if r.Action != engine.Unchanged {
			sum.Changes++
		}
	}
	if p.Wiring.Action != engine.Unchanged && p.Wiring.Action != "" {
		sum.Changes++
	}
	return sum
}
