package doctor

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
)

// systemNamespaces are managed by Kubernetes itself and skipped by the
// namespace-level security rules.
var systemNamespaces = []string{"kube-system", "kube-public", "kube-node-lease"}

// trustedAdminGroups are bound to cluster-admin by Kubernetes or kubeadm
// itself.
var trustedAdminGroups = []string{"system:masters", "kubeadm:cluster-admins"}

func securityRules() []Rule {
	return []Rule{
		{
			ID: "security.rbac-wildcard", Severity: Medium, Security: true,
			Summary:     "A Role or ClusterRole grants \"*\" verbs or resources.",
			Remediation: "List the verbs and resources the subject needs; wildcards also grant every resource added later (including Secrets).",
			Run:         rbacWildcard,
		},
		{
			ID: "security.cluster-admin-binding", Severity: High, Security: true,
			Summary:     "A subject other than the built-in administrator groups is bound to cluster-admin.",
			Remediation: "Bind a narrower ClusterRole; keep cluster-admin for break-glass identities only.",
			Run:         clusterAdminBinding,
		},
		{
			ID: "security.psa-not-enforced", Severity: Medium, Security: true,
			Summary:     "A namespace has no Pod Security Admission enforce level.",
			Remediation: "Label the namespace pod-security.kubernetes.io/enforce=restricted (or baseline); KAIO labels its addon namespaces from spec.policy.podSecurity.",
			Run:         psaNotEnforced,
		},
		{
			ID: "security.privileged-container", Severity: Medium, Security: true,
			Summary:     "A container runs privileged outside kube-system.",
			Remediation: "Drop privileged: true; grant only the capabilities the container needs. Node agents that need it (CSI node plugins) belong in a namespace with an explicit privileged PSA level.",
			Run:         privilegedContainer,
		},
		{
			ID: "security.default-sa-automount", Severity: Low, Security: true,
			Summary:     "Pods run as the default ServiceAccount with its token mounted.",
			Remediation: "Give the workload its own ServiceAccount, or set automountServiceAccountToken: false on the default ServiceAccount or the pod.",
			Run:         defaultSAAutomount,
		},
	}
}

func rbacWildcard(ctx context.Context, e *Env) ([]Finding, error) {
	var out []Finding
	check := func(kind, ns, name string, rules []rbacv1.PolicyRule, aggregated bool) {
		if strings.HasPrefix(name, "system:") || name == "cluster-admin" || aggregated {
			return
		}
		for _, r := range rules {
			if slices.Contains(r.Verbs, "*") || slices.Contains(r.Resources, "*") {
				out = append(out, Finding{
					Resource: &Resource{APIVersion: "rbac.authorization.k8s.io/v1", Kind: kind, Namespace: ns, Name: name},
					Message:  fmt.Sprintf("%s %s grants wildcard access", kind, joinNS(ns, name)),
					Evidence: []Evidence{trusted("rule", "apiGroups %v resources %v verbs %v", r.APIGroups, r.Resources, r.Verbs)},
				})
				return
			}
		}
	}
	crs, err := ListAs[rbacv1.ClusterRole](ctx, e, "rbac.authorization.k8s.io/v1", "ClusterRole")
	if err != nil {
		return nil, err
	}
	for _, r := range crs {
		check("ClusterRole", "", r.Name, r.Rules, r.AggregationRule != nil)
	}
	rs, err := ListAs[rbacv1.Role](ctx, e, "rbac.authorization.k8s.io/v1", "Role")
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		if !slices.Contains(systemNamespaces, r.Namespace) {
			check("Role", r.Namespace, r.Name, r.Rules, false)
		}
	}
	return out, nil
}

