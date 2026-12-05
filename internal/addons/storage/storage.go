// Package storage is the storage addon (spec 230): a CSI driver chosen by
// provider, KAIO-managed StorageClasses, and PVC autoscaling with
// pvc-autoresizer, capped by a ValidatingAdmissionPolicy.
package storage

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/addons/base"
	"github.com/just-salad-2712/kaio/internal/addons/monitoring"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// Name is the addon name.
const Name = "storage"

// Values keys: each chart of the bundle gets its values under one
// reserved key of spec.addons.storage.values.
const (
	StorageValuesEBS         = "ebsCSI"
	StorageValuesLocalPath   = "localPath"
	StorageValuesAutoresizer = "autoresizer"
	// LocalPathProvisioner is the provisioner name of KAIO's local-path
	// install, distinct from any bundled local-path (kind, k3s).
	LocalPathProvisioner = "kaio.io/local-path"
	// EBSProvisioner is the aws-ebs-csi-driver provisioner name.
	EBSProvisioner = "ebs.csi.aws.com"
)

// Charts of the storage bundle, by provider.
const (
	chartEBS         = "aws-ebs-csi-driver"
	chartLocalPath   = "local-path-provisioner"
	chartAutoresizer = "pvc-autoresizer"
)

// Annotations read by Kubernetes and pvc-autoresizer.
const (
	annotationDefaultClass = "storageclass.kubernetes.io/is-default-class"
	annotationResize       = "resize.topolvm.io/enabled"
	annotationLimit        = "resize.topolvm.io/storage_limit"
	// LimitPolicy is the ValidatingAdmissionPolicy capping PVC limits.
	LimitPolicy = "kaio-storage-autoscale-limit"
)

// Addon is the storage addon.
type Addon struct{ base.Addon }

var (
	_ addon.Addon      = Addon{}
	_ addon.EarlyWirer = Addon{}
	_ addon.Noter      = Addon{}
)

// New returns the storage addon.
func New(deps ...addon.Dependency) Addon {
	return Addon{base.Addon{M: addon.Meta{Name: Name, DefaultNamespace: "kaio-storage", DocsURL: "https://kubernetes.io/docs/concepts/storage/"}, Deps: deps}}
}

// Render implements addon.Addon: the provider's driver chart, then the
// autoresizer when autoscale is on. Each chart gets its reserved values key.
func (a Addon) Render(_ context.Context, in addon.RenderInput) ([]addon.HelmRelease, error) {
	s := spec(in.Config)
	var want []string
	switch s.EffectiveProvider() {
	case v1alpha1.StorageAWSEBS:
		if !foreignEBS(in) {
			want = append(want, chartEBS)
		}
	case v1alpha1.StorageLocalPath:
		want = append(want, chartLocalPath)
	}
	if s.Autoscale.IsEnabled() {
		want = append(want, chartAutoresizer)
	}
	key := map[string]string{chartEBS: StorageValuesEBS, chartLocalPath: StorageValuesLocalPath, chartAutoresizer: StorageValuesAutoresizer}
	out := make([]addon.HelmRelease, 0, len(want))
	for _, name := range want {
		c, ok := chartNamed(in.Charts, name)
		if !ok {
			return nil, fmt.Errorf("compat matrix entry lacks chart %s", name)
		}
		vals, _ := in.Values[key[name]].(map[string]any)
		out = append(out, addon.HelmRelease{Name: "kaio-" + name, Namespace: in.Namespace, Chart: c, Values: maps.Clone(orEmpty(vals))})
	}
	return out, nil
}

// foreignEBS reports whether the EBS CSI driver is already installed by
// someone else, e.g. as the EKS managed add-on: KAIO then installs no
// second copy and manages StorageClasses only (spec 230 §4.1, AC8).
func foreignEBS(in addon.RenderInput) bool {
	return spec(in.Config).EffectiveProvider() == v1alpha1.StorageAWSEBS && in.Facts.HasForeignCSIDriver(EBSProvisioner)
}

// Notes implements addon.Noter.
func (a Addon) Notes(_ context.Context, in addon.RenderInput) []string {
	if foreignEBS(in) {
		return []string{"CSIDriver " + EBSProvisioner + " is installed outside KAIO (e.g. the EKS managed add-on); " +
			"KAIO does not install aws-ebs-csi-driver and manages StorageClasses only"}
	}
	return nil
}

// EarlyWiring implements addon.EarlyWirer: the managed StorageClasses must
// exist before later addons create PVCs.
func (a Addon) EarlyWiring(_ context.Context, in addon.WiringInput) ([]*unstructured.Unstructured, error) {
	if !in.Enabled[Name] {
		return nil, nil
	}
	s := spec(in.Config)
	autoscale := map[string]bool{}
	if s.Autoscale.IsEnabled() {
		for _, c := range s.Autoscale.Classes {
			autoscale[c] = true
		}
	}
	out := make([]*unstructured.Unstructured, 0, len(s.Classes))
	for _, c := range s.Classes {
		out = append(out, storageClass(in.Config, c, autoscale[c.Name]))
	}
	return out, nil
}

// Wiring implements addon.Addon: the autoscale limit policy and, with
// monitoring, PVC usage alerts (spec 230 §4.2, §4.4).
func (a Addon) Wiring(_ context.Context, in addon.WiringInput) ([]*unstructured.Unstructured, error) {
	if !in.Enabled[Name] {
		return nil, nil
	}
	s := spec(in.Config)
	var out []*unstructured.Unstructured
	if s.Autoscale.IsEnabled() && len(s.Autoscale.Classes) > 0 && s.Autoscale.MaxSize != "" {
		out = append(out, limitPolicy(s.Autoscale)...)
	}
	if monitoring.Enabled(in) {
		out = append(out, monitoring.PrometheusRule(in.Namespaces[Name], "kaio-storage", pvcRules))
	}
	return out, nil
}

