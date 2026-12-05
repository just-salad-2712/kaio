package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/internal/engine"
	"github.com/just-salad-2712/kaio/internal/kube"
	"github.com/just-salad-2712/kaio/internal/record"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// statusReport is the -o json schema of kaio status.
type statusReport struct {
	Platform    string        `json:"platform"`
	KAIOVersion string        `json:"kaioVersion"`
	AppliedAt   time.Time     `json:"appliedAt"`
	PlanHash    string        `json:"planHash"`
	Addons      []addonStatus `json:"addons"`
}

type addonStatus struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Namespace string `json:"namespace"`
	// Ready is true when every KAIO-labelled workload of the addon is ready.
	Ready          bool `json:"ready"`
	WorkloadsReady int  `json:"workloadsReady"`
	Workloads      int  `json:"workloads"`
}

var errNotInstalled = errors.New("platform is not installed")

func newStatusCommand() *cobra.Command {
	var (
		f      clusterFlags
		output string
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show installed addon versions and health",
		Long: `Status reads the installation record (never Helm's Secret-backed release
storage) and the readiness of each addon's workloads. It works with the
read-only kaio-reader identity.`,
		Example: `  kaio status
  kaio status -o json`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if output != "text" && output != "json" {
				return usageError{err: fmt.Errorf("invalid --output %q: use text|json", output)}
			}
			ctx := cmd.Context()
			s, err := open(ctx, &f, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			rec, err := record.Load(ctx, s.readStore(), s.platform)
			if errors.Is(err, record.ErrNoRecord) {
				return fmt.Errorf("%w: %s has no installation record; run kaio apply", errNotInstalled, s.platform)
			}
			if err != nil {
				return err
			}
			rep, err := buildStatus(ctx, kube.NewReadClient(s.conn.Client), rec)
			if err != nil {
				return err
			}
			if err := printStatus(cmd.OutOrStdout(), rep, output); err != nil {
				return err
			}
			for _, a := range rep.Addons {
				if !a.Ready {
					return fmt.Errorf("addon %s is not ready (%d/%d workloads)", a.Name, a.WorkloadsReady, a.Workloads)
				}
			}
			return nil
		},
	}
	f.add(cmd, false)
	cmd.Flags().StringVarP(&output, "output", "o", "text", "output format: text|json")
	return cmd
}

func buildStatus(ctx context.Context, rc addon.ReadClient, rec *record.Record) (*statusReport, error) {
	rep := &statusReport{Platform: rec.Platform, KAIOVersion: rec.KAIOVersion, AppliedAt: rec.AppliedAt, PlanHash: rec.PlanHash, Addons: []addonStatus{}}
	sel := client.MatchingLabels{engine.LabelManagedBy: engine.ManagedBy, engine.LabelPlatform: rec.Platform}
	for _, a := range rec.Addons {
		st := addonStatus{Name: a.Name, Version: a.Version, Namespace: a.Namespace}
		namespaces := map[string]bool{}
		for _, r := range a.Releases {
			namespaces[r.Namespace] = true
		}
		for ns := range namespaces {
			ready, total, err := workloads(ctx, rc, ns, sel)
			if err != nil {
				return nil, err
			}
			st.WorkloadsReady += ready
			st.Workloads += total
		}
		st.Ready = st.WorkloadsReady == st.Workloads
		rep.Addons = append(rep.Addons, st)
	}
	return rep, nil
}

func workloads(ctx context.Context, rc addon.ReadClient, ns string, sel client.MatchingLabels) (ready, total int, err error) {
	var deps appsv1.DeploymentList
	if err := rc.List(ctx, &deps, client.InNamespace(ns), sel); err != nil {
		return 0, 0, fmt.Errorf("list deployments in %s: %w", ns, err)
	}
	for _, d := range deps.Items {
		total++
		want := int32(1)
		if d.Spec.Replicas != nil {
			want = *d.Spec.Replicas
		}
		if d.Status.ObservedGeneration >= d.Generation && d.Status.UpdatedReplicas == want && d.Status.AvailableReplicas == want {
			ready++
		}
	}
	var sts appsv1.StatefulSetList
	if err := rc.List(ctx, &sts, client.InNamespace(ns), sel); err != nil {
		return 0, 0, fmt.Errorf("list statefulsets in %s: %w", ns, err)
	}
	for _, s := range sts.Items {
		total++
		want := int32(1)
		if s.Spec.Replicas != nil {
			want = *s.Spec.Replicas
		}
		if s.Status.ObservedGeneration >= s.Generation && s.Status.ReadyReplicas == want {
			ready++
		}
	}
	var dss appsv1.DaemonSetList
	if err := rc.List(ctx, &dss, client.InNamespace(ns), sel); err != nil {
		return 0, 0, fmt.Errorf("list daemonsets in %s: %w", ns, err)
	}
	for _, d := range dss.Items {
		total++
		if d.Status.ObservedGeneration >= d.Generation && d.Status.NumberReady == d.Status.DesiredNumberScheduled {
			ready++
		}
	}
	return ready, total, nil
}

func printStatus(w io.Writer, rep *statusReport, output string) error {
	if output == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return wrapWrite(enc.Encode(rep))
	}
	if _, err := fmt.Fprintf(w, "Platform %s (applied %s by KAIO %s)\n\n", rep.Platform, rep.AppliedAt.Format(time.RFC3339), rep.KAIOVersion); err != nil {
		return wrapWrite(err)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ADDON\tVERSION\tNAMESPACE\tREADY\tWORKLOADS")
	for _, a := range rep.Addons {
		ready := "yes"
		if !a.Ready {
			ready = "no"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d/%d\n", a.Name, a.Version, a.Namespace, ready, a.WorkloadsReady, a.Workloads)
	}
	return wrapWrite(tw.Flush())
}
