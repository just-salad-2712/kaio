package doctor

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// Fixed PromQL templates of the storage rules (kubelet volume stats).
const (
	queryPVCUsage    = `max by (namespace, persistentvolumeclaim) (kubelet_volume_stats_used_bytes / kubelet_volume_stats_capacity_bytes)`
	queryPVCCapacity = `max by (namespace, persistentvolumeclaim) (kubelet_volume_stats_capacity_bytes)`
	queryPVCGrowth   = `max by (namespace, persistentvolumeclaim) (deriv(kubelet_volume_stats_used_bytes[6h]))`
)

const (
	nearFullWarn       = 0.80
	nearFullHigh       = 0.90
	annotationResizeOn = "resize.topolvm.io/enabled"
	annotationIncrease = "resize.topolvm.io/increase"
	defaultIncrease    = "10%"
	// ebsCooldown is the wait AWS imposes between two modifications of
	// one EBS volume (spec 230 §4.2).
	ebsCooldown = 6 * time.Hour
)

func storageMetricRules() []Rule {
	return []Rule{
		{
			ID: "storage.pvc-near-full", Severity: Medium, Addon: storageAddon,
			Summary:     "A PVC is more than 80% full (high: more than 90%).",
			Remediation: "Clean up data or grow the PVC; with KAIO autoscale, set resize.topolvm.io/storage_limit on the PVC (class in autoscale.classes).",
			Run:         pvcNearFull,
		},
		{
			ID: "storage.pvc-full-no-autoscale", Severity: High, Addon: storageAddon,
			Summary:     "A PVC is more than 90% full and autoscale will not grow it.",
			Remediation: "Grow the PVC now (kubectl patch its storage request, if the class allows expansion), then make it eligible for autoscale: an expandable class in autoscale.classes and a storage_limit annotation.",
			Run:         pvcFullNoAutoscale,
		},
		{
			ID: "storage.autoscale-cooldown-risk", Severity: Medium, Addon: storageAddon,
			Summary:     "An autoscaled EBS PVC grows faster than one resize step can absorb during the EBS modification cooldown (6h).",
			Remediation: "Raise resize.topolvm.io/increase on the PVC so one step covers 6h of growth, or grow it ahead of time.",
			Run:         autoscaleCooldownRisk,
		},
		{
			ID: "storage.expansion-disabled", Severity: Medium, Addon: storageAddon,
			Summary:     "A StorageClass does not allow volume expansion while PVCs on it are more than 80% full.",
			Remediation: "Set allowVolumeExpansion: true on the class if its provisioner supports expansion (KAIO-managed EBS classes do); otherwise plan a migration to a larger volume.",
			Run:         expansionDisabled,
		},
	}
}

// pvcIndex returns the PVCs and classes by name.
func (e *Env) pvcIndex(ctx context.Context) (map[string]*corev1.PersistentVolumeClaim, map[string]*storagev1.StorageClass, error) {
	pvcs, err := ListAs[corev1.PersistentVolumeClaim](ctx, e, "v1", "PersistentVolumeClaim")
	if err != nil {
		return nil, nil, err
	}
	classes, err := ListAs[storagev1.StorageClass](ctx, e, "storage.k8s.io/v1", "StorageClass")
	if err != nil {
		return nil, nil, err
	}
	p := map[string]*corev1.PersistentVolumeClaim{}
	for i := range pvcs {
		p[pvcs[i].Namespace+"/"+pvcs[i].Name] = &pvcs[i]
	}
	c := map[string]*storagev1.StorageClass{}
	for i := range classes {
		c[classes[i].Name] = &classes[i]
	}
	return p, c, nil
}

func className(p *corev1.PersistentVolumeClaim) string {
	if p.Spec.StorageClassName == nil {
		return ""
	}
	return *p.Spec.StorageClassName
}

func expandable(c *storagev1.StorageClass) bool {
	return c != nil && c.AllowVolumeExpansion != nil && *c.AllowVolumeExpansion
}

// autoscaleBlocker says why autoscale will not grow a PVC, or "" when it
// will (spec 230 §4.2: class enabled and expandable, PVC below its limit).
func autoscaleBlocker(p *corev1.PersistentVolumeClaim, c *storagev1.StorageClass) string {
	switch {
	case c == nil:
		return "its StorageClass is unknown"
	case c.Annotations[annotationResizeOn] != "true":
		return "its StorageClass " + c.Name + " is not enabled for autoscale"
	case !expandable(c):
		return "its StorageClass " + c.Name + " does not allow volume expansion"
	}
	l, ok := p.Annotations[annotationLimit]
	if !ok {
		return "it has no " + annotationLimit + " annotation"
	}
	limit, err := resource.ParseQuantity(l)
	if err != nil {
		return "its " + annotationLimit + " is not a quantity"
	}
	size := p.Spec.Resources.Requests[corev1.ResourceStorage]
	if size.Cmp(limit) >= 0 {
		return "it reached its limit " + limit.String()
	}
	return ""
}

func pvcUsageFinding(p *corev1.PersistentVolumeClaim, key string, used float64) Finding {
	res := &Resource{APIVersion: "v1", Kind: "PersistentVolumeClaim", Name: key}
	if p != nil {
		res = pvcRes(p)
	} else if ns, name, ok := strings.Cut(key, "/"); ok {
		res.Namespace, res.Name = ns, name
	}
	return Finding{
		Resource: res,
		Message:  fmt.Sprintf("PVC %s is %.0f%% full", key, used*100),
		Evidence: []Evidence{trusted("kubelet_volume_stats", "used/capacity = %.3f", used)},
	}
}

