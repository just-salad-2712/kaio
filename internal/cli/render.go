package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/internal/artifact"
	"github.com/just-salad-2712/kaio/internal/buildinfo"
	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/engine"
	"github.com/just-salad-2712/kaio/internal/gitops"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

func newRenderCommand() *cobra.Command {
	var (
		file, format, outDir string
		verify, allowExt     bool
	)
	cmd := &cobra.Command{
		Use:   "render",
		Short: "Render kaio.yaml as GitOps output (Argo CD or plain manifests)",
		Long: `Render turns kaio.yaml into committed, reviewable GitOps output (spec 210):
one directory of fully rendered, digest-pinned manifests per sync-wave, in
dependency order, with wiring last. --format argocd adds an app-of-apps
(root.yaml and apps/) for Argo CD; --format manifests is for Flux,
Argo CD directory sources or kubectl apply --server-side.

Render needs no cluster access and is offline by default: charts come from
the local cache and the binary. --verify-artifacts downloads every chart
again and checks it against the compatibility matrix (run it in CI).

Output is deterministic. Files KAIO generated earlier in the directory are
replaced; other files are kept. Nothing is written when any check fails,
including the secret scan of the output.`,
		Example: `  kaio render --format argocd -o platform/demo-cluster
  kaio render --format manifests -o out --verify-artifacts`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			f := gitops.Format(format)
			if f != gitops.FormatArgoCD && f != gitops.FormatManifests {
				return usageError{err: fmt.Errorf("invalid --format %q: use argocd|manifests", format)}
			}
			if outDir == "" {
				return usageError{err: errors.New("--output-dir (-o) is required")}
			}
			r := config.LoadFile(file, config.Options{AllowExternalPaths: allowExt})
			if !r.OK() {
				return reportInvalid(cmd.ErrOrStderr(), r, file)
			}
			out, err := renderGitOps(cmd.Context(), r, f, verify)
			if err != nil {
				return err
			}
			if err := writeTree(outDir, out.Files); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			for _, n := range out.Notes {
				if _, err := fmt.Fprintf(w, "%s\n\n", n); err != nil {
					return wrapWrite(err)
				}
			}
			_, err = fmt.Fprintf(w, "Rendered %d files to %s (format %s).\n", len(out.Files), outDir, f)
			return wrapWrite(err)
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "kaio.yaml", "path to the kaio.yaml file")
	cmd.Flags().StringVar(&format, "format", "", "output format: argocd|manifests")
	cmd.Flags().StringVarP(&outDir, "output-dir", "o", "", "directory to write the output to")
	cmd.Flags().BoolVar(&verify, "verify-artifacts", false, "download every chart again and verify its digest")
	cmd.Flags().BoolVar(&allowExt, "allow-external-paths", false, "allow valuesFiles and knowledge dirs outside the config directory")
	return cmd
}

func renderGitOps(ctx context.Context, r *config.Result, f gitops.Format, verify bool) (*gitops.Output, error) {
	reg, err := registry.Builtin()
	if err != nil {
		return nil, fmt.Errorf("built-in addon registry: %w", err)
	}
	// No cluster facts: render is offline (spec 200 §4.1).
	d, err := engine.Render(ctx, reg, r.Platform, r.Effective, addon.ClusterFacts{})
	if err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	var enabled []string
	for _, a := range d.Addons {
		enabled = append(enabled, a.Name)
	}
	layers, err := reg.Layers(r.Platform, enabled)
	if err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	fetcher := &artifact.Fetcher{Offline: !verify, Refresh: verify}
	if dir, err := os.UserCacheDir(); err == nil {
		fetcher.CacheDir = filepath.Join(dir, "kaio", "charts")
	}
	kube := r.Effective.Spec.Cluster.KubernetesVersion
	if kube == "" {
		kube = compat.Default().Kubernetes.Max
	}
	out, err := gitops.Render(ctx, d, r.Effective, gitops.Options{
		Format: f,
		Fetch: func(ctx context.Context, c addon.ChartRef) ([]byte, error) {
			return fetcher.Fetch(ctx, compat.Chart{Name: c.Name, Repo: c.Repo, Version: c.Version, Digest: c.Digest})
		},
		KubeMinor:   kube,
		Layers:      layers,
		KAIOVersion: buildinfo.Get().Version,
	})
	if err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	return out, nil
}

// writeTree writes files under dir. Files that start with the generated
// header and are no longer rendered are removed; a non-generated file in
// the way of a generated one is an error, checked before anything is written.
func writeTree(dir string, files map[string][]byte) error {
	var stale []string
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == dir {
			return fs.SkipAll
		}
		if err != nil || e.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return fmt.Errorf("relative path of %s: %w", p, err)
		}
		rel = filepath.ToSlash(rel)
		generated, err := isGenerated(p)
		if err != nil {
			return err
		}
		_, wanted := files[rel]
		switch {
		case wanted && !generated:
			return fmt.Errorf("%s exists and was not generated by kaio render; move it away", p)
		case !wanted && generated:
			stale = append(stale, p)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("output directory: %w", err)
	}
	for _, p := range stale {
		if err := os.Remove(p); err != nil {
			return fmt.Errorf("remove stale %s: %w", p, err)
		}
		removeEmptyParents(filepath.Dir(p), dir)
	}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // GitOps output is meant to be committed and read
			return fmt.Errorf("create %s: %w", filepath.Dir(p), err)
		}
		if err := os.WriteFile(p, files[rel], 0o644); err != nil { //nolint:gosec // GitOps output is meant to be committed and read
			return fmt.Errorf("write %s: %w", p, err)
		}
	}
	return nil
}

func isGenerated(p string) (bool, error) {
	f, err := os.Open(p) //nolint:gosec // a file inside the output directory the user named
	if err != nil {
		return false, fmt.Errorf("open %s: %w", p, err)
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, len(gitops.Header))
	n, _ := f.Read(head)
	return bytes.Equal(head[:n], []byte(gitops.Header)), nil
}

func removeEmptyParents(p, root string) {
	for p != root && strings.HasPrefix(p, root) {
		if err := os.Remove(p); err != nil { // fails when not empty
			return
		}
		p = filepath.Dir(p)
	}
}
