package doctor

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/prom"
)

// Rightsizing defaults (spec 230 §4.5).
const (
	defaultWindow      = 14 * 24 * time.Hour
	defaultLowUsage    = 0.30
	defaultHeadroom    = 0.50
	minCoverage        = 0.80
	annotationRightsz  = "kaio.io/rightsizing"
	gp3BaselineIOPS    = 3000
	gp3BaselineMiBps   = 125
	gibBytes           = float64(1 << 30)
	ebsMinGiB          = 1
	rightsizingRunbook = "kaio://knowledge/runbooks/storage-migrate-smaller-volume"
)

func costRules() []Rule {
	return []Rule{
		{
			ID: "cost.pvc-oversized", Severity: Low, Addon: storageAddon,
			Summary:     "A PVC's maximum usage over the rightsizing window stays below lowUsage of its size.",
			Remediation: "Volumes cannot shrink in place: move the data to a smaller PVC of the recommended size (" + rightsizingRunbook + ").",
			Run:         pvcOversized,
		},
		{
			ID: "cost.ebs-gp2-to-gp3", Severity: Low, Addon: storageAddon,
			Summary:     "EBS volumes use gp2; gp3 has the same baseline performance at a lower price.",
			Remediation: "Switch the class to type gp3 and modify existing volumes to gp3 online (no data move): kaio://knowledge/runbooks/ebs-change-type-online.",
			Run:         ebsGP2ToGP3,
		},
		{
			ID: "cost.ebs-gp3-overprovisioned", Severity: Low, Addon: storageAddon,
			Summary:     "gp3 volumes are provisioned above the baseline IOPS/throughput while their p99 usage stays below the baseline.",
			Remediation: "Lower iops/throughput on the class and modify the volumes online (no data move): kaio://knowledge/runbooks/ebs-change-type-online.",
			Run:         ebsGP3Overprovisioned,
		},
	}
}

// rightsizing returns the rightsizing settings, or nil when disabled.
func (e *Env) rightsizing() *v1alpha1.RightsizingSpec {
	if e.Config == nil || e.Config.Spec.Addons.Storage == nil {
		return nil
	}
	r := e.Config.Spec.Addons.Storage.Rightsizing
	if r == nil || r.Enabled == nil || !*r.Enabled {
		return nil
	}
	return r
}

// volumeType is the pricing key of a class: the EBS type parameter, else
// the class name.
func volumeType(c *storagev1.StorageClass) string {
	if c == nil {
		return ""
	}
	if t := c.Parameters["type"]; t != "" {
		return t
	}
	if c.Provisioner == ebsProvisioner {
		return "gp3" // the EBS CSI driver's default type
	}
	return c.Name
}

// pricePerGiB returns the user-supplied monthly price per GiB of a type.
func pricePerGiB(r *v1alpha1.RightsizingSpec, typ string) (float64, bool) {
	if r == nil || r.Pricing == nil {
		return 0, false
	}
	return parseDecimal(r.Pricing.PerGiBMonth[typ])
}

func money(r *v1alpha1.RightsizingSpec, v float64) string {
	cur := "USD"
	if r.Pricing != nil && r.Pricing.Currency != "" {
		cur = r.Pricing.Currency
	}
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', 2, 64) + " " + cur + "/month"
}

// minSavingsOK reports whether savings reach minSavings (always true
// without pricing: sizes only, spec 230 AC14).
func minSavingsOK(r *v1alpha1.RightsizingSpec, savings float64, priced bool) bool {
	floor, ok := parseDecimal(r.MinSavings)
	return !priced || !ok || savings >= floor
}

