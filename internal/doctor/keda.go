package doctor

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	kedaAPI   = "keda.sh/v1alpha1"
	kedaAddon = "keda"
	// recentEvents bounds how old an event may be to count as current.
	recentEvents = time.Hour
)

func kedaRules() []Rule {
	return []Rule{
		{
			ID: "keda.scaledobject-not-ready", Severity: Medium, Addon: kedaAddon,
			Summary:     "A ScaledObject is not Ready, so its workload does not scale.",
			Remediation: "Read the Ready condition (kubectl describe scaledobject): usually a missing scale target, TriggerAuthentication or an unreachable trigger source.",
			Run:         scaledObjectNotReady,
		},
		{
			ID: "keda.trigger-query-error", Severity: High, Addon: kedaAddon,
			Summary:     "A Prometheus trigger of a ScaledObject fails (invalid PromQL or unreachable server).",
			Remediation: "Test the query in Prometheus (it must return a single scalar or one-element vector) and check serverAddress; the evidence shows the query and KEDA's error.",
			Run:         triggerQueryError,
		},
		{
			ID: "keda.metrics-apiserver-unavailable", Severity: High, Addon: kedaAddon,
			Summary:     "The external metrics APIService served by KEDA is not Available, so no ScaledObject scales beyond activation.",
			Remediation: "Check the keda-operator-metrics-apiserver pods and that the API server can reach them (network policies, its certificate).",
			Run:         metricsAPIServerUnavailable,
		},
		{
			ID: "keda.hpa-conflict", Severity: High, Addon: kedaAddon,
			Summary:     "A HorizontalPodAutoscaler not created by KEDA targets the same workload as a ScaledObject; the two fight over replicas.",
			Remediation: "Delete the extra HPA, or move its metrics into the ScaledObject's triggers (KEDA creates and owns one HPA per ScaledObject).",
			Run:         hpaConflict,
		},
	}
}

// promQueries returns the queries of a ScaledObject's prometheus triggers.
func promQueries(so *unstructured.Unstructured) []string {
	triggers, _, _ := unstructured.NestedSlice(so.Object, "spec", "triggers")
	var qs []string
	for _, t := range triggers {
		m, ok := t.(map[string]any)
		if !ok || m["type"] != "prometheus" {
			continue
		}
		if md, ok := m["metadata"].(map[string]any); ok {
			if q, ok := md["query"].(string); ok {
				qs = append(qs, q)
			}
		}
	}
	return qs
}

// eventsFor returns recent events about an object with one of reasons,
// newest first.
func (e *Env) eventsFor(ctx context.Context, kind, ns, name string, reasons ...string) ([]corev1.Event, error) {
	evs, err := ListAs[corev1.Event](ctx, e, "v1", "Event")
	if err != nil {
		return nil, err
	}
	var out []corev1.Event
	for _, ev := range evs {
		o := ev.InvolvedObject
		if o.Kind != kind || o.Namespace != ns || o.Name != name || (len(reasons) > 0 && !slices.Contains(reasons, ev.Reason)) {
			continue
		}
		if e.age(eventTime(ev)) > recentEvents {
			continue
		}
		out = append(out, ev)
	}
	slices.SortFunc(out, func(a, b corev1.Event) int { return eventTime(b).Compare(eventTime(a)) })
	return out, nil
}

func eventTime(ev corev1.Event) time.Time {
	switch {
	case !ev.LastTimestamp.IsZero():
		return ev.LastTimestamp.Time
	case !ev.EventTime.IsZero():
		return ev.EventTime.Time
	}
	return ev.CreationTimestamp.Time
}

