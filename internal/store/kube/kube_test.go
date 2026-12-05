package kube

import (
	"context"
	"errors"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	ikube "github.com/just-salad-2712/kaio/internal/kube"
	"github.com/just-salad-2712/kaio/pkg/store"
	"github.com/just-salad-2712/kaio/pkg/store/conformance"
)

const ns = "kaio-system"

func TestConformance(t *testing.T) {
	t.Parallel()
	conformance.Run(t, func(*testing.T) store.Store { return New(fake.NewClientBuilder().Build(), ns) })
}

func TestConfigMapLayout(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	s := New(c, ns)
	if err := s.Create(ctx, &store.Object{Key: "installation/demo-cluster", Data: []byte(`{"a":1}`)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, &store.Object{Key: "blob/x", Data: []byte{0xff, 0x00}}); err != nil {
		t.Fatal(err)
	}
	cm := &corev1.ConfigMap{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "kaio-installation-demo-cluster"}, cm); err != nil {
		t.Fatal(err)
	}
	if cm.Data["data"] != `{"a":1}` || cm.Labels[LabelStore] != "true" || cm.Annotations[AnnotationKey] != "installation/demo-cluster" {
		t.Fatalf("unexpected ConfigMap %+v", cm)
	}
	if o, err := s.Get(ctx, "blob/x"); err != nil || string(o.Data) != "\xff\x00" {
		t.Fatalf("binary round trip = %v, %v", o, err)
	}
	// A foreign ConfigMap with a colliding name is not an object of the store.
	foreign := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "kaio-a-b", Namespace: ns, Labels: map[string]string{LabelStore: "true"},
		Annotations: map[string]string{AnnotationKey: "a-b"}}}
	if err := c.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "a/b"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get(a/b) over a colliding name = %v", err)
	}
	if err := s.Create(ctx, &store.Object{Key: "big", Data: make([]byte, MaxSize+1)}); !errors.Is(err, store.ErrTooLarge) {
		t.Fatalf("Create too large = %v", err)
	}
}

// List of a two-segment prefix selects by LabelGroup, so it never reads
// the objects of other groups (e.g. large scan chunks).
func TestListSelectsGroup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	s := New(c, ns)
	long := store.Key("a/" + strings.Repeat("b", 63) + "/c")
	for _, k := range []store.Key{"scans/meta/1", "scans/data/1/0000", "scans/data/1/0001", long} {
		if err := s.Create(ctx, &store.Object{Key: k, Data: []byte("x")}); err != nil {
			t.Fatal(err)
		}
	}
	cm := &corev1.ConfigMap{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: Name("scans/data/1/0000")}, cm); err != nil || cm.Labels[LabelGroup] != "scans.data" {
		t.Fatalf("group label %v %v", cm.Labels, err)
	}
	// Mislabelled: in the scans.data group but keyed under scans/meta.
	odd := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: Name("scans/meta/2"), Namespace: ns,
		Labels:      map[string]string{LabelStore: "true", LabelGroup: "scans.data"},
		Annotations: map[string]string{AnnotationKey: "scans/meta/2"}}}
	if err := c.Create(ctx, odd); err != nil {
		t.Fatal(err)
	}
	for prefix, want := range map[store.Key]int{"scans/meta": 1, "scans/data": 2, "scans/data/1": 2, "scans": 4, long: 1} {
		l, err := s.List(ctx, prefix, store.ListOptions{})
		if err != nil || len(l) != want {
			t.Errorf("List(%s) = %d objects, %v; want %d", prefix, len(l), err, want)
		}
	}
}

func TestReaderIsReadOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	if err := New(c, ns).Create(ctx, &store.Object{Key: "installation/demo", Data: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	r := NewReader(ikube.NewReadClient(c), ns)
	if o, err := r.Get(ctx, "installation/demo"); err != nil || string(o.Data) != "x" {
		t.Fatalf("reader Get = %v, %v", o, err)
	}
	if l, err := r.List(ctx, "", store.ListOptions{}); err != nil || len(l) != 1 {
		t.Fatalf("reader List = %v, %v", l, err)
	}
	if err := r.Create(ctx, &store.Object{Key: "x", Data: nil}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("reader Create = %v", err)
	}
	if err := r.Update(ctx, &store.Object{Key: "x", Version: "1"}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("reader Update = %v", err)
	}
	if err := r.Delete(ctx, "x", "1"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("reader Delete = %v", err)
	}
}
