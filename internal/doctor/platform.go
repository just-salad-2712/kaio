package doctor

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"

	"github.com/just-salad-2712/kaio/internal/compat"
)

const (
	// ingressNginxController is the controller name of the retired
	// community ingress-nginx; vendor NGINX controllers use other names.
	ingressNginxController = "k8s.io/ingress-nginx"
	ingressNginxImage      = "registry.k8s.io/ingress-nginx/"
	labelPlatform          = "kaio.io/platform"
)

func platformRules() []Rule {
	return []Rule{
		{
			ID: "platform.version-incompatible", Severity: High,
			Summary:     "The cluster's Kubernetes version is outside the range KAIO (or an installed addon version) supports.",
			Remediation: "Upgrade the cluster or the addon (kaio plan shows supported versions); see the compatibility matrix with `kaio mirror list`.",
			Run:         versionIncompatible,
		},
		{
			ID: "platform.image-not-pinned", Severity: Medium,
			Summary:     "A workload KAIO installed (labelled kaio.io/platform) has an image without a digest.",
			Remediation: "Run kaio apply: KAIO pins every image by digest; an unpinned image means the workload was changed outside KAIO.",
			Run:         imageNotPinned,
		},
		{
			ID: "platform.control-plane-cert-expiring", Severity: Medium,
			Summary:     "The API server's serving certificate expires in less than 30 days (high: less than 7 days) on a self-hosted control plane.",
			Remediation: "Renew the control-plane certificates on every control-plane node (kubeadm: `kubeadm certs renew all`, then restart the static pods): kaio://knowledge/runbooks/kubeadm-certs-renew. KAIO cannot renew them: it needs node access.",
			Run:         controlPlaneCertExpiring,
		},
		{
			ID: "platform.addon-drift", Severity: Medium,
			Summary:     "The cluster no longer matches the last kaio apply: a wiring object is missing, or an addon's workloads run a chart version other than the installed one.",
			Remediation: "Run `kaio plan` to see the difference, then `kaio apply` to restore the recorded state. Changes made with helm or kubectl outside KAIO are overwritten.",
			Run:         addonDrift,
		},
		{
			ID: "platform.ingress-nginx-retired", Severity: High,
			Summary:     "The community ingress-nginx controller runs; it was retired in March 2026 and gets no security fixes.",
			Remediation: "Migrate to a Gateway API implementation; follow the runbook kaio://knowledge/runbooks/ingress-nginx-to-gateway-api.",
			Run:         ingressNginxRetired,
		},
	}
}

func versionIncompatible(_ context.Context, e *Env) ([]Finding, error) {
	if e.KubeVersion == "" {
		return nil, nil
	}
	m := compat.Default()
	var out []Finding
	if !m.Kubernetes.Contains(e.KubeVersion) {
		out = append(out, Finding{
			Message:  fmt.Sprintf("Kubernetes %s is outside the range KAIO supports (%s)", e.KubeVersion, m.Kubernetes),
			Evidence: []Evidence{trusted("server version", "%s", e.KubeVersion)},
		})
	}
	for _, name := range slices.Sorted(maps.Keys(e.Installed)) {
		v := e.Installed[name]
		entry, ok := m.Lookup(name, v)
		if !ok {
			continue
		}
		if r := m.KubernetesRange(entry); !r.Contains(e.KubeVersion) && r != m.Kubernetes {
			out = append(out, Finding{
				Addon:    name,
				Message:  fmt.Sprintf("%s %s supports Kubernetes %s, the cluster runs %s", name, v, r, e.KubeVersion),
				Evidence: []Evidence{trusted("compatibility matrix", "%s %s: kubernetes %s", name, v, r)},
			})
		}
	}
	return out, nil
}

// workload is a pod template owner, for rules that check what KAIO
// deploys (pods are not labelled by KAIO; their workloads are).
type workload struct {
	kind, namespace, name string
	labels                map[string]string
	spec                  corev1.PodSpec
	// ready and want are the ready and desired pod counts.
	ready, want int32
	annotations map[string]string
}

func (e *Env) workloads(ctx context.Context) ([]workload, error) {
	var out []workload
	deps, err := ListAs[appsv1.Deployment](ctx, e, "apps/v1", "Deployment")
	if err != nil {
		return nil, err
	}
	for _, d := range deps {
		out = append(out, workload{"Deployment", d.Namespace, d.Name, d.Labels, d.Spec.Template.Spec, d.Status.ReadyReplicas, replicas(d.Spec.Replicas), d.Annotations})
	}
	dss, err := ListAs[appsv1.DaemonSet](ctx, e, "apps/v1", "DaemonSet")
	if err != nil {
		return nil, err
	}
	for _, d := range dss {
		out = append(out, workload{"DaemonSet", d.Namespace, d.Name, d.Labels, d.Spec.Template.Spec, d.Status.NumberReady, d.Status.DesiredNumberScheduled, d.Annotations})
	}
	sts, err := ListAs[appsv1.StatefulSet](ctx, e, "apps/v1", "StatefulSet")
	if err != nil {
		return nil, err
	}
	for _, s := range sts {
		out = append(out, workload{"StatefulSet", s.Namespace, s.Name, s.Labels, s.Spec.Template.Spec, s.Status.ReadyReplicas, replicas(s.Spec.Replicas), s.Annotations})
	}
	return out, nil
}

