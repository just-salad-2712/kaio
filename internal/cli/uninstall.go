package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/internal/audit"
	"github.com/just-salad-2712/kaio/internal/engine"
)

func newUninstallCommand() *cobra.Command {
	var (
		f          clusterFlags
		yes, purge bool
	)
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove every addon of the platform, in reverse dependency order",
		Long: `Uninstall deletes KAIO's wiring objects, then the Helm releases of every
installed addon in reverse dependency order, then the installation record.

CRDs (and so all custom resources) are kept unless --purge is given, which
deletes only CRDs labelled as managed by KAIO for this platform.`,
		Example: `  kaio uninstall --yes
  kaio uninstall --yes --purge`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !yes {
				return usageError{err: fmt.Errorf("uninstall removes every addon of the platform; re-run with --yes to confirm")}
			}
			ctx := cmd.Context()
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
			if err := s.runner(true, sink).Uninstall(ctx, s.platform); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if purge {
				var crds apiextensionsv1.CustomResourceDefinitionList
				sel := client.MatchingLabels{engine.LabelManagedBy: engine.ManagedBy, engine.LabelPlatform: s.platform}
				if err := s.conn.Client.List(ctx, &crds, sel); err != nil {
					return fmt.Errorf("list CRDs: %w", err)
				}
				for i := range crds.Items {
					crd := &crds.Items[i]
					if err := s.conn.Client.Delete(ctx, crd); err != nil && !apierrors.IsNotFound(err) {
						return fmt.Errorf("delete CRD %s: %w", crd.Name, err)
					}
					if _, err := fmt.Fprintf(w, "deleted CRD %s\n", crd.Name); err != nil {
						return wrapWrite(err)
					}
				}
			}
			_, err = fmt.Fprintf(w, "Platform %s uninstalled.\n", s.platform)
			return wrapWrite(err)
		},
	}
	f.add(cmd, true)
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the uninstall")
	cmd.Flags().BoolVar(&purge, "purge", false, "also delete the CRDs KAIO installed (deletes all their custom resources)")
	return cmd
}