// pvcRules alert on PVC usage with the doctor thresholds (spec 230 §4.3).
var pvcRules = []monitoring.Rule{
	{Alert: "KAIOPersistentVolumeNearFull", Severity: "warning", For: "15m",
		Expr:    "kubelet_volume_stats_used_bytes / kubelet_volume_stats_capacity_bytes > 0.8",
		Summary: "PVC {{ $labels.namespace }}/{{ $labels.persistentvolumeclaim }} is more than 80% full"},
	{Alert: "KAIOPersistentVolumeFull", Severity: "critical", For: "5m",
		Expr:    "kubelet_volume_stats_used_bytes / kubelet_volume_stats_capacity_bytes > 0.9",
		Summary: "PVC {{ $labels.namespace }}/{{ $labels.persistentvolumeclaim }} is more than 90% full"},
}

func spec(p *v1alpha1.Platform) *v1alpha1.StorageAddon {
	if p == nil || p.Spec.Addons.Storage == nil {
		return &v1alpha1.StorageAddon{}
	}
	return p.Spec.Addons.Storage
}

func chartNamed(charts []addon.ChartRef, name string) (addon.ChartRef, bool) {
	for _, c := range charts {
		if c.Name == name {
			return c, true
		}
	}
	return addon.ChartRef{}, false
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// storageClass renders a KAIO-managed class with the spec 230 §4.1 defaults:
// Retain in production, expansion on where supported, WaitForFirstConsumer,
// and encryption for every EBS class.
func storageClass(p *v1alpha1.Platform, c v1alpha1.StorageClassSpec, autoscale bool) *unstructured.Unstructured {
	s := p.Spec.Addons.Storage
	provider := s.EffectiveProvider()
	provisioner := c.Provisioner
	params := map[string]any{}
	for k, v := range c.Parameters {
		params[k] = v
	}
	expansion := true
	switch provider {
	case v1alpha1.StorageAWSEBS:
		provisioner = EBSProvisioner
		params["encrypted"] = "true"
		if s.AWSEBS != nil && s.AWSEBS.KMSKeyID != "" {
			params["kmsKeyId"] = s.AWSEBS.KMSKeyID
		}
	case v1alpha1.StorageLocalPath:
		provisioner = LocalPathProvisioner
		expansion = false
	}
	if c.AllowVolumeExpansion != nil {
		expansion = *c.AllowVolumeExpansion
	}
	reclaim := c.ReclaimPolicy
	if reclaim == "" {
		reclaim = "Delete"
		if p.Spec.Profile == v1alpha1.ProfileProduction {
			reclaim = "Retain"
		}
	}
	binding := c.VolumeBindingMode
	if binding == "" {
		binding = "WaitForFirstConsumer"
	}
	annotations := map[string]any{annotationDefaultClass: strconv.FormatBool(c.Default != nil && *c.Default)}
	if autoscale {
		annotations[annotationResize] = "true"
	}
	obj := map[string]any{
		"apiVersion":           "storage.k8s.io/v1",
		"kind":                 "StorageClass",
		"metadata":             map[string]any{"name": c.Name, "annotations": annotations},
		"provisioner":          provisioner,
		"reclaimPolicy":        reclaim,
		"volumeBindingMode":    binding,
		"allowVolumeExpansion": expansion,
	}
	if len(params) > 0 {
		obj["parameters"] = params
	}
	return &unstructured.Unstructured{Object: obj}
}

// limitPolicy caps resize.topolvm.io/storage_limit of PVCs on autoscale
// classes at maxSize: pvc-autoresizer has no global cap (spec 230 §4.2).
func limitPolicy(a *v1alpha1.AutoscaleSpec) []*unstructured.Unstructured {
	quoted := make([]string, 0, len(a.Classes))
	for _, c := range a.Classes {
		quoted = append(quoted, "'"+c+"'")
	}
	policy := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "admissionregistration.k8s.io/v1",
		"kind":       "ValidatingAdmissionPolicy",
		"metadata":   map[string]any{"name": LimitPolicy},
		"spec": map[string]any{
			"failurePolicy": "Fail",
			"matchConstraints": map[string]any{"resourceRules": []any{map[string]any{
				"apiGroups": []any{""}, "apiVersions": []any{"v1"},
				"operations": []any{"CREATE", "UPDATE"}, "resources": []any{"persistentvolumeclaims"},
			}}},
			"matchConditions": []any{
				map[string]any{"name": "autoscale-class", "expression": "has(object.spec.storageClassName) && object.spec.storageClassName in [" + strings.Join(quoted, ", ") + "]"},
				map[string]any{"name": "has-limit", "expression": "has(object.metadata.annotations) && '" + annotationLimit + "' in object.metadata.annotations"},
			},
			"validations": []any{map[string]any{
				"expression": "isQuantity(object.metadata.annotations['" + annotationLimit + "']) && quantity(object.metadata.annotations['" + annotationLimit + "']).compareTo(quantity('" + a.MaxSize + "')) <= 0",
				"message":    annotationLimit + " must be a quantity no larger than the platform autoscale maxSize (" + a.MaxSize + ")",
				"reason":     "Invalid",
			}},
		},
	}}
	binding := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "admissionregistration.k8s.io/v1",
		"kind":       "ValidatingAdmissionPolicyBinding",
		"metadata":   map[string]any{"name": LimitPolicy},
		"spec":       map[string]any{"policyName": LimitPolicy, "validationActions": []any{"Deny"}},
	}}
	return []*unstructured.Unstructured{policy, binding}
}
