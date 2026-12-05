package doctor

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	storageAddon       = "storage"
	annotationDefault  = "storageclass.kubernetes.io/is-default-class"
	annotationLimit    = "resize.topolvm.io/storage_limit"
	ebsProvisioner     = "ebs.csi.aws.com"
	labelZone          = "topology.kubernetes.io/zone"
	pvcPendingWait     = 5 * time.Minute
	pvReleasedWait     = 24 * time.Hour
	terminatingWait    = 10 * time.Minute
	attachmentWait     = 10 * time.Minute
)

// Thresholds of the storage rules: spec 230 §4.3.
func storageRules() []Rule {
	return []Rule{
		{
			ID: "storage.pvc-pending", Severity: High, Addon: storageAddon,
			Summary:     "A PersistentVolumeClaim has been Pending for more than 5 minutes.",
			Remediation: "Read the PVC events: a missing StorageClass or provisioner, a ResourceQuota, or a zone without capacity. WaitForFirstConsumer classes bind only once a pod uses the PVC.",
			Run:         pvcPending,
		},
		{
			ID: "storage.volume-node-affinity-conflict", Severity: High, Addon: storageAddon,
			Summary:     "A pod cannot be scheduled because its volume is in another zone than the nodes it may run on.",
			Remediation: "Run the pod in the volume's zone (node selectors, topology spread), or move the data: zonal volumes (EBS) cannot be attached across zones. Use WaitForFirstConsumer classes for new volumes.",
			Run:         volumeNodeAffinityConflict,
		},
		{
			ID: "storage.pv-released-orphan", Severity: Low, Addon: storageAddon,
			Summary:     "A PersistentVolume has been Released for more than 24 hours: its data is kept, and still billed, but no claim uses it.",
			Remediation: "Verify the data is not needed (or back it up), then delete the PV and, with reclaim policy Retain, the cloud volume. KAIO never deletes volumes.",
			Run:         pvReleasedOrphan,
		},
		{
			ID: "storage.pvc-stuck-terminating", Severity: Medium, Addon: storageAddon,
			Summary:     "A PersistentVolumeClaim has been terminating for more than 10 minutes.",
			Remediation: "The kubernetes.io/pvc-protection finalizer keeps a PVC while a pod uses it: delete or move the listed pods. Do not remove the finalizer by hand while a pod mounts the volume.",
			Run:         pvcStuckTerminating,
		},
		{
			ID: "storage.volumeattachment-stuck", Severity: High, Addon: storageAddon,
			Summary:     "A VolumeAttachment has not attached or detached for more than 10 minutes.",
			Remediation: "Read the attach/detach error; check the CSI controller pods and the cloud volume state (e.g. still attached to a terminated instance).",
			Run:         volumeAttachmentStuck,
		},
		{
			ID: "storage.default-class-missing", Severity: Medium, Addon: storageAddon,
			Summary:     "No StorageClass is marked default; PVCs without storageClassName stay Pending.",
			Remediation: "Mark one class default: with KAIO, set default: true on one of spec.addons.storage.classes.",
			Run:         defaultClass(false),
		},
		{
			ID: "storage.default-class-multiple", Severity: Medium, Addon: storageAddon,
			Summary:     "More than one StorageClass is marked default; which one new PVCs get is not obvious.",
			Remediation: "Keep one default class: remove the storageclass.kubernetes.io/is-default-class annotation from the others (KAIO changes only its own classes).",
			Run:         defaultClass(true),
		},
		{
			ID: "storage.reclaim-delete-production", Severity: Medium, Addon: storageAddon,
			Summary:     "In the production profile, a StorageClass with bound claims deletes volumes when their claims are deleted.",
			Remediation: "Use reclaimPolicy: Retain for production data (KAIO's production default) and keep backups; existing PVs can be patched to Retain.",
			Run:         reclaimDeleteProduction,
		},
		{
			ID: "storage.ebs-unencrypted", Severity: High, Addon: storageAddon,
			Summary:     "An EBS StorageClass provisions unencrypted volumes.",
			Remediation: "Set parameters.encrypted: \"true\" (and a kmsKeyId if required); existing volumes must be migrated with a snapshot copy.",
			Run:         ebsUnencrypted,
		},
		{
			ID: "storage.csi-driver-unhealthy", Severity: High, Addon: storageAddon,
			Summary:     "CSI controller or node plugin pods are not ready, so volumes cannot be provisioned, attached or mounted.",
			Remediation: "Check the CSI pods (kubectl describe); node plugins missing on a node block every pod with volumes there.",
			Run:         csiDriverUnhealthy,
		},
		{
			ID: "storage.autoscale-at-limit", Severity: Medium, Addon: storageAddon,
			Summary:     "A PVC has reached its autoscale storage limit; it is not resized further.",
			Remediation: "Raise resize.topolvm.io/storage_limit (up to the platform maxSize), clean up data, or move to a larger volume.",
			Run:         autoscaleAtLimit,
		},
	}
}

