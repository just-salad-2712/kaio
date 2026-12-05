// Package certmanager is the cert-manager addon (spec 220).
package certmanager

import (
	"context"
	"fmt"
	"maps"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/addons/base"
	"github.com/just-salad-2712/kaio/internal/addons/monitoring"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// Name of the addon.
const Name = "cert-manager"

// Let's Encrypt ACME directories for the server keywords (spec 220 §4.1).
const (
	ACMEStagingURL    = "https://acme-staging-v02.api.letsencrypt.org/directory"
	ACMEProductionURL = "https://acme-v02.api.letsencrypt.org/directory"
)

// Addon is cert-manager: Helm release from base, ClusterIssuers as wiring.
type Addon struct{ base.Addon }

// New returns the cert-manager addon.
func New() Addon {
	return Addon{base.Addon{M: addon.Meta{Name: Name, DefaultNamespace: "cert-manager", DocsURL: "https://cert-manager.io/docs/"}}}
}

// Wiring renders spec.addons.cert-manager.issuers as ClusterIssuers
// (spec 220 §4.2). Secrets are only referenced by name.
func (a Addon) Wiring(_ context.Context, in addon.WiringInput) ([]*unstructured.Unstructured, error) {
	if in.Config == nil || in.Config.Spec.Addons.CertManager == nil || !in.Enabled[Name] {
		return nil, nil
	}
	var out []*unstructured.Unstructured
	if monitoring.Enabled(in) {
		out = append(out, monitorObjects(in.Namespaces[Name])...)
	}
	for _, is := range in.Config.Spec.Addons.CertManager.Issuers {
		spec, err := issuerSpec(is)
		if err != nil {
			return nil, err
		}
		u := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "cert-manager.io/v1",
			"kind":       "ClusterIssuer",
			"metadata":   map[string]any{"name": is.Name},
			"spec":       spec,
		}}
		out = append(out, u)
		if is.Vault != nil && is.Vault.Auth.Kubernetes != nil {
			out = append(out, vaultTokenRBAC(is.Name, in.Namespaces[Name])...)
		}
	}
	return out, nil
}

// monitorObjects scrapes the controller and alerts on certificates that
// are not ready or expire within 14 days (spec 001 §4.1).
func monitorObjects(ns string) []*unstructured.Unstructured {
	release := "kaio-" + Name
	sm := monitoring.ServiceMonitor(ns, release, map[string]string{
		"app.kubernetes.io/name": Name, "app.kubernetes.io/instance": release, "app.kubernetes.io/component": "controller",
	}, "http-metrics")
	rule := monitoring.PrometheusRule(ns, release, []monitoring.Rule{
		{
			Alert: "KAIOCertificateExpiringSoon", For: "1h", Severity: "warning",
			Expr:    `certmanager_certificate_expiration_timestamp_seconds - time() < 14 * 24 * 3600`,
			Summary: "Certificate {{ $labels.namespace }}/{{ $labels.name }} expires in less than 14 days.",
		},
		{
			Alert: "KAIOCertificateNotReady", For: "15m", Severity: "warning",
			Expr:    `certmanager_certificate_ready_status{condition!="True"} == 1`,
			Summary: "Certificate {{ $labels.namespace }}/{{ $labels.name }} is not ready.",
		},
	})
	return []*unstructured.Unstructured{sm, rule}
}

// ControllerServiceAccount is the cert-manager controller ServiceAccount of
// the kaio-cert-manager release.
const ControllerServiceAccount = "kaio-cert-manager"

func vaultServiceAccount(issuer string) string { return "kaio-vault-" + issuer }

// vaultTokenRBAC creates the ServiceAccount whose bound tokens cert-manager
// presents to Vault (Kubernetes auth), and lets only the cert-manager
// controller request tokens for it. No long-lived token Secret is created.
func vaultTokenRBAC(issuer, ns string) []*unstructured.Unstructured {
	sa := vaultServiceAccount(issuer)
	obj := func(apiVersion, kind string, spec map[string]any) *unstructured.Unstructured {
		o := map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": map[string]any{"name": sa, "namespace": ns}}
		maps.Copy(o, spec)
		return &unstructured.Unstructured{Object: o}
	}
	return []*unstructured.Unstructured{
		obj("v1", "ServiceAccount", nil),
		obj("rbac.authorization.k8s.io/v1", "Role", map[string]any{"rules": []any{map[string]any{
			"apiGroups": []any{""}, "resources": []any{"serviceaccounts/token"}, "resourceNames": []any{sa}, "verbs": []any{"create"},
		}}}),
		obj("rbac.authorization.k8s.io/v1", "RoleBinding", map[string]any{
			"roleRef":  map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": sa},
			"subjects": []any{map[string]any{"kind": "ServiceAccount", "name": ControllerServiceAccount, "namespace": ns}},
		}),
	}
}

