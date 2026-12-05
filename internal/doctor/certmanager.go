package doctor

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	cmAPI   = "cert-manager.io/v1"
	acmeAPI = "acme.cert-manager.io/v1"
	cmAddon = "cert-manager"
)

// Thresholds of the cert-manager rules (spec 001 §4.4, spec 220 §4.4–4.5).
const (
	certExpiringWarn = 14 * 24 * time.Hour
	certExpiringHigh = 7 * 24 * time.Hour
	caExpiringWarn   = 30 * 24 * time.Hour
	certNotReadyWait = 5 * time.Minute
	renewalGrace     = time.Hour
	challengeWait    = 10 * time.Minute
)

func certManagerRules() []Rule {
	return []Rule{
		{
			ID: "cert-manager.certificate-not-ready", Severity: Medium, Addon: cmAddon,
			Summary:     "A Certificate has not been Ready for more than 5 minutes.",
			Remediation: "Check the Certificate's issuer and its CertificateRequests (kubectl describe certificate); fix the issuer, then cert-manager retries.",
			Run:         certificateNotReady,
		},
		{
			ID: "cert-manager.certificate-expiring", Severity: Medium, Addon: cmAddon,
			Summary:     "A Certificate expires in less than 14 days (high: less than 7 days).",
			Remediation: "Find out why cert-manager has not renewed it (issuer health, rate limits); renew manually with `cmctl renew` once the cause is fixed.",
			Run:         certificateExpiring,
		},
		{
			ID: "cert-manager.certificate-renewal-failing", Severity: High, Addon: cmAddon,
			Summary:     "A Certificate is past its renewal time and has not been renewed.",
			Remediation: "Fix the cause in the Issuing condition (usually the issuer); cert-manager retries with backoff, `cmctl renew` retries now.",
			Run:         renewalFailing,
		},
		{
			ID: "cert-manager.issuer-not-ready", Severity: High, Addon: cmAddon,
			Summary:     "An Issuer or ClusterIssuer is not Ready.",
			Remediation: "Fix the issuer configuration named in its Ready condition (kubectl describe); with KAIO-managed issuers, correct spec.addons.cert-manager.issuers and run kaio apply.",
			Run:         issuerNotReady(false),
		},
		{
			ID: "cert-manager.issuer-secret-missing", Severity: High, Addon: cmAddon,
			Summary:     "An issuer's referenced Secret is missing or invalid (from the issuer's status; KAIO never reads Secrets).",
			Remediation: "Create or fix the Secret the issuer references (CA key pair, ACME account key, Vault/OpenBao credentials) in the issuer's namespace (cluster-resource namespace for ClusterIssuers).",
			Run:         issuerNotReady(true),
		},
		{
			ID: "cert-manager.acme-challenge-failing", Severity: High, Addon: cmAddon,
			Summary:     "An ACME challenge has been pending for more than 10 minutes.",
			Remediation: "HTTP-01: the challenge path must be reachable from the internet through the solver's ingress; DNS-01: check the DNS provider credentials and zone. The challenge reason says which step fails.",
			Run:         challengeFailing,
		},
		{
			ID: "cert-manager.ca-issuer-expiring", Severity: Medium, Addon: cmAddon,
			Summary:     "The CA certificate of a ca issuer expires in less than 30 days.",
			Remediation: "Rotate the CA: issue a new CA certificate into the issuer's Secret and distribute the new CA to clients before the old one expires.",
			Run:         caIssuerExpiring,
		},
		{
			ID: "cert-manager.webhook-unavailable", Severity: High, Addon: cmAddon,
			Summary:     "The cert-manager webhook has no available replica, so cert-manager resources cannot be created or changed.",
			Remediation: "Check the webhook pods (kubectl -n <cert-manager namespace> get pods); network policies must allow the API server to reach the webhook.",
			Run:         webhookUnavailable,
		},
		{
			ID: "cert-manager.default-issuer-unused", Severity: Info, Addon: cmAddon,
			Summary:     "No Certificate references the configured defaultIssuer.",
			Remediation: "Reference the issuer from Certificates or Ingress annotations (cert-manager.io/cluster-issuer), or drop defaultIssuer.",
			Run:         defaultIssuerUnused,
		},
	}
}

