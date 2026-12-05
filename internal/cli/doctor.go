package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/internal/buildinfo"
	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/internal/kube"
	"github.com/just-salad-2712/kaio/internal/prom"
	"github.com/just-salad-2712/kaio/internal/record"
)

// errFindings makes Execute return ExitFindings.
var errFindings = errors.New("findings at or above the --fail-on severity")

// now is the clock doctor observes; tests replace it.
var now = time.Now

func newDoctorCommand() *cobra.Command {
	var (
		f        clusterFlags
		output   string
		failOn   string
		security bool
		addon    string
		at       string
	)
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose the platform: findings with evidence and remediation",
		Long: `Doctor reads the cluster with the read-only identity and reports findings:
each has a rule ID, a severity, the resource, evidence and a remediation.
It never reads Secrets or container logs. Evidence copied from the cluster
is marked untrusted.

Exit codes: 0 no finding at or above --fail-on (or no --fail-on), 1 error,
2 findings at or above --fail-on, 64 usage error.`,
		Example: `  kaio doctor
  kaio doctor --addon cert-manager -o json
  kaio doctor --security -o sarif > kaio.sarif
  kaio doctor --fail-on high`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !slices.Contains([]string{"table", "json", "yaml", "sarif"}, output) {
				return usageError{err: fmt.Errorf("invalid --output %q: use table|json|yaml|sarif", output)}
			}
			var threshold doctor.Severity
			if failOn != "" {
				s, err := doctor.ParseSeverity(failOn)
				if err != nil {
					return usageError{err: fmt.Errorf("invalid --fail-on: %w", err)}
				}
				threshold = s
			}
			if addon != "" {
				names, err := addonNames()
				if err != nil {
					return err
				}
				if !slices.Contains(names, addon) {
					return usageError{err: fmt.Errorf("invalid --addon %q: use one of %s", addon, strings.Join(names, ", "))}
				}
			}
			clock := now()
			if at != "" {
				t, err := time.Parse(time.RFC3339, at)
				if err != nil {
					return usageError{err: fmt.Errorf("invalid --assume-time: %w", err)}
				}
				clock = t
			}
			ctx := cmd.Context()
			s, err := open(ctx, &f, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			rules := doctor.Select(doctor.Builtin(), doctor.Options{Security: security, Addon: addon})
			rep, err := runDoctor(ctx, s, clock, rules)
			if err != nil {
				return err
			}
			for _, e := range rep.Errors {
				fmt.Fprintf(cmd.ErrOrStderr(), "Warning: rule %s did not run: %s\n", e.Rule, e.Error)
			}
			if err := printDoctor(cmd.OutOrStdout(), rep, rules, output); err != nil {
				return err
			}
			if threshold != 0 && rep.Max() >= threshold {
				return fmt.Errorf("%w (%s)", errFindings, threshold)
			}
			return nil
		},
	}
	f.add(cmd, false)
	cmd.Flags().StringVarP(&output, "output", "o", "table", "output format: table|json|yaml|sarif")
	cmd.Flags().StringVar(&failOn, "fail-on", "", "exit 2 when a finding has this severity or higher: info|low|medium|high|critical")
	cmd.Flags().BoolVar(&security, "security", false, "also run the security rules")
	cmd.Flags().StringVar(&addon, "addon", "", "run only the rules of this addon")
	// Eval scenarios (spec 001 §4.7) judge time-based rules without waiting:
	// doctor only reads, so evaluating at another time changes no state.
	cmd.Flags().StringVar(&at, "assume-time", "", "evaluate time-based rules as of this RFC 3339 time (testing)")
	_ = cmd.Flags().MarkHidden("assume-time")
	return cmd
}

// runDoctor runs rules against the session's cluster as of clock.
func runDoctor(ctx context.Context, s *session, clock time.Time, rules []doctor.Rule) (*doctor.Report, error) {
	rc := kube.NewReadClient(s.conn.Client)
	env := &doctor.Env{
		Client: rc, Now: clock, Config: s.config.Platform, Platform: s.platform,
		KubeVersion: s.conn.Version, Namespaces: map[string]string{}, Installed: map[string]string{},
		APIServerCertNotAfter: s.conn.APIServerCertNotAfter,
	}
	for _, a := range s.desired.Addons {
		env.Namespaces[a.Name] = a.Namespace
	}
	rec, err := record.Load(ctx, s.readStore(), s.platform)
	switch {
	case err == nil:
		env.Record = rec
		for _, a := range rec.Addons {
			env.Installed[a.Name] = a.Version
		}
	case !errors.Is(err, record.ErrNoRecord):
		return nil, err
	}
	env.Metrics, env.MetricsReason = metricsQuerier(s)
	return doctor.Run(ctx, env, rules), nil
}

func addonNames() ([]string, error) {
	reg, err := registry.Builtin()
	if err != nil {
		return nil, fmt.Errorf("built-in addon registry: %w", err)
	}
	names := reg.Names()
	slices.Sort(names)
	return names, nil
}

func printDoctor(w io.Writer, rep *doctor.Report, rules []doctor.Rule, output string) error {
	switch output {
	case "json", "sarif":
		var v any = rep
		if output == "sarif" {
			v = doctor.SARIF(rep, rules, buildinfo.Get().Version)
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(v); err != nil {
			return fmt.Errorf("encode %s: %w", output, err)
		}
		return nil
	case "yaml":
		b, err := yaml.Marshal(rep)
		if err != nil {
			return fmt.Errorf("encode yaml: %w", err)
		}
		_, err = w.Write(b)
		return err //nolint:wrapcheck // writing to the command's output
	}
	if len(rep.Findings) == 0 {
		_, err := fmt.Fprintf(w, "No findings (%d rules ran).\n", len(rep.Rules))
		return err //nolint:wrapcheck // writing to the command's output
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SEVERITY\tRULE\tRESOURCE\tMESSAGE")
	for _, f := range rep.Findings {
		res := "-"
		if f.Resource != nil {
			res = f.Resource.String()
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.Severity, f.ID, res, oneLine(f.Message))
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write table: %w", err)
	}
	_, err := fmt.Fprintf(w, "\n%d finding(s); -o json shows evidence and remediation.\n", len(rep.Findings))
	return err //nolint:wrapcheck // writing to the command's output
}

// oneLine keeps table rows on one line: messages can include cluster text.
func oneLine(s string) string {
	return strings.Join(strings.Fields(doctor.Sanitize(s)), " ")
}

// metricsQuerier picks the Prometheus source of spec 200 §4.9: an
// external URL directly (without credentials: the CLI never reads the
// bearer-token Secret), otherwise the in-cluster Service through the API
// server service proxy (kaio-reader-metrics Role).
func metricsQuerier(s *session) (doctor.Querier, string) {
	p := s.config.Platform
	if m := p.Spec.Metrics; m != nil && m.Source == v1alpha1.MetricsExternal && m.URL != "" {
		get, err := prom.HTTPGetter(m.URL, nil)
		if err != nil {
			return nil, err.Error()
		}
		return &prom.Client{Get: get}, ""
	}
	external := p.Spec.Metrics != nil && p.Spec.Metrics.Source == v1alpha1.MetricsExternal
	if mon := p.Spec.Addons.Monitoring; !external && (mon == nil || !mon.IsEnabled()) {
		return nil, "the monitoring addon is not enabled and spec.metrics names no external source"
	}
	svc := metricsService(p)
	if svc == nil || s.conn.ServiceProxy == nil {
		return nil, "no metrics source reachable"
	}
	return &prom.Client{Get: s.conn.ServiceProxy(*svc)}, ""
}
