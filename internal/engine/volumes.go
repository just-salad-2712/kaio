package engine

import (
	"fmt"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// IsVolumeKind reports whether gk is a core PersistentVolume or
// PersistentVolumeClaim. KAIO never deletes these (spec 230 §5, AC10):
// it never owns them through Helm and refuses to delete them directly.
func IsVolumeKind(gk schema.GroupKind) bool {
	return gk.Group == "" && (gk.Kind == "PersistentVolume" || gk.Kind == "PersistentVolumeClaim")
}

// CheckNoVolumeOwnership refuses rendered objects through which an uninstall
// or upgrade would delete volumes: PersistentVolumes and
// PersistentVolumeClaims (Helm deletes what it owns), and StatefulSets that
// ask the controller to delete their claims (persistentVolumeClaimRetentionPolicy
// Delete).
func CheckNoVolumeOwnership(objs []*unstructured.Unstructured) error {
	for _, o := range objs {
		gvk := o.GroupVersionKind()
		if IsVolumeKind(gvk.GroupKind()) {
			return fmt.Errorf("%s %s: KAIO never owns volumes, so that uninstall cannot delete them (spec 230 AC10)", gvk.Kind, o.GetName())
		}
		if gvk.Group == "apps" && gvk.Kind == "StatefulSet" {
			for _, f := range []string{"whenDeleted", "whenScaled"} {
				if v, _, _ := unstructured.NestedString(o.Object, "spec", "persistentVolumeClaimRetentionPolicy", f); v == "Delete" {
					return fmt.Errorf("StatefulSet %s: persistentVolumeClaimRetentionPolicy.%s Delete would delete its volumes; KAIO keeps them (spec 230 AC10)", o.GetName(), f)
				}
			}
		}
	}
	return nil
}