// queryFailure returns evidence of failing prometheus triggers of so, or
// nil when they work.
func (e *Env) queryFailure(ctx context.Context, so *unstructured.Unstructured) ([]Evidence, error) {
	qs := promQueries(so)
	if len(qs) == 0 {
		return nil, nil
	}
	var ev []Evidence
	health, _, _ := unstructured.NestedMap(so.Object, "status", "health")
	for _, k := range slices.Sorted(maps.Keys(health)) {
		h, _ := health[k].(map[string]any)
		if h["status"] == "Failing" {
			ev = append(ev, trusted("status.health", "%s: Failing (%v failures)", k, h["numberOfFailures"]))
		}
	}
	events, err := e.eventsFor(ctx, "ScaledObject", so.GetNamespace(), so.GetName(), "KEDAScalerFailed", "KEDAMetricSourceFailed")
	if err != nil {
		return nil, err
	}
	if len(events) > 0 {
		ev = append(ev, untrusted("event "+events[0].Reason, events[0].Message))
	}
	if ready := getCondition(so, "Ready"); ready.Status == "False" && strings.Contains(strings.ToLower(ready.Message), "prometheus") {
		ev = append(ev, ready.evidence())
	}
	if len(ev) == 0 {
		return nil, nil
	}
	for _, q := range qs {
		ev = append(ev, untrusted("spec.triggers[prometheus].metadata.query", q))
	}
	return ev, nil
}

func scaledObjectNotReady(ctx context.Context, e *Env) ([]Finding, error) {
	sos, err := e.List(ctx, kedaAPI, "ScaledObject")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range sos {
		so := &sos[i]
		ready := getCondition(so, "Ready")
		if ready.Status != "False" {
			continue
		}
		if q, err := e.queryFailure(ctx, so); err != nil || q != nil {
			continue // reported as keda.trigger-query-error
		}
		out = append(out, Finding{Resource: resourceOf(so), Message: fmt.Sprintf("ScaledObject %s is not Ready", nsName(so)), Evidence: []Evidence{ready.evidence()}})
	}
	return out, nil
}

func triggerQueryError(ctx context.Context, e *Env) ([]Finding, error) {
	sos, err := e.List(ctx, kedaAPI, "ScaledObject")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range sos {
		so := &sos[i]
		ev, err := e.queryFailure(ctx, so)
		if err != nil {
			return nil, err
		}
		if ev == nil {
			continue
		}
		out = append(out, Finding{Resource: resourceOf(so), Message: fmt.Sprintf("a Prometheus trigger of ScaledObject %s fails", nsName(so)), Evidence: ev})
	}
	return out, nil
}

func metricsAPIServerUnavailable(ctx context.Context, e *Env) ([]Finding, error) {
	svcs, err := e.List(ctx, "apiregistration.k8s.io/v1", "APIService")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range svcs {
		s := &svcs[i]
		if str(s, "spec", "group") != "external.metrics.k8s.io" || str(s, "spec", "service", "name") == "" {
			continue
		}
		if c := getCondition(s, "Available"); c.Status != "True" {
			out = append(out, Finding{Resource: resourceOf(s), Message: fmt.Sprintf("APIService %s is not Available", s.GetName()), Evidence: []Evidence{c.evidence()}})
		}
	}
	return out, nil
}

func hpaConflict(ctx context.Context, e *Env) ([]Finding, error) {
	sos, err := e.List(ctx, kedaAPI, "ScaledObject")
	if err != nil || len(sos) == 0 {
		return nil, err
	}
	hpas, err := ListAs[autoscalingv2.HorizontalPodAutoscaler](ctx, e, "autoscaling/v2", "HorizontalPodAutoscaler")
	if err != nil {
		return nil, err
	}
	var out []Finding
	for i := range sos {
		so := &sos[i]
		kind := cmp.Or(str(so, "spec", "scaleTargetRef", "kind"), "Deployment")
		name := str(so, "spec", "scaleTargetRef", "name")
		own := str(so, "status", "hpaName")
		for _, h := range hpas {
			if h.Namespace != so.GetNamespace() || h.Spec.ScaleTargetRef.Kind != kind || h.Spec.ScaleTargetRef.Name != name || h.Name == own || ownedByKind(h.OwnerReferences, "ScaledObject") {
				continue
			}
			out = append(out, Finding{
				Resource: resourceOf(so),
				Message:  fmt.Sprintf("HPA %s/%s and ScaledObject %s both scale %s %s", h.Namespace, h.Name, so.GetName(), kind, name),
				Evidence: []Evidence{trusted("HorizontalPodAutoscaler", "%s/%s targets %s/%s", h.Namespace, h.Name, kind, name)},
			})
		}
	}
	return out, nil
}
