package doctor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/just-salad-2712/kaio/internal/kube"
)

// Helm's release annotations and chart label on rendered workloads.
const (
	helmReleaseName      = "meta.helm.sh/release-name"
	helmReleaseNamespace = "meta.helm.sh/release-namespace"
	helmChartLabel       = "helm.sh/chart"
)

// addonDrift compares the cluster with the installation record, using only
// what the reader can see (Helm's release storage is in Secrets, which KAIO
// never reads): recorded wiring objects that are gone, and workloads of a
// recorded release whose helm.sh/chart label names another chart version.
func addonDrift(ctx context.Context, e *Env) ([]Finding, error) {
	if e.Record == nil {
		return nil, nil
	}
	var out []Finding
	for _, ref := range e.Record.Wiring {
		gvk := schema.FromAPIVersionAndKind(ref.APIVersion, ref.Kind)
		items, err := e.List(ctx, ref.APIVersion, ref.Kind)
		if apierrors.IsForbidden(err) || errors.Is(err, kube.ErrSecretAccess) {
			continue // e.g. ConfigMaps outside the KAIO namespace: not visible to the reader
		}
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(items, func(u unstructured.Unstructured) bool {
			return u.GetNamespace() == ref.Namespace && u.GetName() == ref.Name
		}) {
			continue
		}
		served, err := e.Served(ctx, ref.APIVersion, ref.Kind)
		if err != nil {
			return nil, err
		}
		why := "its kind is no longer served"
		if served {
			why = "it was deleted"
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: ref.APIVersion, Kind: gvk.Kind, Namespace: ref.Namespace, Name: ref.Name},
			Message:  fmt.Sprintf("wiring object %s %s recorded by the last apply is missing", ref.Kind, nsNameOf(ref.Namespace, ref.Name)),
			Evidence: []Evidence{trusted("installation record", "wiring %s %s: %s", ref.Kind, nsNameOf(ref.Namespace, ref.Name), why)},
		})
	}
	workloads, err := e.workloads(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range e.Record.Addons {
		for _, rel := range a.Releases {
			want := rel.Chart.Name + "-" + rel.Chart.Version
			for _, w := range workloads {
				if w.annotations[helmReleaseName] != rel.Name || w.annotations[helmReleaseNamespace] != rel.Namespace {
					continue
				}
				got, ok := w.labels[helmChartLabel]
				if !ok || got == want || !isChartVersion(strings.TrimPrefix(got, rel.Chart.Name+"-"), got) {
					continue // charts without the label, or subcharts
				}
				out = append(out, Finding{
					Addon:    a.Name,
					Resource: &Resource{APIVersion: "apps/v1", Kind: w.kind, Namespace: w.namespace, Name: w.name},
					Message:  fmt.Sprintf("%s %s of release %s runs chart %s, the last kaio apply installed %s", w.kind, nsNameOf(w.namespace, w.name), rel.Name, got, want),
					Evidence: []Evidence{
						trusted("installation record", "release %s/%s: chart %s", rel.Namespace, rel.Name, want),
						untrusted("label "+helmChartLabel, got),
					},
				})
			}
		}
	}
	return out, nil
}

func nsNameOf(ns, name string) string {
	if ns == "" {
		return name
	}
	return ns + "/" + name
}

// isChartVersion reports whether rest, the label after "<chart>-", is a
// version ("1.2.3", "v1.2.3"), so subcharts ("<chart>-addons-1.0") are
// told apart from the chart itself.
func isChartVersion(rest, label string) bool {
	if rest == label || rest == "" {
		return false
	}
	rest = strings.TrimPrefix(rest, "v")
	return rest != "" && rest[0] >= '0' && rest[0] <= '9'
}