func pvcRes(p *corev1.PersistentVolumeClaim) *Resource {
	return &Resource{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: p.Namespace, Name: p.Name}
}

func pvcPending(ctx context.Context, e *Env) ([]Finding, error) {
	pvcs, err := ListAs[corev1.PersistentVolumeClaim](ctx, e, "v1", "PersistentVolumeClaim")
	if err != nil {
		return nil, err
	}
	classes, err := ListAs[storagev1.StorageClass](ctx, e, "storage.k8s.io/v1", "StorageClass")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range pvcs {
		p := &pvcs[i]
		if p.Status.Phase != corev1.ClaimPending || p.DeletionTimestamp != nil || e.age(p.CreationTimestamp.Time) < pvcPendingWait {
			continue
		}
		f := Finding{Resource: pvcRes(p), Message: fmt.Sprintf("PVC %s/%s has been Pending for %s", p.Namespace, p.Name, days(e.age(p.CreationTimestamp.Time)))}
		switch class := p.Spec.StorageClassName; {
		case class == nil:
			f.Evidence = append(f.Evidence, trusted("spec.storageClassName", "not set: the default class applies"))
		case !slices.ContainsFunc(classes, func(c storagev1.StorageClass) bool { return c.Name == *class }) && *class != "":
			f.Evidence = append(f.Evidence, trusted("spec.storageClassName", "StorageClass %s does not exist", *class))
		default:
			f.Evidence = append(f.Evidence, trusted("spec.storageClassName", "%s", *class))
		}
		evs, err := e.eventsFor(ctx, "PersistentVolumeClaim", p.Namespace, p.Name)
		if err != nil {
			return nil, err
		}
		for _, ev := range evs[:min(len(evs), 2)] {
			f.Evidence = append(f.Evidence, untrusted("event "+ev.Reason, ev.Message))
		}
		out = append(out, f)
	}
	return out, nil
}

func volumeNodeAffinityConflict(ctx context.Context, e *Env) ([]Finding, error) {
	pods, err := ListAs[corev1.Pod](ctx, e, "v1", "Pod")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, p := range pods {
		if p.Status.Phase != corev1.PodPending {
			continue
		}
		var msg string
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && volumeAffinityConflict(c.Message) {
				msg = c.Message
			}
		}
		if msg == "" {
			continue
		}
		f := Finding{
			Resource: &Resource{APIVersion: "v1", Kind: "Pod", Namespace: p.Namespace, Name: p.Name},
			Message:  fmt.Sprintf("pod %s/%s cannot be scheduled: its volumes are in another zone", p.Namespace, p.Name),
			Evidence: []Evidence{untrusted("condition PodScheduled=False", msg)},
		}
		zones, err := e.volumeZones(ctx, p)
		if err != nil {
			return nil, err
		}
		if len(zones) > 0 {
			f.Evidence = append(f.Evidence, trusted("PersistentVolume nodeAffinity", "%s", strings.Join(zones, "\n")))
		}
		nodeZones, err := e.nodeZones(ctx)
		if err != nil {
			return nil, err
		}
		if len(nodeZones) > 0 {
			f.Evidence = append(f.Evidence, trusted("node zones", "%s", strings.Join(nodeZones, ", ")))
		}
		out = append(out, f)
	}
	return out, nil
}

