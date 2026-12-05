// Package lock implements the apply lock (spec 200 §4.4): a
// coordination.k8s.io Lease that admits one apply at a time per cluster.
package lock

import (
	"context"
	"fmt"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/internal/errs"
)

// LeaseName is the name of the apply lock.
const LeaseName = "kaio-apply-lock"

// Options configure Acquire.
type Options struct {
	Namespace string
	// Holder identifies the apply (e.g. kube user and host); not secret.
	Holder string
	// TTL is the apply timeout: an older lock is stale and may be taken over.
	TTL time.Duration
	// Now defaults to time.Now.
	Now func() time.Time
}

// Lock is a held apply lock.
type Lock struct {
	c     client.Client
	lease *coordinationv1.Lease
}

// Acquire takes the lock or returns E_LOCKED naming the current holder.
func Acquire(ctx context.Context, c client.Client, o Options) (*Lock, error) {
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	t := metav1.NewMicroTime(now())
	if o.TTL < time.Second || o.TTL > 24*time.Hour {
		return nil, fmt.Errorf("lock: TTL must be between 1s and 24h")
	}
	secs := int32(o.TTL / time.Second) // bounded to 86400 above

	spec := coordinationv1.LeaseSpec{HolderIdentity: &o.Holder, LeaseDurationSeconds: &secs, AcquireTime: &t, RenewTime: &t}
	lease := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: o.Namespace,
			Labels: map[string]string{"app.kubernetes.io/managed-by": "kaio", "app.kubernetes.io/part-of": "kaio"}},
		Spec: spec,
	}
	err := c.Create(ctx, lease)
	if err == nil {
		return &Lock{c: c, lease: lease}, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("lock: create lease: %w", err)
	}
	cur := &coordinationv1.Lease{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(lease), cur); err != nil {
		if apierrors.IsNotFound(err) { // released in between: let the caller retry
			return nil, locked("another apply", time.Time{})
		}
		return nil, fmt.Errorf("lock: get lease: %w", err)
	}
	if !expired(cur, now()) {
		return nil, locked(holder(cur), renewed(cur))
	}
	cur.Spec = spec // stale: take over with optimistic concurrency
	if err := c.Update(ctx, cur); err != nil {
		if apierrors.IsConflict(err) {
			return nil, locked("another apply", time.Time{})
		}
		return nil, fmt.Errorf("lock: take over stale lease: %w", err)
	}
	return &Lock{c: c, lease: cur}, nil
}

// Release deletes the lease if this apply still holds it.
func (l *Lock) Release(ctx context.Context) error {
	rv := l.lease.ResourceVersion
	err := l.c.Delete(ctx, l.lease, client.Preconditions{UID: &l.lease.UID, ResourceVersion: &rv})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("lock: release: %w", err)
	}
	return nil
}

func locked(by string, since time.Time) error {
	msg := "another kaio apply is running (held by " + by
	if !since.IsZero() {
		msg += " since " + since.UTC().Format(time.RFC3339)
	}
	return errs.New(errs.ELocked, "wait for it to finish; a lock older than the apply timeout expires automatically", "%s)", msg)
}

func holder(l *coordinationv1.Lease) string {
	if l.Spec.HolderIdentity == nil || *l.Spec.HolderIdentity == "" {
		return "unknown"
	}
	return *l.Spec.HolderIdentity
}

func renewed(l *coordinationv1.Lease) time.Time {
	if l.Spec.RenewTime != nil {
		return l.Spec.RenewTime.Time
	}
	if l.Spec.AcquireTime != nil {
		return l.Spec.AcquireTime.Time
	}
	return time.Time{}
}

func expired(l *coordinationv1.Lease, now time.Time) bool {
	t := renewed(l)
	if t.IsZero() || l.Spec.LeaseDurationSeconds == nil {
		return true
	}
	return now.After(t.Add(time.Duration(*l.Spec.LeaseDurationSeconds) * time.Second))
}
