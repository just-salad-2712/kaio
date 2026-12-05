package helm

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"

	"github.com/just-salad-2712/kaio/pkg/addon"
)

// RenderOffline renders a release without any cluster access (Helm client
// dry-run) for the given Kubernetes version ("1.37"). Hook manifests are
// appended so every image the chart can deploy is visible; `helm test`
// hooks are left out because KAIO never runs them. Used for image pinning and GitOps render.
func RenderOffline(ctx context.Context, r addon.HelmRelease, chart []byte, kubeMinor string) (string, error) {
	ch, err := load(chart)
	if err != nil {
		return "", err
	}
	cfg := action.NewConfiguration()
	cfg.Releases, cfg.Capabilities = storage.Init(driver.NewMemory()), common.DefaultCapabilities
	i := action.NewInstall(cfg)
	i.DryRunStrategy, i.ReleaseName, i.Namespace = action.DryRunClient, r.Name, r.Namespace
	if kubeMinor != "" {
		i.KubeVersion = &common.KubeVersion{Version: "v" + kubeMinor + ".0", Major: "1", Minor: strings.TrimPrefix(kubeMinor, "1.")}
	}
	if len(r.Images) > 0 {
		i.PostRenderer = labeler{images: r.Images}
	}
	out, err := i.RunWithContext(ctx, ch, r.Values)
	if err != nil {
		return "", fmt.Errorf("render %s: %w", r.Name, err)
	}
	rel, ok := out.(*release.Release)
	if !ok {
		return "", fmt.Errorf("render %s: unsupported release type %T", r.Name, out)
	}
	var b strings.Builder
	b.WriteString(rel.Manifest)
	for _, h := range rel.Hooks {
		if slices.Contains(h.Events, release.HookTest) {
			continue // `helm test` hooks are never run by KAIO
		}
		b.WriteString("\n---\n")
		b.WriteString(h.Manifest)
	}
	return b.String(), nil
}