func pvcOversized(ctx context.Context, e *Env) ([]Finding, error) {
	r := e.rightsizing()
	if r == nil {
		return nil, nil
	}
	window := parseWindow(r.Window, defaultWindow)
	low := parsePercent(r.LowUsage, defaultLowUsage)
	headroom := parsePercent(r.Headroom, defaultHeadroom)
	w := promDuration(window)
	maxUsed, err := e.query(ctx, `max by (namespace, persistentvolumeclaim) (max_over_time(kubelet_volume_stats_used_bytes[`+w+`]))`)
	if err != nil {
		return nil, err
	}
	coverage, err := e.query(ctx, `max by (namespace, persistentvolumeclaim) (count_over_time(kubelet_volume_stats_used_bytes[`+w+`:1h]))`)
	if err != nil {
		return nil, err
	}
	cov := byPVC(coverage)
	expected := window.Hours()
	pvcs, classes, err := e.pvcIndex(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, s := range maxUsed {
		key := pvcKey(s.Labels)
		p := pvcs[key]
		if p == nil || p.Annotations[annotationRightsz] == "ignore" || e.age(p.CreationTimestamp.Time) < window {
			continue
		}
		if cov[key] < minCoverage*expected {
			continue // incomplete metrics: no guessing (AC13)
		}
		capQ, ok := p.Status.Capacity[corev1.ResourceStorage]
		if !ok {
			capQ = p.Spec.Resources.Requests[corev1.ResourceStorage]
		}
		capacity := capQ.AsApproximateFloat64()
		if capacity <= 0 || s.Value >= low*capacity {
			continue
		}
		recGiB := math.Max(ebsMinGiB, math.Ceil(s.Value*(1+headroom)/gibBytes))
		capGiB := capacity / gibBytes
		if recGiB >= capGiB {
			continue
		}
		f := Finding{
			Resource: pvcRes(p),
			Message:  fmt.Sprintf("PVC %s uses at most %.0f%% of %s over %s; recommended size %dGi", key, s.Value/capacity*100, capQ.String(), promDuration(window), int(recGiB)),
			Evidence: []Evidence{trusted("max_over_time(kubelet_volume_stats_used_bytes)", "max used %s of %s; %.0f%% of hourly samples present", gib(s.Value), gib(capacity), cov[key]/expected*100)},
		}
		typ := volumeType(classes[className(p)])
		price, priced := pricePerGiB(r, typ)
		savings := (capGiB - recGiB) * price
		if !minSavingsOK(r, savings, priced) {
			continue
		}
		if priced {
			f.Evidence = append(f.Evidence, trusted("estimated savings", "%s (%s at %g per GiB-month)", money(r, savings), typ, price))
		}
		out = append(out, f)
	}
	return out, nil
}

// ebsVolumes returns the bound EBS PVs with their classes.
func (e *Env) ebsVolumes(ctx context.Context) ([]corev1.PersistentVolume, map[string]*storagev1.StorageClass, error) {
	pvs, err := ListAs[corev1.PersistentVolume](ctx, e, "v1", "PersistentVolume")
	if err != nil {
		return nil, nil, err
	}
	_, classes, err := e.pvcIndex(ctx)
	if err != nil {
		return nil, nil, err
	}
	var out []corev1.PersistentVolume
	for _, pv := range pvs {
		if pv.Spec.CSI != nil && pv.Spec.CSI.Driver == ebsProvisioner && pv.Status.Phase == corev1.VolumeBound {
			out = append(out, pv)
		}
	}
	return out, classes, nil
}

func ebsGP2ToGP3(ctx context.Context, e *Env) ([]Finding, error) {
	r := e.rightsizing()
	if r == nil {
		return nil, nil
	}
	pvs, classes, err := e.ebsVolumes(ctx)
	if err != nil {
		return nil, err
	}
	type agg struct {
		n   int
		gib float64
	}
	byClass := map[string]*agg{}
	for _, pv := range pvs {
		if volumeType(classes[pv.Spec.StorageClassName]) != "gp2" {
			continue
		}
		a := byClass[pv.Spec.StorageClassName]
		if a == nil {
			a = &agg{}
			byClass[pv.Spec.StorageClassName] = a
		}
		q := pv.Spec.Capacity[corev1.ResourceStorage]
		a.n++
		a.gib += q.AsApproximateFloat64() / gibBytes
	}
	var out []Finding
	for _, name := range sortedKeys(byClass) {
		a := byClass[name]
		f := Finding{
			Resource: &Resource{APIVersion: "storage.k8s.io/v1", Kind: "StorageClass", Name: name},
			Message:  fmt.Sprintf("%d gp2 volume(s) (%.0fGiB) of class %s can move to gp3 online", a.n, a.gib, name),
			Evidence: []Evidence{trusted("parameters.type", "gp2")},
		}
		gp2, ok2 := pricePerGiB(r, "gp2")
		gp3, ok3 := pricePerGiB(r, "gp3")
		priced := ok2 && ok3
		savings := a.gib * (gp2 - gp3)
		if !minSavingsOK(r, savings, priced) {
			continue
		}
		if priced {
			f.Evidence = append(f.Evidence, trusted("estimated savings", "%s", money(r, savings)))
		}
		out = append(out, f)
	}
	return out, nil
}

func ebsGP3Overprovisioned(ctx context.Context, e *Env) ([]Finding, error) {
	r := e.rightsizing()
	if r == nil {
		return nil, nil
	}
	pvs, classes, err := e.ebsVolumes(ctx)
	if err != nil {
		return nil, err
	}
	window := parseWindow(r.Window, defaultWindow)
	type over struct {
		pv               corev1.PersistentVolume
		iops, throughput float64
	}
	var candidates []over
	for _, pv := range pvs {
		c := classes[pv.Spec.StorageClassName]
		if volumeType(c) != "gp3" || e.age(pv.CreationTimestamp.Time) < window {
			continue
		}
		iops, _ := strconv.ParseFloat(c.Parameters["iops"], 64)
		tput, _ := strconv.ParseFloat(c.Parameters["throughput"], 64)
		if iops > gp3BaselineIOPS || tput > gp3BaselineMiBps {
			candidates = append(candidates, over{pv, iops, tput})
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	// EBS CSI node metrics (NVMe statistics), per volume_id.
	w := promDuration(window)
	p99IOPS, err := e.query(ctx, `quantile_over_time(0.99, (sum by (volume_id) (rate(aws_ebs_csi_read_ops_total[5m]) + rate(aws_ebs_csi_write_ops_total[5m])))[`+w+`:5m])`)
	if err != nil {
		return nil, err
	}
	p99Bytes, err := e.query(ctx, `quantile_over_time(0.99, (sum by (volume_id) (rate(aws_ebs_csi_read_bytes_total[5m]) + rate(aws_ebs_csi_write_bytes_total[5m])))[`+w+`:5m])`)
	if err != nil {
		return nil, err
	}
	coverage, err := e.query(ctx, `count_over_time((sum by (volume_id) (rate(aws_ebs_csi_read_ops_total[5m])))[`+w+`:1h])`)
	if err != nil {
		return nil, err
	}
	byVol := func(ss []prom.Sample) map[string]float64 {
		m := map[string]float64{}
		for _, s := range ss {
			m[s.Labels["volume_id"]] = s.Value
		}
		return m
	}
	iopsBy, bytesBy, covBy := byVol(p99IOPS), byVol(p99Bytes), byVol(coverage)
	var out []Finding
	for _, c := range candidates {
		id := c.pv.Spec.CSI.VolumeHandle
		if covBy[id] < minCoverage*window.Hours() {
			continue
		}
		pIOPS, pMiBps := iopsBy[id], bytesBy[id]/(1<<20)
		if pIOPS >= gp3BaselineIOPS || pMiBps >= gp3BaselineMiBps {
			continue
		}
		var changes []string
		var savings float64
		priced := r.Pricing != nil
		if c.iops > gp3BaselineIOPS {
			changes = append(changes, fmt.Sprintf("iops %.0f -> %d", c.iops, gp3BaselineIOPS))
			p, ok := parseDecimal(pricing(r).GP3IOPSPerMonth)
			priced = priced && ok
			savings += (c.iops - gp3BaselineIOPS) * p
		}
		if c.throughput > gp3BaselineMiBps {
			changes = append(changes, fmt.Sprintf("throughput %.0f -> %d MiB/s", c.throughput, gp3BaselineMiBps))
			p, ok := parseDecimal(pricing(r).GP3ThroughputMiBpsPerMonth)
			priced = priced && ok
			savings += (c.throughput - gp3BaselineMiBps) * p
		}
		if !minSavingsOK(r, savings, priced) {
			continue
		}
		f := Finding{
			Resource: &Resource{APIVersion: "v1", Kind: "PersistentVolume", Name: c.pv.Name},
			Message:  fmt.Sprintf("gp3 volume %s is provisioned above baseline: %s", c.pv.Name, strings.Join(changes, ", ")),
			Evidence: []Evidence{trusted("p99 over "+w, "%.0f IOPS, %.1f MiB/s (baseline %d IOPS, %d MiB/s)", pIOPS, pMiBps, gp3BaselineIOPS, gp3BaselineMiBps)},
		}
		if priced {
			f.Evidence = append(f.Evidence, trusted("estimated savings", "%s", money(r, savings)))
		}
		out = append(out, f)
	}
	return out, nil
}

func pricing(r *v1alpha1.RightsizingSpec) v1alpha1.PricingSpec {
	if r.Pricing == nil {
		return v1alpha1.PricingSpec{}
	}
	return *r.Pricing
}