func pvcNearFull(ctx context.Context, e *Env) ([]Finding, error) {
	usage, err := e.query(ctx, queryPVCUsage)
	if err != nil {
		return nil, err
	}
	pvcs, classes, err := e.pvcIndex(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, s := range usage {
		key := pvcKey(s.Labels)
		p := pvcs[key]
		if s.Value < nearFullWarn {
			continue
		}
		if s.Value >= nearFullHigh && p != nil && autoscaleBlocker(p, classes[className(p)]) != "" {
			continue // reported as storage.pvc-full-no-autoscale
		}
		f := pvcUsageFinding(p, key, s.Value)
		if s.Value >= nearFullHigh {
			f.Severity = High
		}
		out = append(out, f)
	}
	return out, nil
}

func pvcFullNoAutoscale(ctx context.Context, e *Env) ([]Finding, error) {
	usage, err := e.query(ctx, queryPVCUsage)
	if err != nil {
		return nil, err
	}
	pvcs, classes, err := e.pvcIndex(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, s := range usage {
		key := pvcKey(s.Labels)
		p := pvcs[key]
		if s.Value < nearFullHigh || p == nil {
			continue
		}
		why := autoscaleBlocker(p, classes[className(p)])
		if why == "" {
			continue
		}
		f := pvcUsageFinding(p, key, s.Value)
		f.Evidence = append(f.Evidence, trusted("autoscale", "not eligible: %s", why))
		out = append(out, f)
	}
	return out, nil
}

// increaseBytes resolves resize.topolvm.io/increase ("10%" or "5Gi").
func increaseBytes(p *corev1.PersistentVolumeClaim, capacity float64) float64 {
	inc := p.Annotations[annotationIncrease]
	if inc == "" {
		inc = defaultIncrease
	}
	if strings.HasSuffix(inc, "%") {
		return capacity * parsePercent(inc, 0.1)
	}
	q, err := resource.ParseQuantity(inc)
	if err != nil {
		return capacity * 0.1
	}
	return q.AsApproximateFloat64()
}

func autoscaleCooldownRisk(ctx context.Context, e *Env) ([]Finding, error) {
	pvcs, classes, err := e.pvcIndex(ctx)
	if err != nil {
		return nil, err
	}
	// Only autoscaled EBS PVCs are subject to the cooldown.
	candidates := false
	for _, p := range pvcs {
		c := classes[className(p)]
		if c != nil && c.Provisioner == ebsProvisioner && autoscaleBlocker(p, c) == "" {
			candidates = true
		}
	}
	if !candidates {
		return nil, nil
	}
	growth, err := e.query(ctx, queryPVCGrowth)
	if err != nil {
		return nil, err
	}
	capacity, err := e.query(ctx, queryPVCCapacity)
	if err != nil {
		return nil, err
	}
	caps := byPVC(capacity)
	var out []Finding
	for _, s := range growth {
		key := pvcKey(s.Labels)
		p := pvcs[key]
		if p == nil {
			continue
		}
		c := classes[className(p)]
		if c == nil || c.Provisioner != ebsProvisioner || autoscaleBlocker(p, c) != "" {
			continue
		}
		perCooldown := s.Value * ebsCooldown.Seconds()
		step := increaseBytes(p, caps[key])
		if perCooldown <= step {
			continue
		}
		out = append(out, Finding{
			Resource: pvcRes(p),
			Message:  fmt.Sprintf("PVC %s grows %s per 6h, more than one resize step (%s)", key, gib(perCooldown), gib(step)),
			Evidence: []Evidence{trusted("deriv(kubelet_volume_stats_used_bytes[6h])", "%.0f bytes/s; capacity %s; increase %s", s.Value, gib(caps[key]), p.Annotations[annotationIncrease])},
		})
	}
	return out, nil
}

func expansionDisabled(ctx context.Context, e *Env) ([]Finding, error) {
	usage, err := e.query(ctx, queryPVCUsage)
	if err != nil {
		return nil, err
	}
	pvcs, classes, err := e.pvcIndex(ctx)
	if err != nil {
		return nil, err
	}
	full := map[string][]string{}
	for _, s := range usage {
		p := pvcs[pvcKey(s.Labels)]
		if p == nil || s.Value < nearFullWarn {
			continue
		}
		if c := classes[className(p)]; c != nil && !expandable(c) {
			full[c.Name] = append(full[c.Name], fmt.Sprintf("%s (%.0f%%)", pvcKey(s.Labels), s.Value*100))
		}
	}
	var out []Finding
	for _, name := range sortedKeys(full) {
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "storage.k8s.io/v1", Kind: "StorageClass", Name: name},
			Message:  fmt.Sprintf("StorageClass %s does not allow expansion; %d PVC(s) on it are more than 80%% full", name, len(full[name])),
			Evidence: []Evidence{trusted("PVCs", "%s", strings.Join(full[name], ", "))},
		})
	}
	return out, nil
}

// gib formats bytes in GiB.
func gib(b float64) string { return fmt.Sprintf("%.1fGiB", b/(1<<30)) }