func issuerSpec(is v1alpha1.Issuer) (map[string]any, error) {
	switch {
	case is.SelfSigned != nil:
		return map[string]any{"selfSigned": map[string]any{}}, nil
	case is.CA != nil:
		return map[string]any{"ca": map[string]any{"secretName": is.CA.SecretRef.Name}}, nil
	case is.ACME != nil:
		return map[string]any{"acme": acme(is.ACME)}, nil
	case is.Vault != nil:
		return map[string]any{"vault": vault(is.Name, is.Vault)}, nil
	}
	return nil, fmt.Errorf("issuer %s has no type", is.Name)
}

func acme(a *v1alpha1.ACMEIssuer) map[string]any {
	server := a.Server
	switch server {
	case "production":
		server = ACMEProductionURL
	case "staging":
		server = ACMEStagingURL
	}
	solvers := make([]any, 0, len(a.Solvers))
	for _, s := range a.Solvers {
		m := map[string]any{}
		if h := s.HTTP01; h != nil {
			ing := map[string]any{}
			if h.IngressClassName != "" {
				ing["ingressClassName"] = h.IngressClassName
			}
			m["http01"] = map[string]any{"ingress": ing}
		}
		if d := s.DNS01; d != nil {
			m["dns01"] = dns01(d)
		}
		if sel := s.Selector; sel != nil {
			sm := map[string]any{}
			if len(sel.DNSZones) > 0 {
				sm["dnsZones"] = anySlice(sel.DNSZones)
			}
			if len(sel.DNSNames) > 0 {
				sm["dnsNames"] = anySlice(sel.DNSNames)
			}
			m["selector"] = sm
		}
		solvers = append(solvers, m)
	}
	return map[string]any{
		"server":              server,
		"email":               a.Email,
		"privateKeySecretRef": map[string]any{"name": a.PrivateKeySecretRef.Name},
		"solvers":             solvers,
	}
}

func dns01(d *v1alpha1.DNS01Solver) map[string]any {
	set := func(m map[string]any, k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	switch {
	case d.Route53 != nil:
		m := map[string]any{}
		set(m, "region", d.Route53.Region)
		set(m, "role", d.Route53.Role)
		set(m, "hostedZoneID", d.Route53.HostedZoneID)
		return map[string]any{"route53": m}
	case d.Cloudflare != nil:
		return map[string]any{"cloudflare": map[string]any{"apiTokenSecretRef": secretKey(d.Cloudflare.APITokenSecretRef, "api-token")}}
	case d.AzureDNS != nil:
		m := map[string]any{"subscriptionID": d.AzureDNS.SubscriptionID, "resourceGroupName": d.AzureDNS.ResourceGroupName}
		set(m, "hostedZoneName", d.AzureDNS.HostedZoneName)
		mi := map[string]any{}
		set(mi, "clientID", d.AzureDNS.ManagedIdentityClientID)
		m["managedIdentity"] = mi
		return map[string]any{"azureDNS": m}
	case d.CloudDNS != nil:
		return map[string]any{"cloudDNS": map[string]any{"project": d.CloudDNS.Project}}
	case d.RFC2136 != nil:
		m := map[string]any{
			"nameserver": d.RFC2136.Nameserver, "tsigKeyName": d.RFC2136.TSIGKeyName,
			"tsigSecretSecretRef": secretKey(d.RFC2136.TSIGSecretSecretRef, "tsig-secret"),
		}
		set(m, "tsigAlgorithm", d.RFC2136.TSIGAlgorithm)
		return map[string]any{"rfc2136": m}
	}
	return map[string]any{}
}

func vault(issuer string, v *v1alpha1.VaultIssuer) map[string]any {
	m := map[string]any{"server": v.Server, "path": v.Path}
	if v.Namespace != "" {
		m["namespace"] = v.Namespace
	}
	if v.CABundleSecretRef != nil {
		m["caBundleSecretRef"] = map[string]any{"name": v.CABundleSecretRef.Name, "key": "ca.crt"}
	}
	auth := map[string]any{}
	if k := v.Auth.Kubernetes; k != nil {
		ka := map[string]any{"role": k.Role, "serviceAccountRef": map[string]any{"name": vaultServiceAccount(issuer)}}
		if k.MountPath != "" {
			ka["mountPath"] = k.MountPath
		}
		auth["kubernetes"] = ka
	}
	if r := v.Auth.AppRole; r != nil {
		auth["appRole"] = map[string]any{"path": r.Path, "roleId": r.RoleID, "secretRef": secretKey(r.SecretRef, "secretId")}
	}
	m["auth"] = auth
	return m
}

func secretKey(r v1alpha1.SecretKeyRef, def string) map[string]any {
	k := r.Key
	if k == "" {
		k = def
	}
	return map[string]any{"name": r.Name, "key": k}
}

func anySlice(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}
