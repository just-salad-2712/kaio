package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/rbac"
)

// Prometheus Service used when metrics.source is kaio: the prometheus-operated
// Service created by the Prometheus Operator in the monitoring namespace.
const (
	kaioPrometheusService = "prometheus-operated"
	kaioPrometheusPort    = 9090
	defaultMonitoringNS   = "monitoring"
)

func newRBACCommand() *cobra.Command {
	var role, file, namespace string
	cmd := &cobra.Command{
		Use:   "rbac",
		Short: "Print the least-privilege RBAC for a KAIO identity",
		Long: `Print the Kubernetes RBAC objects for a KAIO role as YAML.

--role reader prints the kaio-reader ClusterRole, a Role for the installation
record in the KAIO system namespace and, unless metrics come from an external
URL, a Role allowing the API server service proxy to the one Prometheus
Service (spec 200 §4.8) and, in gitops delivery mode, a Role to get the
argocd-cm ConfigMap by name (spec 210). It never grants secrets, pods/log, pods/exec,
nodes/proxy, cluster-wide configmaps or write verbs. Bind it with your own
RoleBindings/ClusterRoleBindings.

With -f, the Prometheus Service is taken from spec.metrics; without it, the
default (KAIO's monitoring addon in namespace "monitoring") is assumed.
The applier role is generated from rendered addons and arrives with apply.`,
		Example: `  kaio rbac --role reader
  kaio rbac --role reader -f kaio.yaml | kubectl apply -f -`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if role != "reader" {
				return usageError{err: fmt.Errorf("invalid --role %q: only reader is available", role)}
			}
			opts := rbac.ReaderOptions{SystemNamespace: namespace, Metrics: &rbac.MetricsService{
				Namespace: defaultMonitoringNS, Name: kaioPrometheusService, Port: kaioPrometheusPort,
			}}
			if file != "" {
				r := config.LoadFile(file, config.Options{})
				if !r.OK() {
					if err := printValidation(cmd.ErrOrStderr(), r, file, "text", false); err != nil {
						return err
					}
					return fmt.Errorf("%w: %d error(s)", errInvalid, r.Diagnostics.Errors())
				}
				opts.Metrics = metricsService(r.Platform)
				if d := r.Platform.Spec.Delivery; d != nil && d.Mode == v1alpha1.DeliveryGitOps && d.ArgoCD != nil {
					opts.ArgoCDNamespace = d.ArgoCD.Namespace
				}
			}
			b, err := rbac.YAML(rbac.Reader(opts))
			if err != nil {
				return fmt.Errorf("render rbac: %w", err)
			}
			_, err = cmd.OutOrStdout().Write(b)
			return wrapWrite(err)
		},
	}
	cmd.Flags().StringVar(&role, "role", "reader", "role to print: reader")
	cmd.Flags().StringVarP(&file, "file", "f", "", "kaio.yaml to read spec.metrics from (optional)")
	cmd.Flags().StringVar(&namespace, "namespace", rbac.DefaultSystemNamespace, "KAIO system namespace (installation record)")
	return cmd
}

// metricsService returns the Prometheus Service the CLI reaches through the
// API server proxy, or nil when metrics come from an external URL.
func metricsService(p *v1alpha1.Platform) *rbac.MetricsService {
	m := p.Spec.Metrics
	if m != nil && m.Source == v1alpha1.MetricsExternal {
		if s := m.ServiceRef; s != nil {
			return &rbac.MetricsService{Namespace: s.Namespace, Name: s.Name, Port: s.Port}
		}
		return nil
	}
	ns := defaultMonitoringNS
	if mon := p.Spec.Addons.Monitoring; mon != nil && mon.Namespace != "" {
		ns = mon.Namespace
	}
	return &rbac.MetricsService{Namespace: ns, Name: kaioPrometheusService, Port: kaioPrometheusPort}
}
