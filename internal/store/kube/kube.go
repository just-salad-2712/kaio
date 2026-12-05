// Package kube is the Kubernetes Store backend (ADR-0005): each object is a
// ConfigMap in the KAIO system namespace. The key "installation/demo"
// maps to the ConfigMap "kaio-installation-demo".
package kube

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/pkg/addon"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// Labels and annotations on store ConfigMaps.
const (
	LabelStore = "kaio.io/store"
	// LabelGroup holds the first two key segments, so List can select a
	// prefix on the API server instead of reading every object (scan
	// chunks are large).
	LabelGroup    = "kaio.io/store-group"
	AnnotationKey = "kaio.io/store-key"
	dataKey       = "data"
	// MaxSize keeps objects well below the 1 MiB ConfigMap limit.
	MaxSize  = 900 << 10
	pageSize = 500
)

// ErrReadOnly is returned by writes on a store opened with NewReader.
var ErrReadOnly = errors.New("store: read-only")

// Store is a store.Store over ConfigMaps in one namespace.
type Store struct {
	r  addon.ReadClient
	w  client.Writer // nil when read-only
	ns string
}

var _ store.Store = (*Store)(nil)

// New returns a read-write store (applier identity).
func New(c client.WithWatch, namespace string) *Store {
	return &Store{r: c, w: c, ns: namespace}
}

// NewReader returns a read-only store over a ReadClient (kaio-reader
// identity; spec 200 §4.4 read paths).
func NewReader(rc addon.ReadClient, namespace string) *Store {
	return &Store{r: rc, ns: namespace}
}

// Name returns the ConfigMap name of key.
func Name(key store.Key) string { return "kaio-" + strings.ReplaceAll(string(key), "/", "-") }

// group is the LabelGroup value of key: its first two segments joined by
// a dot, or their hash when that is longer than a label value may be.
func group(key store.Key) string {
	segs := strings.SplitN(string(key), "/", 3)
	g := strings.Join(segs[:min(2, len(segs))], ".")
	if len(g) > 63 {
		sum := sha256.Sum256([]byte(g))
		g = "h-" + hex.EncodeToString(sum[:16])
	}
	return g
}

func (s *Store) toConfigMap(o *store.Object) *corev1.ConfigMap {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name: Name(o.Key), Namespace: s.ns, ResourceVersion: o.Version,
			Labels: map[string]string{
				LabelStore: "true", LabelGroup: group(o.Key), "app.kubernetes.io/managed-by": "kaio", "app.kubernetes.io/part-of": "kaio",
			},
			Annotations: map[string]string{AnnotationKey: string(o.Key)},
		},
	}
	if utf8.Valid(o.Data) {
		cm.Data = map[string]string{dataKey: string(o.Data)}
	} else {
		cm.BinaryData = map[string][]byte{dataKey: o.Data}
	}
	return cm
}

func fromConfigMap(cm *corev1.ConfigMap) (store.Object, bool) {
	k := store.Key(cm.Annotations[AnnotationKey])
	if cm.Labels[LabelStore] != "true" || k.Validate() != nil || Name(k) != cm.Name {
		return store.Object{}, false
	}
	o := store.Object{Key: k, Version: cm.ResourceVersion}
	if d, ok := cm.Data[dataKey]; ok {
		o.Data = []byte(d)
	} else {
		o.Data = slices.Clone(cm.BinaryData[dataKey])
	}
	return o, true
}

func check(o *store.Object) error {
	if err := o.Key.Validate(); err != nil {
		return err
	}
	if len(Name(o.Key)) > 253 {
		return fmt.Errorf("store: key %q is too long for a ConfigMap name", o.Key)
	}
	if len(o.Data) > MaxSize {
		return store.ErrTooLarge
	}
	return nil
}

func translate(err error) error {
	switch {
	case err == nil:
		return nil
	case apierrors.IsNotFound(err):
		return store.ErrNotFound
	case apierrors.IsAlreadyExists(err):
		return store.ErrExists
	case apierrors.IsConflict(err):
		return store.ErrConflict
	}
	return fmt.Errorf("store: %w", err)
}

