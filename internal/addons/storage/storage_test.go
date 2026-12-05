package storage

import (
	"context"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

func ptr[T any](v T) *T { return &v }

func platform(profile v1alpha1.Profile, s *v1alpha1.StorageAddon) *v1alpha1.Platform {
	p := &v1alpha1.Platform{}
	p.Spec.Profile = profile
	s.Enabled = ptr(true)
	p.Spec.Addons.Storage = s
	return p
}

var charts = []addon.ChartRef{{Name: chartEBS}, {Name: chartLocalPath}, {Name: chartAutoresizer}}

func TestRenderByProvider(t *testing.T) {
	t.Parallel()
	tests := []struct {
		provider  string
		autoscale bool
		want      string
	}{
		{v1alpha1.StorageAWSEBS, true, "kaio-aws-ebs-csi-driver kaio-pvc-autoresizer"},
		{v1alpha1.StorageLocalPath, false, "kaio-local-path-provisioner"},
		{v1alpha1.StorageNone, true, "kaio-pvc-autoresizer"},
		{"", false, ""},
	}
	for _, tt := range tests {
		p := platform(v1alpha1.ProfileDev, &v1alpha1.StorageAddon{Provider: tt.provider, Autoscale: &v1alpha1.AutoscaleSpec{Enabled: ptr(tt.autoscale)}})
		rels, err := New().Render(context.Background(), addon.RenderInput{Config: p, Namespace: "kaio-storage", Charts: charts,
			Values: map[string]any{StorageValuesLocalPath: map[string]any{"k": "v"}}})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, r := range rels {
			names = append(names, r.Name)
			if r.Name == "kaio-local-path-provisioner" && r.Values["k"] != "v" {
				t.Errorf("local-path values not taken from %s: %v", StorageValuesLocalPath, r.Values)
			}
		}
		if got := strings.Join(names, " "); got != tt.want {
			t.Errorf("provider %q: releases = %q, want %q", tt.provider, got, tt.want)
		}
	}
	p := platform(v1alpha1.ProfileDev, &v1alpha1.StorageAddon{Provider: v1alpha1.StorageAWSEBS})
	if _, err := New().Render(context.Background(), addon.RenderInput{Config: p}); err == nil {
		t.Error("missing chart: want error")
	}
}

func wiringIn(p *v1alpha1.Platform, monitoring bool) addon.WiringInput {
	return addon.WiringInput{Config: p, Enabled: map[string]bool{Name: true, "monitoring": monitoring},
		Namespaces: map[string]string{Name: "kaio-storage", "monitoring": "monitoring"}}
}

// 230-AC7 (unit part): KAIO writes the default annotation only on its own
// classes, true on the default and false on the others.
func TestStorageClasses(t *testing.T) {
	t.Parallel()
	ebs := platform(v1alpha1.ProfileProduction, &v1alpha1.StorageAddon{
		Provider: v1alpha1.StorageAWSEBS,
		AWSEBS:   &v1alpha1.AWSEBSSpec{ServiceAccountRoleARN: "arn:aws:iam::111122223333:role/ebs-csi", KMSKeyID: "alias/demo"},
		Classes: []v1alpha1.StorageClassSpec{
			{Name: "gp3", Default: ptr(true), Parameters: map[string]string{"type": "gp3"}},
			{Name: "scratch", ReclaimPolicy: "Delete", VolumeBindingMode: "Immediate"},
		},
		Autoscale: &v1alpha1.AutoscaleSpec{Enabled: ptr(true), MaxSize: "500Gi", Classes: []string{"gp3"}},
	})
	objs, err := New().EarlyWiring(context.Background(), wiringIn(ebs, true))
	if err != nil || len(objs) != 2 {
		t.Fatalf("EarlyWiring = %d objects, %v", len(objs), err)
	}
	check := func(o *unstructured.Unstructured, path []string, want any) {
		t.Helper()
		got, _, _ := unstructured.NestedFieldNoCopy(o.Object, path...)
		if got != want {
			t.Errorf("%s %v = %v, want %v", o.GetName(), path, got, want)
		}
	}
	gp3, scratch := objs[0], objs[1]
	check(gp3, []string{"provisioner"}, EBSProvisioner)
	check(gp3, []string{"reclaimPolicy"}, "Retain")
	check(gp3, []string{"volumeBindingMode"}, "WaitForFirstConsumer")
	check(gp3, []string{"allowVolumeExpansion"}, true)
	check(gp3, []string{"parameters", "encrypted"}, "true")
	check(gp3, []string{"parameters", "kmsKeyId"}, "alias/demo")
	check(gp3, []string{"metadata", "annotations", annotationDefaultClass}, "true")
	check(gp3, []string{"metadata", "annotations", annotationResize}, "true")
	check(scratch, []string{"reclaimPolicy"}, "Delete")
	check(scratch, []string{"volumeBindingMode"}, "Immediate")
	check(scratch, []string{"metadata", "annotations", annotationDefaultClass}, "false")
	check(scratch, []string{"metadata", "annotations", annotationResize}, nil)

	local := platform(v1alpha1.ProfileDev, &v1alpha1.StorageAddon{Provider: v1alpha1.StorageLocalPath,
		Classes: []v1alpha1.StorageClassSpec{{Name: "local"}}})
	objs, _ = New().EarlyWiring(context.Background(), wiringIn(local, false))
	check(objs[0], []string{"provisioner"}, LocalPathProvisioner)
	check(objs[0], []string{"reclaimPolicy"}, "Delete")
	check(objs[0], []string{"allowVolumeExpansion"}, false)
	check(objs[0], []string{"parameters"}, nil)

	none := platform(v1alpha1.ProfileDev, &v1alpha1.StorageAddon{
		Classes: []v1alpha1.StorageClassSpec{{Name: "hostpath", Provisioner: "hostpath.csi.k8s.io"}}})
	objs, _ = New().EarlyWiring(context.Background(), wiringIn(none, false))
	check(objs[0], []string{"provisioner"}, "hostpath.csi.k8s.io")

	in := wiringIn(none, false)
	in.Enabled[Name] = false
	if objs, _ := New().EarlyWiring(context.Background(), in); objs != nil {
		t.Error("disabled storage rendered classes")
	}
}

func TestWiringLimitPolicyAndAlerts(t *testing.T) {
	t.Parallel()
	p := platform(v1alpha1.ProfileDev, &v1alpha1.StorageAddon{
		Classes:   []v1alpha1.StorageClassSpec{{Name: "a", Provisioner: "hostpath.csi.k8s.io"}, {Name: "b", Provisioner: "hostpath.csi.k8s.io"}},
		Autoscale: &v1alpha1.AutoscaleSpec{Enabled: ptr(true), MaxSize: "10Gi", Classes: []string{"a", "b"}},
	})
	objs, err := New().Wiring(context.Background(), wiringIn(p, true))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, o := range objs {
		kinds = append(kinds, o.GetKind())
	}
	if got := strings.Join(kinds, " "); got != "ValidatingAdmissionPolicy ValidatingAdmissionPolicyBinding PrometheusRule" {
		t.Fatalf("kinds = %s", got)
	}
	conds, _, _ := unstructured.NestedSlice(objs[0].Object, "spec", "matchConditions")
	if expr := conds[0].(map[string]any)["expression"].(string); !strings.Contains(expr, "['a', 'b']") {
		t.Errorf("class condition = %s", expr)
	}
	vals, _, _ := unstructured.NestedSlice(objs[0].Object, "spec", "validations")
	if expr := vals[0].(map[string]any)["expression"].(string); !strings.Contains(expr, "quantity('10Gi')") {
		t.Errorf("validation = %s", expr)
	}

	// Without monitoring and autoscale: nothing.
	p.Spec.Addons.Storage.Autoscale = nil
	if objs, _ := New().Wiring(context.Background(), wiringIn(p, false)); len(objs) != 0 {
		t.Errorf("wiring = %d objects", len(objs))
	}
}

// 230-AC8 (unit): with a foreign ebs.csi.aws.com CSIDriver, KAIO installs no
// second driver, explains why, and still renders its classes.
func TestForeignEBSDriver(t *testing.T) {
	t.Parallel()
	p := platform(v1alpha1.ProfileProduction, &v1alpha1.StorageAddon{
		Provider:  v1alpha1.StorageAWSEBS,
		AWSEBS:    &v1alpha1.AWSEBSSpec{ServiceAccountRoleARN: "arn:aws:iam::111122223333:role/ebs-csi"},
		Classes:   []v1alpha1.StorageClassSpec{{Name: "gp3"}},
		Autoscale: &v1alpha1.AutoscaleSpec{Enabled: ptr(true), MaxSize: "1Ti", Classes: []string{"gp3"}},
	})
	in := addon.RenderInput{Config: p, Charts: charts, Facts: addon.ClusterFacts{ForeignCSIDrivers: []string{EBSProvisioner}}}
	rels, err := New().Render(context.Background(), in)
	if err != nil || len(rels) != 1 || rels[0].Name != "kaio-pvc-autoresizer" {
		t.Fatalf("Render = %v, %v", rels, err)
	}
	if n := New().Notes(context.Background(), in); len(n) != 1 || !strings.Contains(n[0], "manages StorageClasses only") {
		t.Fatalf("Notes = %v", n)
	}
	if objs, _ := New().EarlyWiring(context.Background(), wiringIn(p, true)); len(objs) != 1 {
		t.Fatalf("classes = %d", len(objs))
	}
	// Another foreign driver changes nothing; neither does local-path.
	in.Facts.ForeignCSIDrivers = []string{"rancher.io/local-path"}
	if rels, _ := New().Render(context.Background(), in); len(rels) != 2 || New().Notes(context.Background(), in) != nil {
		t.Fatalf("unrelated foreign driver: %v", rels)
	}
}