func certificateNotReady(ctx context.Context, e *Env) ([]Finding, error) {
	certs, err := e.List(ctx, cmAPI, "Certificate")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range certs {
		c := &certs[i]
		ready := getCondition(c, "Ready")
		if ready.Status == "True" {
			continue
		}
		since := ready.LastTransition
		if !ready.found {
			since = c.GetCreationTimestamp().Time
		}
		if e.age(since) < certNotReadyWait {
			continue
		}
		f := Finding{Resource: resourceOf(c), Message: fmt.Sprintf("Certificate %s/%s is not Ready (since %s)", c.GetNamespace(), c.GetName(), days(e.age(since)))}
		if ready.found {
			f.Evidence = append(f.Evidence, ready.evidence())
		}
		f.Evidence = append(f.Evidence, trusted("spec.issuerRef", "%s %s", cmp.Or(str(c, "spec", "issuerRef", "kind"), "Issuer"), str(c, "spec", "issuerRef", "name")))
		out = append(out, f)
	}
	return out, nil
}

func certificateExpiring(ctx context.Context, e *Env) ([]Finding, error) {
	certs, err := e.List(ctx, cmAPI, "Certificate")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range certs {
		c := &certs[i]
		notAfter, ok := timeField(c, "status", "notAfter")
		if !ok {
			continue
		}
		left := notAfter.Sub(e.Now)
		if left >= certExpiringWarn {
			continue
		}
		sev := Medium
		if left < certExpiringHigh {
			sev = High
		}
		out = append(out, Finding{
			Severity: sev, Resource: resourceOf(c),
			Message:  fmt.Sprintf("Certificate %s/%s expires in %s", c.GetNamespace(), c.GetName(), days(left)),
			Evidence: []Evidence{trusted("status.notAfter", "%s", notAfter.UTC().Format(time.RFC3339))},
		})
	}
	return out, nil
}

func renewalFailing(ctx context.Context, e *Env) ([]Finding, error) {
	certs, err := e.List(ctx, cmAPI, "Certificate")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range certs {
		c := &certs[i]
		renewal, ok := timeField(c, "status", "renewalTime")
		notAfter, ok2 := timeField(c, "status", "notAfter")
		if !ok || !ok2 || e.age(renewal) < renewalGrace {
			continue
		}
		f := Finding{
			Resource: resourceOf(c),
			Message:  fmt.Sprintf("Certificate %s/%s was due for renewal %s ago and expires in %s", c.GetNamespace(), c.GetName(), days(e.age(renewal)), days(notAfter.Sub(e.Now))),
			Evidence: []Evidence{trusted("status.renewalTime", "%s", renewal.UTC().Format(time.RFC3339))},
		}
		if is := getCondition(c, "Issuing"); is.found {
			f.Evidence = append(f.Evidence, is.evidence())
		}
		if ready := getCondition(c, "Ready"); ready.found && ready.Status != "True" {
			f.Evidence = append(f.Evidence, ready.evidence())
		}
		out = append(out, f)
	}
	return out, nil
}

// secretProblem reports whether an issuer's Ready condition blames a
// referenced Secret (cert-manager reports these in reason and message).
func secretProblem(c condition) bool {
	m := strings.ToLower(c.Reason + " " + c.Message)
	return strings.Contains(m, "secret") && (strings.Contains(m, "not found") || strings.Contains(m, "keypair") ||
		strings.Contains(m, "key pair") || strings.Contains(m, "invalid") || strings.Contains(m, "missing"))
}

// issuerNotReady reports issuers that are not Ready; with secrets set, only
// those whose condition blames a Secret, and without it only the others,
// so one issuer gets one finding.
func issuerNotReady(secrets bool) func(context.Context, *Env) ([]Finding, error) {
	return func(ctx context.Context, e *Env) ([]Finding, error) {
		var out []Finding
		for _, kind := range []string{"ClusterIssuer", "Issuer"} {
			issuers, err := e.List(ctx, cmAPI, kind)
			if err != nil {
				return nil, err
			}
			for i := range issuers {
				is := &issuers[i]
				ready := getCondition(is, "Ready")
				if ready.Status == "True" || secretProblem(ready) != secrets {
					continue
				}
				if !ready.found && e.age(is.GetCreationTimestamp().Time) < certNotReadyWait {
					continue
				}
				f := Finding{Resource: resourceOf(is), Message: fmt.Sprintf("%s %s is not Ready", kind, nsName(is))}
				if ready.found {
					f.Evidence = append(f.Evidence, ready.evidence())
				} else {
					f.Evidence = append(f.Evidence, trusted("status", "no Ready condition reported"))
				}
				if secrets {
					f.Message = fmt.Sprintf("%s %s cannot use its referenced Secret", kind, nsName(is))
				}
				out = append(out, f)
			}
		}
		return out, nil
	}
}