// volumeZones returns "<pvc> -> <pv>: <zones>" for the pod's claims whose
// PVs are pinned to zones.
func (e *Env) volumeZones(ctx context.Context, p corev1.Pod) ([]string, error) {
	pvcs, err := ListAs[corev1.PersistentVolumeClaim](ctx, e, "v1", "PersistentVolumeClaim")
	if err != nil {
		return nil, err
	}
	pvs, err := ListAs[corev1.PersistentVolume](ctx, e, "v1", "PersistentVolume")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, v := range p.Spec.Volumes {
		if v.PersistentVolumeClaim == nil {
			continue
		}
		i := slices.IndexFunc(pvcs, func(c corev1.PersistentVolumeClaim) bool {
			return c.Namespace == p.Namespace && c.Name == v.PersistentVolumeClaim.ClaimName
		})
		if i < 0 || pvcs[i].Spec.VolumeName == "" {
			continue
		}
		j := slices.IndexFunc(pvs, func(pv corev1.PersistentVolume) bool { return pv.Name == pvcs[i].Spec.VolumeName })
		if j < 0 || pvs[j].Spec.NodeAffinity == nil || pvs[j].Spec.NodeAffinity.Required == nil {
			continue
		}
		var zones []string
		for _, t := range pvs[j].Spec.NodeAffinity.Required.NodeSelectorTerms {
			for _, m := range t.MatchExpressions {
				if strings.HasSuffix(m.Key, "/zone") || strings.HasSuffix(m.Key, "zone") {
					zones = append(zones, m.Values...)
				}
			}
		}
		if len(zones) > 0 {
			out = append(out, fmt.Sprintf("%s -> %s: %s", pvcs[i].Name, pvs[j].Name, strings.Join(zones, ", ")))
		}
	}
	return out, nil
}

func (e *Env) nodeZones(ctx context.Context) ([]string, error) {
	nodes, err := ListAs[corev1.Node](ctx, e, "v1", "Node")
	if err != nil {
		return nil, err
	}
	var zones []string
	for _, n := range nodes {
		if z := n.Labels[labelZone]; z != "" && !slices.Contains(zones, z) {
			zones = append(zones, z)
		}
	}
	slices.Sort(zones)
	return zones, nil
}

func pvReleasedOrphan(ctx context.Context, e *Env) ([]Finding, error) {
	pvs, err := ListAs[corev1.PersistentVolume](ctx, e, "v1", "PersistentVolume")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, pv := range pvs {
		if pv.Status.Phase != corev1.VolumeReleased {
			continue
		}
		since := pv.CreationTimestamp.Time
		if t := pv.Status.LastPhaseTransitionTime; t != nil {
			since = t.Time
		}
		if e.age(since) < pvReleasedWait {
			continue
		}
		size := pv.Spec.Capacity[corev1.ResourceStorage]
		f := Finding{
			Resource: &Resource{APIVersion: "v1", Kind: "PersistentVolume", Name: pv.Name},
			Message:  fmt.Sprintf("PersistentVolume %s (%s) has been Released for %s", pv.Name, size.String(), days(e.age(since))),
			Evidence: []Evidence{trusted("status", "phase Released since %s, reclaimPolicy %s, class %s", since.UTC().Format(time.RFC3339), pv.Spec.PersistentVolumeReclaimPolicy, pv.Spec.StorageClassName)},
		}
		if ref := pv.Spec.ClaimRef; ref != nil {
			f.Evidence = append(f.Evidence, trusted("spec.claimRef", "was bound to %s/%s", ref.Namespace, ref.Name))
		}
		// With pricing, the cost of keeping it (spec 230 §4.5).
		if r := e.rightsizing(); r != nil {
			c, err := e.class(ctx, pv.Spec.StorageClassName)
			if err != nil {
				return nil, err
			}
			if price, ok := pricePerGiB(r, volumeType(c)); ok {
				f.Evidence = append(f.Evidence, trusted("monthly cost", "%s", money(r, size.AsApproximateFloat64()/gibBytes*price)))
			}
		}
		out = append(out, f)
	}
	return out, nil
}

func pvcStuckTerminating(ctx context.Context, e *Env) ([]Finding, error) {
	pvcs, err := ListAs[corev1.PersistentVolumeClaim](ctx, e, "v1", "PersistentVolumeClaim")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range pvcs {
		p := &pvcs[i]
		if p.DeletionTimestamp == nil || e.age(p.DeletionTimestamp.Time) < terminatingWait {
			continue
		}
		f := Finding{
			Resource: pvcRes(p),
			Message:  fmt.Sprintf("PVC %s/%s has been terminating for %s", p.Namespace, p.Name, days(e.age(p.DeletionTimestamp.Time))),
			Evidence: []Evidence{trusted("metadata.finalizers", "%s", strings.Join(p.Finalizers, ", "))},
		}
		pods, err := ListAs[corev1.Pod](ctx, e, "v1", "Pod")
		if err != nil {
			return nil, err
		}
		var users []string
		for _, pod := range pods {
			if pod.Namespace != p.Namespace || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
				continue
			}
			for _, v := range pod.Spec.Volumes {
				if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == p.Name {
					users = append(users, pod.Name)
				}
			}
		}
		if len(users) > 0 {
			f.Evidence = append(f.Evidence, trusted("pods using it", "%s", strings.Join(users, ", ")))
		}
		out = append(out, f)
	}
	return out, nil
}

