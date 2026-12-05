package doctor

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	kyvernoAddon = "kyverno"
	reportAPI    = "wgpolicyk8s.io/v1alpha2"
	// maxReportSamples bounds the resources listed per failing policy.
	maxReportSamples = 5
)

// kyvernoPolicyKinds are the policy kinds whose readiness is checked: the
// kyverno.io/v1 kinds report a Ready condition, the policies.kyverno.io
// kinds (CEL-based) status.conditionStatus.ready.
var kyvernoPolicyKinds = []struct{ apiVersion, kind string }{
	{"kyverno.io/v1", "ClusterPolicy"},
	{"kyverno.io/v1", "Policy"},
	{"policies.kyverno.io/v1beta1", "ValidatingPolicy"},
	{"policies.kyverno.io/v1beta1", "NamespacedValidatingPolicy"},
	{"policies.kyverno.io/v1beta1", "ImageValidatingPolicy"},
	{"policies.kyverno.io/v1beta1", "MutatingPolicy"},
	{"policies.kyverno.io/v1beta1", "GeneratingPolicy"},
	{"policies.kyverno.io/v1beta1", "DeletingPolicy"},
}

func kyvernoRules() []Rule {
	return []Rule{
		{
			ID: "kyverno.policy-not-ready", Severity: Medium, Addon: kyvernoAddon,
			Summary:     "A Kyverno policy is not Ready, so it is not enforced or audited.",
			Remediation: "Read the policy status (kubectl describe); fix the rule (CEL/JMESPath error, missing permissions for generate/mutate rules) and re-apply.",
			Run:         policyNotReady,
		},
		{
			ID: "kyverno.admission-single-replica", Severity: Medium, Addon: kyvernoAddon,
			Summary:     "The Kyverno admission controller runs one replica in a production profile; a restart blocks or skips admission.",
			Remediation: "Set the admission controller to 3 replicas (spec.addons.kyverno.values admissionController.replicas) and run kaio apply.",
			Run:         admissionSingleReplica,
		},
		{
			ID: "kyverno.policyreport-failures", Severity: Medium, Addon: kyvernoAddon,
			Summary:     "Kyverno policies report failing resources (policy reports, or admission requests blocked by enforce policies).",
			Remediation: "Fix the listed resources to satisfy the policy, or add a PolicyException with a reason; the evidence names the policy, rule and resources.",
			Run:         policyReportFailures,
		},
	}
}

func policyNotReady(ctx context.Context, e *Env) ([]Finding, error) {
	var out []Finding
	for _, k := range kyvernoPolicyKinds {
		ps, err := e.List(ctx, k.apiVersion, k.kind)
		if err != nil {
			return nil, err
		}
		for i := range ps {
			p := &ps[i]
			if c := getCondition(p, "Ready"); c.Status == "False" {
				out = append(out, Finding{Resource: resourceOf(p), Message: fmt.Sprintf("%s %s is not ready", k.kind, nsName(p)), Evidence: []Evidence{c.evidence()}})
				continue
			}
			ready, found, _ := unstructured.NestedBool(p.Object, "status", "conditionStatus", "ready")
			if found && !ready {
				f := Finding{Resource: resourceOf(p), Message: fmt.Sprintf("%s %s is not ready", k.kind, nsName(p))}
				if msg := str(p, "status", "conditionStatus", "message"); msg != "" {
					f.Evidence = append(f.Evidence, untrusted("status.conditionStatus.message", msg))
				}
				conds, _, _ := unstructured.NestedSlice(p.Object, "status", "conditionStatus", "conditions")
				for _, c := range conds {
					if m, ok := c.(map[string]any); ok && m["status"] == "False" {
						f.Evidence = append(f.Evidence, untrusted(fmt.Sprintf("condition %v", m["type"]), fmt.Sprintf("%v: %v", m["reason"], m["message"])))
					}
				}
				out = append(out, f)
			}
		}
	}
	return out, nil
}

