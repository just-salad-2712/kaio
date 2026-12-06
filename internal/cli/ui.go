package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/internal/buildinfo"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/server"
)

type uiFlags struct {
	cluster  clusterFlags
	port     int
	dirs     []string
	auditLog string
}

func newUICommand() *cobra.Command {
	var f uiFlags
	cmd := &cobra.Command{
		Use:   "ui",
		Short: "Open the read-only Web UI on this machine (127.0.0.1 only)",
		Long: `UI serves KAIO's read-only Web UI (spec 500) from this machine, with
your kubeconfig, on 127.0.0.1 only: no other host can connect.

It prints a sign-in URL with a one-time token. The token works once and
expires after 5 minutes; opening it sets a session cookie for this
browser. Every page reads live: the doctor runs when a page needs it.
Every request is audit-logged: to --audit-log, else to the file of
spec.audit, else to stderr.

Stop it with Ctrl-C.`,
		Example: `  kaio ui -f kaio.yaml
  kaio ui -f kaio.yaml --port 8765 --knowledge-dir ./runbooks`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if f.port < 0 || f.port > 65535 {
				return usageError{err: fmt.Errorf("invalid --port %d", f.port)}
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runUI(ctx, &f, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f.cluster.add(cmd, false)
	cmd.Flags().IntVar(&f.port, "port", 0, "port on 127.0.0.1 (default: a free port)")
	cmd.Flags().StringArrayVar(&f.dirs, "knowledge-dir", nil, "directory of local Markdown runbooks to index (repeatable; never uploaded, never written)")
	cmd.Flags().StringVar(&f.auditLog, "audit-log", "", "append audit records to this file (default: spec.audit file, else stderr)")
	return cmd
}

// runUI prints the sign-in URL to out once it listens.
func runUI(ctx context.Context, f *uiFlags, out, errOut io.Writer) error {
	r := config.LoadFile(f.cluster.file, config.Options{AllowExternalPaths: f.cluster.allowExternal})
	if !r.OK() {
		return reportInvalid(errOut, r, f.cluster.file)
	}
	k := knowledgeFlags{dirs: f.dirs, file: f.cluster.file, allowExternal: f.cluster.allowExternal}
	kb, err := k.load(errOut)
	if err != nil {
		return err
	}
	sink, closeSink, err := mcpAuditSink(f.auditLog, r.Platform, errOut)
	if err != nil {
		return err
	}
	defer func() { _ = closeSink() }()
	local, tok, err := server.NewLocal(osUser(), time.Now())
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(errOut, nil))
	h, err := server.New(server.Options{
		Backend:   &mcpBackend{flags: &f.cluster, cfg: r, warn: errOut, now: now},
		Knowledge: kb, Local: local, Audit: sink, Ring: &server.Ring{Replica: "local"},
		Version: buildinfo.Get().Version, Log: log,
	})
	if err != nil {
		return err
	}
	// Loopback only (spec 500 AC11): the address is fixed, not a flag.
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(f.port))
	if err := server.CheckListen(addr, false); err != nil {
		return err
	}
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	srv := server.HTTPServer(addr, h.Handler())
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(l) }()
	_, _ = fmt.Fprintf(out, "KAIO UI: open this URL within %s (it works once):\n  http://%s/ui/login?token=%s\n",
		server.LocalTokenTTL, l.Addr(), tok)
	select {
	case err := <-errc:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}