func clusterAdminBinding(ctx context.Context, e *Env) ([]Finding, error) {
	bs, err := ListAs[rbacv1.ClusterRoleBinding](ctx, e, "rbac.authorization.k8s.io/v1", "ClusterRoleBinding")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, b := range bs {
		if b.RoleRef.Kind != "ClusterRole" || b.RoleRef.Name != "cluster-admin" {
			continue
		}
		var subjects []string
		for _, s := range b.Subjects {
			if s.Kind == rbacv1.GroupKind && slices.Contains(trustedAdminGroups, s.Name) {
				continue
			}
			subjects = append(subjects, s.Kind+" "+joinNS(s.Namespace, s.Name))
		}
		if len(subjects) == 0 {
			continue
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRoleBinding", Name: b.Name},
			Message:  fmt.Sprintf("ClusterRoleBinding %s grants cluster-admin to %s", b.Name, strings.Join(subjects, ", ")),
			Evidence: []Evidence{untrusted("subjects", strings.Join(subjects, "\n"))},
		})
	}
	return out, nil
}

func psaNotEnforced(ctx context.Context, e *Env) ([]Finding, error) {
	nss, err := ListAs[corev1.Namespace](ctx, e, "v1", "Namespace")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, n := range nss {
		if slices.Contains(systemNamespaces, n.Name) || n.Labels["pod-security.kubernetes.io/enforce"] != "" {
			continue
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "v1", Kind: "Namespace", Name: n.Name},
			Message:  fmt.Sprintf("namespace %s has no Pod Security enforce level", n.Name),
			Evidence: []Evidence{trusted("labels", "pod-security.kubernetes.io/enforce is not set")},
		})
	}
	return out, nil
}

func privilegedContainer(ctx context.Context, e *Env) ([]Finding, error) {
	pods, err := ListAs[corev1.Pod](ctx, e, "v1", "Pod")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, p := range pods {
		if p.Namespace == "kube-system" {
			continue
		}
		var priv []string
		for _, c := range slices.Concat(p.Spec.InitContainers, p.Spec.Containers) {
			if sc := c.SecurityContext; sc != nil && sc.Privileged != nil && *sc.Privileged {
				priv = append(priv, c.Name)
			}
		}
		if len(priv) == 0 {
			continue
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "v1", Kind: "Pod", Namespace: p.Namespace, Name: p.Name},
			Message:  fmt.Sprintf("pod %s/%s runs privileged containers", p.Namespace, p.Name),
			Evidence: []Evidence{trusted("securityContext.privileged", "containers: %s", strings.Join(priv, ", "))},
		})
	}
	return out, nil
}

func defaultSAAutomount(ctx context.Context, e *Env) ([]Finding, error) {
	sas, err := ListAs[corev1.ServiceAccount](ctx, e, "v1", "ServiceAccount")
	if err != nil {
		return nil, err
	}
	saOff := map[string]bool{}
	for _, sa := range sas {
		if sa.Name == "default" && sa.AutomountServiceAccountToken != nil && !*sa.AutomountServiceAccountToken {
			saOff[sa.Namespace] = true
		}
	}
	pods, err := ListAs[corev1.Pod](ctx, e, "v1", "Pod")
	if err != nil {
		return nil, err
	}
	byNS := map[string][]string{}
	for _, p := range pods {
		if slices.Contains(systemNamespaces, p.Namespace) || (p.Spec.ServiceAccountName != "" && p.Spec.ServiceAccountName != "default") {
			continue
		}
		if a := p.Spec.AutomountServiceAccountToken; (a != nil && !*a) || (a == nil && saOff[p.Namespace]) {
			continue
		}
		byNS[p.Namespace] = append(byNS[p.Namespace], p.Name)
	}
	var out []Finding
	for _, ns := range slices.Sorted(maps.Keys(byNS)) {
		pods := byNS[ns]
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "v1", Kind: "ServiceAccount", Namespace: ns, Name: "default"},
			Message:  fmt.Sprintf("%d pod(s) in %s run as the default ServiceAccount with its token mounted", len(pods), ns),
			Evidence: []Evidence{trusted("pods", "%s", strings.Join(pods[:min(len(pods), maxReportSamples)], ", "))},
		})
	}
	return out, nil
}

func joinNS(ns, name string) string {
	if ns == "" {
		return name
	}
	return ns + "/" + name
}