func challengeFailing(ctx context.Context, e *Env) ([]Finding, error) {
	chs, err := e.List(ctx, acmeAPI, "Challenge")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range chs {
		c := &chs[i]
		state := str(c, "status", "state")
		if state == "valid" || e.age(c.GetCreationTimestamp().Time) < challengeWait {
			continue
		}
		f := Finding{
			Resource: resourceOf(c),
			Message:  fmt.Sprintf("ACME %s challenge for %s has been %s for %s", str(c, "spec", "type"), str(c, "spec", "dnsName"), cmp.Or(state, "pending"), days(e.age(c.GetCreationTimestamp().Time))),
		}
		if r := str(c, "status", "reason"); r != "" {
			f.Evidence = append(f.Evidence, untrusted("status.reason", r))
		}
		out = append(out, f)
	}
	return out, nil
}

func caIssuerExpiring(ctx context.Context, e *Env) ([]Finding, error) {
	certs, err := e.List(ctx, cmAPI, "Certificate")
	if err != nil {
		return nil, err
	}
	bySecret := map[string]*unstructured.Unstructured{}
	for i := range certs {
		bySecret[certs[i].GetNamespace()+"/"+str(&certs[i], "spec", "secretName")] = &certs[i]
	}
	var out []Finding
	for _, kind := range []string{"ClusterIssuer", "Issuer"} {
		issuers, err := e.List(ctx, cmAPI, kind)
		if err != nil {
			return nil, err
		}
		for i := range issuers {
			is := &issuers[i]
			secret := str(is, "spec", "ca", "secretName")
			if secret == "" {
				continue
			}
			ns := is.GetNamespace()
			if kind == "ClusterIssuer" {
				ns = e.Namespace(cmAddon, cmAddon) // cert-manager's cluster resource namespace
			}
			c, ok := bySecret[ns+"/"+secret]
			if !ok {
				continue // CA not issued by cert-manager: its expiry is only in the Secret
			}
			notAfter, ok := timeField(c, "status", "notAfter")
			if !ok || notAfter.Sub(e.Now) >= caExpiringWarn {
				continue
			}
			sev := Medium
			if notAfter.Sub(e.Now) < certExpiringHigh {
				sev = High
			}
			out = append(out, Finding{
				Severity: sev, Resource: resourceOf(is),
				Message:  fmt.Sprintf("the CA of %s %s (Certificate %s/%s) expires in %s", kind, nsName(is), c.GetNamespace(), c.GetName(), days(notAfter.Sub(e.Now))),
				Evidence: []Evidence{trusted("Certificate status.notAfter", "%s", notAfter.UTC().Format(time.RFC3339))},
			})
		}
	}
	return out, nil
}

func webhookUnavailable(ctx context.Context, e *Env) ([]Finding, error) {
	deps, err := ListAs[appsv1.Deployment](ctx, e, "apps/v1", "Deployment")
	if err != nil {
		return nil, err
	}
	ns := e.Namespace(cmAddon, cmAddon)
	var out []Finding
	for _, d := range deps {
		if d.Namespace != ns || d.Labels["app.kubernetes.io/component"] != "webhook" {
			continue
		}
		if d.Status.AvailableReplicas > 0 {
			continue
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "apps/v1", Kind: "Deployment", Namespace: d.Namespace, Name: d.Name},
			Message:  fmt.Sprintf("cert-manager webhook Deployment %s/%s has no available replica", d.Namespace, d.Name),
			Evidence: []Evidence{trusted("status", "replicas %d, ready %d, available %d", d.Status.Replicas, d.Status.ReadyReplicas, d.Status.AvailableReplicas)},
		})
	}
	return out, nil
}

func defaultIssuerUnused(ctx context.Context, e *Env) ([]Finding, error) {
	if e.Config == nil || e.Config.Spec.Addons.CertManager == nil || e.Config.Spec.Addons.CertManager.DefaultIssuer == "" {
		return nil, nil
	}
	name := e.Config.Spec.Addons.CertManager.DefaultIssuer
	certs, err := e.List(ctx, cmAPI, "Certificate")
	if err != nil {
		return nil, err
	}
	for i := range certs {
		if str(&certs[i], "spec", "issuerRef", "name") == name {
			return nil, nil
		}
	}
	return []Finding{{
		Resource: &Resource{APIVersion: cmAPI, Kind: "ClusterIssuer", Name: name},
		Message:  fmt.Sprintf("no Certificate uses the default issuer %s", name),
		Evidence: []Evidence{trusted("certificates", "%d Certificates, none with issuerRef.name %s", len(certs), name)},
	}}, nil
}

func nsName(o *unstructured.Unstructured) string {
	if o.GetNamespace() == "" {
		return o.GetName()
	}
	return o.GetNamespace() + "/" + o.GetName()
}