func replicas(r *int32) int32 {
	if r == nil {
		return 1
	}
	return *r
}

func imageNotPinned(ctx context.Context, e *Env) ([]Finding, error) {
	if e.Platform == "" {
		return nil, nil
	}
	ws, err := e.workloads(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, w := range ws {
		if w.labels[labelPlatform] != e.Platform {
			continue
		}
		var unpinned []string
		for _, c := range slices.Concat(w.spec.InitContainers, w.spec.Containers) {
			if !strings.Contains(c.Image, "@sha256:") {
				unpinned = append(unpinned, c.Name+"="+c.Image)
			}
		}
		if len(unpinned) == 0 {
			continue
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "apps/v1", Kind: w.kind, Namespace: w.namespace, Name: w.name},
			Message:  fmt.Sprintf("%s %s/%s runs images without a digest", w.kind, w.namespace, w.name),
			Evidence: []Evidence{untrusted("spec.template.spec.containers", strings.Join(unpinned, "\n"))},
		})
	}
	return out, nil
}

func ingressNginxRetired(ctx context.Context, e *Env) ([]Finding, error) {
	classes, err := ListAs[networkingv1.IngressClass](ctx, e, "networking.k8s.io/v1", "IngressClass")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, c := range classes {
		if c.Spec.Controller == ingressNginxController {
			names = append(names, c.Name)
		}
	}
	ws, err := e.workloads(ctx)
	if err != nil {
		return nil, err
	}
	var workloads []string
	for _, w := range ws {
		if usesImage(w.spec, ingressNginxImage+"controller") {
			workloads = append(workloads, w.kind+" "+w.namespace+"/"+w.name)
		}
	}
	if len(names) == 0 && len(workloads) == 0 {
		return nil, nil
	}
	ings, err := ListAs[networkingv1.Ingress](ctx, e, "networking.k8s.io/v1", "Ingress")
	if err != nil {
		return nil, err
	}
	n := 0
	for _, ing := range ings {
		class := ing.Annotations["kubernetes.io/ingress.class"]
		if ing.Spec.IngressClassName != nil {
			class = *ing.Spec.IngressClassName
		}
		if slices.Contains(names, class) {
			n++
		}
	}
	f := Finding{
		Message:     fmt.Sprintf("the retired community ingress-nginx controller runs (%d workload(s), %d Ingress object(s))", len(workloads), n),
		Remediation: "Migrate to a Gateway API implementation; follow the runbook kaio://knowledge/runbooks/ingress-nginx-to-gateway-api.",
	}
	if len(workloads) > 0 {
		f.Evidence = append(f.Evidence, trusted("controller workloads", "%s", strings.Join(workloads, "\n")))
	}
	if len(names) > 0 {
		f.Evidence = append(f.Evidence, trusted("IngressClasses", "%s (controller %s)", strings.Join(names, ", "), ingressNginxController))
	}
	f.Evidence = append(f.Evidence, trusted("Ingress objects", "%d use the ingress-nginx classes", n))
	return []Finding{f}, nil
}

func usesImage(spec corev1.PodSpec, prefix string) bool {
	for _, c := range slices.Concat(spec.InitContainers, spec.Containers) {
		if strings.HasPrefix(c.Image, prefix) {
			return true
		}
	}
	return false
}

// managedControlPlaneLabels are node labels of managed Kubernetes
// services, whose providers rotate control-plane certificates.
var managedControlPlaneLabels = []string{
	"eks.amazonaws.com/nodegroup", "eks.amazonaws.com/compute-type",
	"kubernetes.azure.com/cluster", "cloud.google.com/gke-nodepool",
}

const (
	controlPlaneWarn = 30 * 24 * time.Hour
	controlPlaneHigh = 7 * 24 * time.Hour
)

func controlPlaneCertExpiring(ctx context.Context, e *Env) ([]Finding, error) {
	if e.APIServerCertNotAfter.IsZero() {
		return nil, nil
	}
	left := e.APIServerCertNotAfter.Sub(e.Now)
	if left >= controlPlaneWarn {
		return nil, nil
	}
	nodes, err := ListAs[corev1.Node](ctx, e, "v1", "Node")
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		for _, l := range managedControlPlaneLabels {
			if _, ok := n.Labels[l]; ok {
				return nil, nil // the provider rotates these certificates
			}
		}
	}
	sev := Medium
	if left < controlPlaneHigh {
		sev = High
	}
	return []Finding{{
		Severity: sev,
		Message:  fmt.Sprintf("the API server's serving certificate expires in %s", days(left)),
		Evidence: []Evidence{trusted("TLS handshake", "certificate notAfter %s", e.APIServerCertNotAfter.UTC().Format(time.RFC3339))},
	}}, nil
}
