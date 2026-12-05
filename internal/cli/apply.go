package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/internal/audit"
	"github.com/just-salad-2712/kaio/internal/engine"
	"github.com/just-salad-2712/kaio/internal/rbac"
)

func newApplyCommand() *cobra.Command {
	var (
		f          clusterFlags
		planFile   string
		keepFailed bool
	)
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Install or upgrade the platform described by kaio.yaml",
		Long: `Apply computes a server-side plan (or loads one with --plan), then
installs and upgrades addons in dependency order, waiting for readiness,
and finally applies KAIO's wiring objects.

Apply stops at the first failing addon: a failed upgrade is rolled back, a
failed first install is uninstalled (unless --keep-failed). Concurrent
applies are prevented by a lock; a plan made before the cluster changed is
refused (E_PLAN_STALE). Every step is written to the audit sink.`,
		Example: `  kaio apply
  kaio plan --out plan.json && kaio apply --plan plan.json`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			f.writes = true
			s, err := open(ctx, &f, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			if !s.conn.CanApply {
				return errNotApplier
			}
			sink, closeSink, err := audit.FromConfig(s.config.Platform.Spec.Audit, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			defer func() { _ = closeSink() }()
			r := s.runner(true, sink)
			r.KeepFailed = keepFailed

			var p *engine.Plan
			if planFile != "" {
				if p, err = readPlan(planFile); err != nil {
					return err
				}
			} else if p, err = r.Plan(ctx, s.desired, engine.DiffServer); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if err := p.WriteText(w); err != nil {
				return wrapWrite(err)
			}
			if !p.Empty() || p.BaseRecord == "" {
				if err := ensureSystemNamespace(ctx, s.conn.Client); err != nil {
					return err
				}
			}
			if err := r.Apply(ctx, s.desired, p); err != nil {
				return err
			}
			if p.Empty() {
				_, err = fmt.Fprintln(w, "\nNo changes.")
			} else {
				_, err = fmt.Fprintf(w, "\nApply complete: platform %s.\n", s.platform)
			}
			return wrapWrite(err)
		},
	}
	f.add(cmd, true)
	cmd.Flags().StringVar(&planFile, "plan", "", "apply exactly this plan (from 'kaio plan --out')")
	cmd.Flags().BoolVar(&keepFailed, "keep-failed", false, "keep a failed first install for inspection instead of uninstalling it")
	return cmd
}

// ensureSystemNamespace creates the namespace of the lock and the
// installation record if needed.
func ensureSystemNamespace(ctx context.Context, c client.Client) error {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: rbac.DefaultSystemNamespace,
		Labels: map[string]string{engine.LabelManagedBy: engine.ManagedBy}}}
	if err := c.Create(ctx, ns); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create namespace %s: %w", ns.Name, err)
	}
	return nil
}