// Get implements store.Store.
func (s *Store) Get(ctx context.Context, key store.Key) (*store.Object, error) {
	if err := key.Validate(); err != nil {
		return nil, err
	}
	cm := &corev1.ConfigMap{}
	if err := s.r.Get(ctx, client.ObjectKey{Namespace: s.ns, Name: Name(key)}, cm); err != nil {
		return nil, translate(err)
	}
	o, ok := fromConfigMap(cm)
	if !ok || o.Key != key {
		return nil, store.ErrNotFound
	}
	return &o, nil
}

// List implements store.Store; it pages through the namespace.
func (s *Store) List(ctx context.Context, prefix store.Key, opts store.ListOptions) ([]store.Object, error) {
	var out []store.Object
	sel := client.MatchingLabels{LabelStore: "true"}
	if strings.Count(string(prefix), "/") >= 1 {
		sel[LabelGroup] = group(prefix)
	}
	cont := ""
	for {
		l := &corev1.ConfigMapList{}
		err := s.r.List(ctx, l, client.InNamespace(s.ns), sel,
			client.Limit(pageSize), client.Continue(cont))
		if err != nil {
			return nil, translate(err)
		}
		for i := range l.Items {
			if o, ok := fromConfigMap(&l.Items[i]); ok && o.Key.HasPrefix(prefix) {
				out = append(out, o)
			}
		}
		if cont = l.Continue; cont == "" {
			break
		}
	}
	slices.SortFunc(out, func(a, b store.Object) int { return strings.Compare(string(a.Key), string(b.Key)) })
	if opts.Limit > 0 && len(out) > opts.Limit {
		out = out[:opts.Limit]
	}
	return out, nil
}

// Create implements store.Store.
func (s *Store) Create(ctx context.Context, obj *store.Object) error {
	if err := check(obj); err != nil {
		return err
	}
	if s.w == nil {
		return ErrReadOnly
	}
	cm := s.toConfigMap(&store.Object{Key: obj.Key, Data: obj.Data})
	if err := s.w.Create(ctx, cm); err != nil {
		return translate(err)
	}
	obj.Version = cm.ResourceVersion
	return nil
}

// Update implements store.Store.
func (s *Store) Update(ctx context.Context, obj *store.Object) error {
	if err := check(obj); err != nil {
		return err
	}
	if s.w == nil {
		return ErrReadOnly
	}
	if obj.Version == "" {
		return store.ErrConflict
	}
	if _, err := s.Get(ctx, obj.Key); err != nil {
		return err
	}
	cm := s.toConfigMap(obj)
	if err := s.w.Update(ctx, cm); err != nil {
		return translate(err)
	}
	obj.Version = cm.ResourceVersion
	return nil
}

// Delete implements store.Store.
func (s *Store) Delete(ctx context.Context, key store.Key, version string) error {
	if err := key.Validate(); err != nil {
		return err
	}
	if s.w == nil {
		return ErrReadOnly
	}
	cur, err := s.Get(ctx, key)
	if err != nil {
		return err
	}
	if cur.Version != version {
		return store.ErrConflict
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: Name(key), Namespace: s.ns}}
	return translate(s.w.Delete(ctx, cm, client.Preconditions{ResourceVersion: &version}))
}

// Watch implements store.Store.
func (s *Store) Watch(ctx context.Context, prefix store.Key) (<-chan store.Event, error) {
	w, err := s.r.Watch(ctx, &corev1.ConfigMapList{}, client.InNamespace(s.ns), client.MatchingLabels{LabelStore: "true"})
	if err != nil {
		return nil, translate(err)
	}
	out := make(chan store.Event)
	go func() {
		defer close(out)
		defer w.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, open := <-w.ResultChan():
				if !open {
					return
				}
				cm, ok := ev.Object.(*corev1.ConfigMap)
				if !ok {
					continue
				}
				o, ok := fromConfigMap(cm)
				if !ok || !o.Key.HasPrefix(prefix) {
					continue
				}
				t := map[watch.EventType]store.EventType{watch.Added: store.Added, watch.Modified: store.Modified, watch.Deleted: store.Deleted}[ev.Type]
				if t == "" {
					continue
				}
				select {
				case out <- store.Event{Type: t, Object: o}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}
