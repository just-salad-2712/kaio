// Package kube holds KAIO's Kubernetes client plumbing (ADR-0012).
package kube

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	"github.com/just-salad-2712/kaio/pkg/addon"
)

// ErrSecretAccess is returned for every attempt to read a Secret through a
// ReadClient. KAIO never reads Secret contents (CLAUDE.md invariant,
// spec 400).
var ErrSecretAccess = errors.New("kaio: reading Secrets is not allowed")

// reader is the subset of a controller-runtime client a ReadClient needs.
type reader interface {
	client.Reader
	Watch(ctx context.Context, list client.ObjectList, opts ...client.ListOption) (watch.Interface, error)
	Scheme() *runtime.Scheme
}

// readClient wraps a client and keeps its write methods out of reach:
// the wrapped value is unexported and only the read methods are forwarded.
type readClient struct {
	c reader
}

var _ addon.ReadClient = readClient{}

// NewReadClient returns a read-only, Secret-refusing view of c.
func NewReadClient(c client.WithWatch) addon.ReadClient {
	return readClient{c: c}
}

func (r readClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := r.refuseSecret(obj); err != nil {
		return err
	}
	return wrap(r.c.Get(ctx, key, obj, opts...))
}

func (r readClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if err := r.refuseSecret(list); err != nil {
		return err
	}
	return wrap(r.c.List(ctx, list, opts...))
}

func (r readClient) Watch(ctx context.Context, list client.ObjectList, opts ...client.ListOption) (watch.Interface, error) {
	if err := r.refuseSecret(list); err != nil {
		return nil, err
	}
	w, err := r.c.Watch(ctx, list, opts...)
	return w, wrap(err)
}

// refuseSecret fails closed: an object whose kind cannot be determined is
// refused too.
func (r readClient) refuseSecret(obj runtime.Object) error {
	gvk, err := apiutil.GVKForObject(obj, r.c.Scheme())
	if err != nil {
		return fmt.Errorf("kaio: cannot determine the kind of %T: %w", obj, err)
	}
	if IsSecretKind(gvk) {
		return ErrSecretAccess
	}
	return nil
}

// IsSecretKind reports whether gvk is a core Secret or SecretList, in any
// version. Kinds are compared case-insensitively to fail closed against
// REST mappers that normalize case.
func IsSecretKind(gvk schema.GroupVersionKind) bool {
	return gvk.Group == "" && (strings.EqualFold(gvk.Kind, "Secret") || strings.EqualFold(gvk.Kind, "SecretList"))
}

// wrap keeps API errors inspectable (apierrors.IsNotFound) while adding
// context for wrapcheck.
func wrap(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("kube read: %w", err)
}