func admissionSingleReplica(ctx context.Context, e *Env) ([]Finding, error) {
	if !e.Production() {
		return nil, nil
	}
	deps, err := ListAs[appsv1.Deployment](ctx, e, "apps/v1", "Deployment")
	if err != nil {
		return nil, err
	}
	ns := e.Namespace(kyvernoAddon, kyvernoAddon)
	var out []Finding
	for _, d := range deps {
		if d.Namespace != ns || d.Labels["app.kubernetes.io/component"] != "admission-controller" {
			continue
		}
		replicas := int32(1)
		if d.Spec.Replicas != nil {
			replicas = *d.Spec.Replicas
		}
		if replicas >= 2 {
			continue
		}
		out = append(out, Finding{
			Resource: &Resource{APIVersion: "apps/v1", Kind: "Deployment", Namespace: d.Namespace, Name: d.Name},
			Message:  fmt.Sprintf("Kyverno admission controller %s/%s has %d replica in the production profile", d.Namespace, d.Name, replicas),
			Evidence: []Evidence{trusted("spec.replicas", "%d", replicas)},
		})
	}
	return out, nil
}

// policyFailures aggregates the failures of one policy.
type policyFailures struct {
	policy    string
	count     int
	severity  Severity
	samples   []string
	evidence  []Evidence
	namespace string
}

func policyReportFailures(ctx context.Context, e *Env) ([]Finding, error) {
	byPolicy := map[string]*policyFailures{}
	get := func(policy string) *policyFailures {
		if p, ok := byPolicy[policy]; ok {
			return p
		}
		p := &policyFailures{policy: policy, severity: Medium}
		byPolicy[policy] = p
		return p
	}
	for _, kind := range []string{"PolicyReport", "ClusterPolicyReport"} {
		reports, err := e.List(ctx, reportAPI, kind)
		if err != nil {
			return nil, err
		}
		for i := range reports {
			r := &reports[i]
			results, _, _ := unstructured.NestedSlice(r.Object, "results")
			for _, res := range results {
				m, ok := res.(map[string]any)
				if !ok || (m["result"] != "fail" && m["result"] != "error") {
					continue
				}
				policy, _ := m["policy"].(string)
				p := get(policy)
				p.count++
				if s, err := ParseSeverity(fmt.Sprint(m["severity"])); err == nil {
					p.severity = max(p.severity, s)
				}
				if len(p.samples) < maxReportSamples {
					p.samples = append(p.samples, reportSubject(r, m))
					rule, _ := m["rule"].(string)
					msg, _ := m["message"].(string)
					p.evidence = append(p.evidence, untrusted("report "+nsName(r)+" rule "+rule, reportSubject(r, m)+": "+msg))
				}
			}
		}
	}
	// Admission requests denied by enforce policies leave no report (the
	// resource was never created); Kyverno records them as events.
	evs, err := ListAs[corev1.Event](ctx, e, "v1", "Event")
	if err != nil {
		return nil, err
	}
	for _, ev := range evs {
		o := ev.InvolvedObject
		if ev.Reason != "PolicyViolation" || !strings.Contains(o.Kind, "Policy") || e.age(eventTime(ev)) > recentEvents ||
			!strings.Contains(strings.ToLower(ev.Message), "block") {
			continue
		}
		p := get(o.Name)
		p.namespace = o.Namespace
		p.count++
		p.severity = max(p.severity, High)
		if len(p.samples) < maxReportSamples {
			p.samples = append(p.samples, "admission request")
			p.evidence = append(p.evidence, untrusted("event PolicyViolation on "+o.Kind+" "+o.Name, ev.Message))
		}
	}
	var out []Finding
	for _, name := range slices.Sorted(maps.Keys(byPolicy)) {
		p := byPolicy[name]
		out = append(out, Finding{
			Severity: p.severity,
			Resource: &Resource{Kind: "Policy", Namespace: p.namespace, Name: cmp.Or(p.policy, "unknown")},
			Message:  fmt.Sprintf("Kyverno policy %s fails or blocks %d resource(s)", cmp.Or(p.policy, "unknown"), p.count),
			Evidence: p.evidence,
		})
	}
	return out, nil
}

func reportSubject(r *unstructured.Unstructured, result map[string]any) string {
	if res, ok := result["resources"].([]any); ok && len(res) > 0 {
		if m, ok := res[0].(map[string]any); ok {
			return fmt.Sprintf("%v %v/%v", m["kind"], m["namespace"], m["name"])
		}
	}
	// Kyverno reports one resource per report, named in scope.
	return fmt.Sprintf("%s %s/%s", str(r, "scope", "kind"), str(r, "scope", "namespace"), str(r, "scope", "name"))
}
