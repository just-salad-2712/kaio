package kube

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/just-salad-2712/kaio/pkg/addon"
)

func newTestClient(t *testing.T) addon.ReadClient {
	t.Helper()
	c := fake.NewClientBuilder().WithObjects(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "demo-token", Namespace: "demo"},
			StringData: map[string]string{"token": "FAKE-TOKEN-DO-NOT-USE"},
		},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "demo-config", Namespace: "demo"}},
	).Build()
	return NewReadClient(c)
}

func unstructuredOf(apiVersion, kind string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	return u
}

func unstructuredListOf(apiVersion, kind string) *unstructured.UnstructuredList {
	u := &unstructured.UnstructuredList{}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	return u
}

func metadataOf(kind string) *metav1.PartialObjectMetadata {
	m := &metav1.PartialObjectMetadata{}
	m.SetGroupVersionKind(schema.GroupVersionKind{Version: "v1", Kind: kind})
	return m
}

func metadataListOf(kind string) *metav1.PartialObjectMetadataList {
	m := &metav1.PartialObjectMetadataList{}
	m.SetGroupVersionKind(schema.GroupVersionKind{Version: "v1", Kind: kind})
	return m
}

// 200-AC5: every Secret get/list/watch is refused, whatever the object form.
func TestReadClientRefusesSecrets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rc := newTestClient(t)
	key := client.ObjectKey{Namespace: "demo", Name: "demo-token"}

	gets := map[string]client.Object{
		"typed":                     &corev1.Secret{},
		"unstructured":              unstructuredOf("v1", "Secret"),
		"unstructured lowercase":    unstructuredOf("v1", "secret"),
		"unstructured other ver":    unstructuredOf("v2", "Secret"),
		"metadata-only":             metadataOf("Secret"),
		"unstructured without kind": &unstructured.Unstructured{},
	}
	for name, obj := range gets {
		t.Run("get "+name, func(t *testing.T) {
			t.Parallel()
			err := rc.Get(ctx, key, obj)
			if err == nil {
				t.Fatal("Get succeeded")
			}
			if name != "unstructured without kind" && !errors.Is(err, ErrSecretAccess) {
				t.Fatalf("Get error = %v, want ErrSecretAccess", err)
			}
			if u, ok := obj.(*unstructured.Unstructured); ok && len(u.Object) > 2 {
				t.Fatalf("object was populated: %v", u.Object)
			}
			if s, ok := obj.(*corev1.Secret); ok && (s.Name != "" || len(s.Data)+len(s.StringData) > 0) {
				t.Fatal("secret was populated")
			}
		})
	}

	lists := map[string]client.ObjectList{
		"typed":         &corev1.SecretList{},
		"unstructured":  unstructuredListOf("v1", "SecretList"),
		"metadata-only": metadataListOf("SecretList"),
	}
	for name, list := range lists {
		t.Run("list "+name, func(t *testing.T) {
			t.Parallel()
			if err := rc.List(ctx, list); !errors.Is(err, ErrSecretAccess) {
				t.Fatalf("List error = %v, want ErrSecretAccess", err)
			}
		})
		t.Run("watch "+name, func(t *testing.T) {
			t.Parallel()
			w, err := rc.Watch(ctx, list)
			if !errors.Is(err, ErrSecretAccess) || w != nil {
				t.Fatalf("Watch = %v, %v; want nil, ErrSecretAccess", w, err)
			}
		})
	}
}

func TestReadClientReadsOtherKinds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rc := newTestClient(t)

	cm := &corev1.ConfigMap{}
	if err := rc.Get(ctx, client.ObjectKey{Namespace: "demo", Name: "demo-config"}, cm); err != nil || cm.Name != "demo-config" {
		t.Fatalf("Get ConfigMap = %v (%q)", err, cm.Name)
	}
	if err := rc.Get(ctx, client.ObjectKey{Namespace: "demo", Name: "absent"}, &corev1.ConfigMap{}); !apierrors.IsNotFound(err) {
		t.Fatalf("Get absent error = %v, want NotFound", err)
	}
	cms := &corev1.ConfigMapList{}
	if err := rc.List(ctx, cms, client.InNamespace("demo")); err != nil || len(cms.Items) != 1 {
		t.Fatalf("List ConfigMaps = %v (%d items)", err, len(cms.Items))
	}
	w, err := rc.Watch(ctx, &corev1.ConfigMapList{})
	if err != nil {
		t.Fatalf("Watch ConfigMaps: %v", err)
	}
	w.Stop()
}

// 200-AC5: the interface and the value addons receive expose no writes.
func TestReadClientHasNoWriteMethods(t *testing.T) {
	t.Parallel()
	it := reflect.TypeFor[addon.ReadClient]()
	var methods []string
	for i := range it.NumMethod() {
		methods = append(methods, it.Method(i).Name)
	}
	if want := []string{"Get", "List", "Watch"}; !slices.Equal(methods, want) {
		t.Fatalf("addon.ReadClient methods = %v, want %v", methods, want)
	}

	rc := newTestClient(t)
	if _, ok := rc.(client.Writer); ok {
		t.Error("ReadClient value implements client.Writer")
	}
	if _, ok := rc.(client.StatusClient); ok {
		t.Error("ReadClient value implements client.StatusClient")
	}
	if _, ok := rc.(client.SubResourceClientConstructor); ok {
		t.Error("ReadClient value implements client.SubResourceClientConstructor")
	}
	if _, ok := rc.(client.Client); ok {
		t.Error("ReadClient value implements client.Client")
	}
	// Exported methods of the concrete type are exactly the read methods.
	ct := reflect.TypeOf(rc)
	for i := range ct.NumMethod() {
		if n := ct.Method(i).Name; !slices.Contains(methods, n) {
			t.Errorf("concrete ReadClient exposes %s", n)
		}
	}
}

func TestIsSecretKind(t *testing.T) {
	t.Parallel()
	for gvk, want := range map[schema.GroupVersionKind]bool{
		{Version: "v1", Kind: "Secret"}:                                   true,
		{Version: "v1", Kind: "SecretList"}:                               true,
		{Version: "v1", Kind: "SECRET"}:                                   true,
		{Version: "v1", Kind: "ConfigMap"}:                                false,
		{Group: "external-secrets.io", Version: "v1", Kind: "Secret"}:     false,
		{Group: "bitnami.com", Version: "v1alpha1", Kind: "SealedSecret"}: false,
	} {
		if got := IsSecretKind(gvk); got != want {
			t.Errorf("IsSecretKind(%v) = %v, want %v", gvk, got, want)
		}
	}
}