func volumeAttachmentStuck(ctx context.Context, e *Env) ([]Finding, error) {
	vas, err := ListAs[storagev1.VolumeAttachment](ctx, e, "storage.k8s.io/v1", "VolumeAttachment")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, va := range vas {
		pv := ""
		if va.Spec.Source.PersistentVolumeName != nil {
			pv = *va.Spec.Source.PersistentVolumeName
		}
		res := &Resource{APIVersion: "storage.k8s.io/v1", Kind: "VolumeAttachment", Name: va.Name}
		switch {
		case va.DeletionTimestamp != nil && e.age(va.DeletionTimestamp.Time) >= attachmentWait:
			f := Finding{Resource: res, Message: fmt.Sprintf("volume %s has not detached from node %s for %s", pv, va.Spec.NodeName, days(e.age(va.DeletionTimestamp.Time)))}
			if de := va.Status.DetachError; de != nil {
				f.Evidence = append(f.Evidence, untrusted("status.detachError", de.Message))
			} else {
				f.Evidence = append(f.Evidence, trusted("metadata.deletionTimestamp", "%s", va.DeletionTimestamp.UTC().Format(time.RFC3339)))
			}
			out = append(out, f)
		case va.DeletionTimestamp == nil && !va.Status.Attached && e.age(va.CreationTimestamp.Time) >= attachmentWait:
			f := Finding{Resource: res, Message: fmt.Sprintf("volume %s has not attached to node %s for %s", pv, va.Spec.NodeName, days(e.age(va.CreationTimestamp.Time)))}
			if ae := va.Status.AttachError; ae != nil {
				f.Evidence = append(f.Evidence, untrusted("status.attachError", ae.Message))
			} else {
				f.Evidence = append(f.Evidence, trusted("status.attached", "false, attacher %s", va.Spec.Attacher))
			}
			out = append(out, f)
		}
	}
	return out, nil
}

func defaultClass(multiple bool) func(context.Context, *Env) ([]Finding, error) {
	return func(ctx context.Context, e *Env) ([]Finding, error) {
		classes, err := ListAs[storagev1.StorageClass](ctx, e, "storage.k8s.io/v1", "StorageClass")
		if err != nil {
			return nil, err
		}
		var defaults []string
		for _, c := range classes {
			if c.Annotations[annotationDefault] == "true" {
				owner := "foreign"
				if c.Labels[labelPlatform] != "" {
					owner = "KAIO"
				}
				defaults = append(defaults, c.Name+" ("+owner+")")
			}
		}
		switch {
		case multiple && len(defaults) > 1:
			return []Finding{{
				Message:  fmt.Sprintf("%d StorageClasses are marked default", len(defaults)),
				Evidence: []Evidence{trusted("annotation "+annotationDefault, "%s", strings.Join(defaults, ", "))},
			}}, nil
		case !multiple && len(defaults) == 0 && len(classes) > 0:
			return []Finding{{
				Message:  "no StorageClass is marked default",
				Evidence: []Evidence{trusted("StorageClasses", "%d classes, none annotated %s=true", len(classes), annotationDefault)},
			}}, nil
		}
		return nil, nil
	}
}

func reclaimDeleteProduction(ctx context.Context, e *Env) ([]Finding, error) {
	if !e.Production() {
		return nil, nil
	}
	classes, err := ListAs[storagev1.StorageClass](ctx, e, "storage.k8s.io/v1", "StorageClass")
	if err != nil {
		return nil, err
	}
	pvcs, err := ListAs[corev1.PersistentVolumeClaim](ctx, e, "v1", "PersistentVolumeClaim")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, c := range classes {
		if c.ReclaimPolicy != nil && *c.ReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
			continue
		}
		n := 0
		for _, p := range pvcs {
			if p.Spec.StorageClassName != nil && *p.Spec.StorageClassName == c.Name && p.Status.Phase == corev1.ClaimBound {
				n++
			}
		}
		if n == 0 {
			continue
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "storage.k8s.io/v1", Kind: "StorageClass", Name: c.Name},
			Message:  fmt.Sprintf("StorageClass %s deletes volumes with their claims; %d bound PVC(s) use it", c.Name, n),
			Evidence: []Evidence{trusted("reclaimPolicy", "Delete")},
		})
	}
	return out, nil
}

