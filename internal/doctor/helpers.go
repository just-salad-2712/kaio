package doctor

import (
	"maps"
	"slices"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// condition is a status condition of an unstructured object.
type condition struct {
	Type, Status, Reason, Message string
	LastTransition                time.Time
	found                         bool
}

// getCondition returns the condition of type t from status.conditions.
func getCondition(o *unstructured.Unstructured, t string) condition {
	conds, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	for _, c := range conds {
		m, ok := c.(map[string]any)
		if !ok || m["type"] != t {
			continue
		}
		s := func(k string) string { v, _ := m[k].(string); return v }
		ts, _ := time.Parse(time.RFC3339, s("lastTransitionTime"))
		return condition{Type: t, Status: s("status"), Reason: s("reason"), Message: s("message"), LastTransition: ts, found: true}
	}
	return condition{Type: t}
}

// evidence returns the condition as untrusted evidence: reason and
// message come from controllers that copy user and remote input.
func (c condition) evidence() Evidence {
	text := c.Reason
	if c.Message != "" {
		text += ": " + c.Message
	}
	return untrusted("condition "+c.Type+"="+c.Status, text)
}

func resourceOf(o *unstructured.Unstructured) *Resource {
	return &Resource{APIVersion: o.GetAPIVersion(), Kind: o.GetKind(), Namespace: o.GetNamespace(), Name: o.GetName()}
}

func str(o *unstructured.Unstructured, fields ...string) string {
	s, _, _ := unstructured.NestedString(o.Object, fields...)
	return s
}

func timeField(o *unstructured.Unstructured, fields ...string) (time.Time, bool) {
	s := str(o, fields...)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}

// age is how long ago t was, seen from e.Now.
func (e *Env) age(t time.Time) time.Duration { return e.Now.Sub(t) }

// days formats a duration in whole days and hours.
func days(d time.Duration) string {
	if d < 0 {
		return "expired " + days(-d) + " ago"
	}
	h := int(d.Hours())
	if h < 48 {
		return strconv.Itoa(h) + "h"
	}
	return strconv.Itoa(h/24) + "d"
}

func ownedByKind(refs []metav1.OwnerReference, kind string) bool {
	for _, r := range refs {
		if r.Kind == kind {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}