func ebsUnencrypted(ctx context.Context, e *Env) ([]Finding, error) {
	classes, err := ListAs[storagev1.StorageClass](ctx, e, "storage.k8s.io/v1", "StorageClass")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, c := range classes {
		if c.Provisioner != ebsProvisioner || strings.EqualFold(c.Parameters["encrypted"], "true") {
			continue
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "storage.k8s.io/v1", Kind: "StorageClass", Name: c.Name},
			Message:  fmt.Sprintf("EBS StorageClass %s provisions unencrypted volumes", c.Name),
			Evidence: []Evidence{trusted("parameters.encrypted", "%q", c.Parameters["encrypted"])},
		})
	}
	return out, nil
}

// CSI sidecar images identify CSI workloads whatever the driver.
const (
	csiNodeSidecar       = "csi-node-driver-registrar"
	csiControllerSidecar = "csi-provisioner"
)

func csiDriverUnhealthy(ctx context.Context, e *Env) ([]Finding, error) {
	ws, err := e.workloads(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, w := range ws {
		node := usesImageContaining(w.spec, csiNodeSidecar)
		controller := usesImageContaining(w.spec, csiControllerSidecar)
		if !node && !controller {
			continue
		}
		ready, want := w.ready, w.want
		if ready >= want {
			continue
		}
		role := "controller"
		if node {
			role = "node plugin"
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "apps/v1", Kind: w.kind, Namespace: w.namespace, Name: w.name},
			Message:  fmt.Sprintf("CSI %s %s/%s has %d of %d pods ready", role, w.namespace, w.name, ready, want),
			Evidence: []Evidence{trusted("status", "ready %d, desired %d", ready, want)},
		})
	}
	return out, nil
}

func usesImageContaining(spec corev1.PodSpec, s string) bool {
	for _, c := range slices.Concat(spec.InitContainers, spec.Containers) {
		if strings.Contains(c.Image, s) {
			return true
		}
	}
	return false
}

func autoscaleAtLimit(ctx context.Context, e *Env) ([]Finding, error) {
	pvcs, err := ListAs[corev1.PersistentVolumeClaim](ctx, e, "v1", "PersistentVolumeClaim")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range pvcs {
		p := &pvcs[i]
		l, ok := p.Annotations[annotationLimit]
		if !ok {
			continue
		}
		limit, err := resource.ParseQuantity(l)
		if err != nil {
			continue
		}
		size := p.Spec.Resources.Requests[corev1.ResourceStorage]
		if c, ok := p.Status.Capacity[corev1.ResourceStorage]; ok && c.Cmp(size) > 0 {
			size = c
		}
		if size.Cmp(limit) < 0 {
			continue
		}
		out = append(out, Finding{
			Resource: pvcRes(p),
			Message:  fmt.Sprintf("PVC %s/%s is at its autoscale limit (%s)", p.Namespace, p.Name, limit.String()),
			Evidence: []Evidence{trusted("size", "%s, limit %s (%s)", size.String(), limit.String(), annotationLimit)},
		})
	}
	return out, nil
}

// class returns a StorageClass by name, or nil.
func (e *Env) class(ctx context.Context, name string) (*storagev1.StorageClass, error) {
	_, classes, err := e.pvcIndex(ctx)
	if err != nil {
		return nil, err
	}
	return classes[name], nil
}

// volumeAffinityTexts are the scheduler's reasons for a volume in a zone
// the pod cannot run in: VolumeBinding before and since Kubernetes 1.3x,
// and VolumeZone.
var volumeAffinityTexts = []string{
	"volume node affinity conflict",
	"didn't match PersistentVolume's node affinity",
	"had no available volume zone",
}

func volumeAffinityConflict(msg string) bool {
	return slices.ContainsFunc(volumeAffinityTexts, func(t string) bool { return strings.Contains(msg, t) })
}
