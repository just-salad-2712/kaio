package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/internal/addons/server"
	"github.com/just-salad-2712/kaio/internal/errs"
	"github.com/just-salad-2712/kaio/internal/record"
	"github.com/just-salad-2712/kaio/pkg/addon"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// ReleaseState is what the cluster knows about a Helm release.
type ReleaseState struct {
	Exists bool
	// ManagedByKAIO: the release carries KAIO's release label.
	ManagedByKAIO bool
	Status        string
	ChartVersion  string
}

// Cluster is the write-capable cluster access of the engine (applier
// identity). Addons never see it.
type Cluster interface {
	ReleaseState(ctx context.Context, namespace, name string) (ReleaseState, error)
	// Install and Upgrade wait for readiness. With dryRun they run a
	// server-side dry-run and return the object diff instead.
	Install(ctx context.Context, r addon.HelmRelease, chart []byte, dryRun bool) ([]ObjectChange, error)
	Upgrade(ctx context.Context, r addon.HelmRelease, chart []byte, dryRun bool) ([]ObjectChange, error)
	Rollback(ctx context.Context, namespace, name string) error
	Uninstall(ctx context.Context, namespace, name string) error
	// ApplyObjects server-side applies objects with field manager kaio.
	ApplyObjects(ctx context.Context, objs []*unstructured.Unstructured) error
	DeleteObjects(ctx context.Context, refs []record.ObjectRef) error
}

// Runner executes plans.
type Runner struct {
	Cluster Cluster
	// Fetch returns a digest-verified chart (artifact.Fetcher.Fetch).
	Fetch func(ctx context.Context, c addon.ChartRef) ([]byte, error)
	Store store.Store
	Audit store.AuditSink
	// Lock acquires the apply lock and returns its release function.
	Lock func(ctx context.Context) (func(context.Context) error, error)
	// Actor is the Kubernetes identity, for audit records.
	Actor       string
	KAIOVersion string
	// KeepFailed keeps a failed first install instead of uninstalling it.
	KeepFailed bool
	Now        func() time.Time
}

// Plan computes a plan. In server mode it also detects foreign releases
// (E_FOREIGN_RELEASE) and adds the object-level diff from a server-side
// dry-run; charts are digest-verified before any API call.
func (r *Runner) Plan(ctx context.Context, d *Desired, mode DiffMode) (*Plan, error) {
	rec, err := r.loadRecord(ctx, d.Platform)
	if err != nil {
		return nil, err
	}
	p, err := Diff(d, rec, mode)
	if err != nil || mode != DiffServer {
		return p, err
	}
	rels := desiredReleases(d)
	for i := range p.Releases {
		c := &p.Releases[i]
		if c.Action != Install && c.Action != Upgrade {
			continue
		}
		chart, err := r.Fetch(ctx, c.Chart)
		if err != nil {
			return nil, fmt.Errorf("plan %s: %w", c.Release, err)
		}
		st, err := r.Cluster.ReleaseState(ctx, c.Namespace, c.Release)
		if err != nil {
			return nil, fmt.Errorf("plan %s: %w", c.Release, err)
		}
		if st.Exists && !st.ManagedByKAIO {
			return nil, errs.New(errs.EForeignRelease, "KAIO does not take over existing releases in v0.1; uninstall it or disable the addon",
				"release %s/%s exists and is not managed by KAIO", c.Namespace, c.Release)
		}
		hr := rels[c.Namespace+"/"+c.Release]
		if st.Exists {
			c.Objects, err = r.Cluster.Upgrade(ctx, hr, chart, true)
		} else {
			c.Action = Install // the record is stale: the release is gone
			c.Objects, err = r.Cluster.Install(ctx, hr, chart, true)
		}
		if err != nil {
			return nil, fmt.Errorf("plan %s: dry-run: %w", c.Release, err)
		}
	}
	return p, p.seal()
}

func desiredReleases(d *Desired) map[string]addon.HelmRelease {
	m := map[string]addon.HelmRelease{}
	for _, a := range d.Addons {
		for _, rel := range a.Releases {
			m[rel.Namespace+"/"+rel.Name] = rel.HelmRelease
		}
	}
	return m
}

func (r *Runner) loadRecord(ctx context.Context, platform string) (*record.Record, error) {
	rec, err := record.Load(ctx, r.Store, platform)
	if errors.Is(err, record.ErrNoRecord) {
		return nil, nil
	}
	return rec, err
}

func (r *Runner) audit(ctx context.Context, e store.AuditEvent) {
	if r.Audit == nil {
		return
	}
	e.Actor, e.KAIOVersion = r.Actor, r.KAIOVersion
	if r.Now != nil {
		e.Time = r.Now().UTC()
	}
	_ = r.Audit.Write(ctx, e) // audit failures must not hide the apply result
}

// Apply executes p for the desired platform d under the apply lock.
// It refuses a stale plan, applies releases in order and stops at the
// first failure (rolling back that release only), then applies and prunes
// wiring and saves the installation record.
func (r *Runner) Apply(ctx context.Context, d *Desired, p *Plan) (err error) {
	if err := p.Verify(); err != nil {
		return err
	}
	if p.Empty() && p.BaseRecord != "" {
		// Nothing to change: no lock, no record update, no API writes (AC6),
		// but a stale plan is still refused.
		rec, err := r.loadRecord(ctx, d.Platform)
		if err != nil {
			return err
		}
		if err := checkFresh(d, rec, p); err != nil {
			r.audit(ctx, store.AuditEvent{Command: "apply", Platform: d.Platform, PlanHash: p.Hash, Result: store.AuditRefused, Code: string(errs.CodeOf(err))})
			return err
		}
		r.audit(ctx, store.AuditEvent{Command: "apply", Platform: d.Platform, PlanHash: p.Hash, Result: store.AuditSuccess})
		return nil
	}
	unlock, err := r.Lock(ctx)
	if err != nil {
		r.audit(ctx, store.AuditEvent{Command: "apply", Platform: d.Platform, PlanHash: p.Hash, Result: store.AuditRefused, Code: string(errs.CodeOf(err))})
		return err
	}
	defer func() {
		if uerr := unlock(context.WithoutCancel(ctx)); uerr != nil && err == nil {
			err = uerr
		}
	}()
	rec, err := r.loadRecord(ctx, d.Platform)
	if err != nil {
		return err
	}
	if rec != nil {
		if err := record.CheckDowngrade(rec, r.KAIOVersion); err != nil {
			r.audit(ctx, store.AuditEvent{Command: "apply", Platform: d.Platform, PlanHash: p.Hash, Result: store.AuditRefused, Code: string(errs.CodeOf(err))})
			return err
		}
	}
	if err := checkFresh(d, rec, p); err != nil {
		r.audit(ctx, store.AuditEvent{Command: "apply", Platform: d.Platform, PlanHash: p.Hash, Result: store.AuditRefused, Code: string(errs.CodeOf(err))})
		return err
	}
	r.audit(ctx, store.AuditEvent{Command: "apply", Platform: d.Platform, PlanHash: p.Hash, Result: store.AuditStarted})
	rels := desiredReleases(d)
	// The wiring phase runs before the built-in server, whose Certificate
	// needs the ClusterIssuers (ADR-0018), or last when there is none.
	wired := false
	applyWiring := func() error {
		wired = true
		if p.Wiring.Action == Unchanged {
			return nil
		}
		if err := r.Cluster.ApplyObjects(ctx, d.Wiring); err != nil {
			r.audit(ctx, store.AuditEvent{Command: "apply", Platform: d.Platform, PlanHash: p.Hash, Addon: "wiring", Result: store.AuditFailure})
			return fmt.Errorf("wiring: %w", err)
		}
		if err := r.Cluster.DeleteObjects(ctx, p.Wiring.Prune); err != nil {
			return fmt.Errorf("prune wiring: %w", err)
		}
		return nil
	}
	for i, c := range p.Releases {
		if c.Addon == server.Name && !wired {
			if err := applyWiring(); err != nil {
				return err
			}
		}
		if err := r.applyRelease(ctx, c, rels[c.Namespace+"/"+c.Release]); err != nil {
			r.audit(ctx, store.AuditEvent{Command: "apply", Platform: d.Platform, PlanHash: p.Hash, Result: store.AuditFailure, Code: string(errs.CodeOf(err))})
			return err
		}
		lastOfAddon := i+1 == len(p.Releases) || p.Releases[i+1].Addon != c.Addon
		if early := d.Early[c.Addon]; lastOfAddon && len(early) > 0 && p.Wiring.Action != Unchanged {
			if err := r.Cluster.ApplyObjects(ctx, early); err != nil {
				r.audit(ctx, store.AuditEvent{Command: "apply", Platform: d.Platform, PlanHash: p.Hash, Addon: c.Addon, Result: store.AuditFailure})
				return fmt.Errorf("wiring %s: %w", c.Addon, err)
			}
		}
	}
	if !wired {
		if err := applyWiring(); err != nil {
			return err
		}
	}
	nr := NewRecord(d, p, r.KAIOVersion)
	nr.AppliedAt = time.Now().UTC()
	if r.Now != nil {
		nr.AppliedAt = r.Now().UTC()
	}
	if err := record.Save(ctx, r.Store, nr); err != nil {
		return err
	}
	r.audit(ctx, store.AuditEvent{Command: "apply", Platform: d.Platform, PlanHash: p.Hash, Result: store.AuditSuccess})
	return nil
}

// checkFresh refuses a plan computed against another installation record,
// or one that no longer matches the desired platform (E_PLAN_STALE).
func checkFresh(d *Desired, rec *record.Record, p *Plan) error {
	base := ""
	if rec != nil {
		base = rec.PlanHash
	}
	stale := errs.New(errs.EPlanStale, "run kaio plan again", "the cluster or configuration changed after the plan was created")
	if base != p.BaseRecord || d.Platform != p.Platform {
		return stale
	}
	now, err := Diff(d, rec, p.DiffMode)
	if err != nil {
		return err
	}
	strip := func(cs []ReleaseChange) []ReleaseChange {
		out := make([]ReleaseChange, len(cs))
		for i, c := range cs {
			c.Objects = nil
			if c.Action == Install || c.Action == Upgrade {
				c.Action = Upgrade // server mode may turn a missing release into an install
			}
			out[i] = c
		}
		return out
	}
	if !reflect.DeepEqual(strip(now.Releases), strip(p.Releases)) || !reflect.DeepEqual(now.Wiring, p.Wiring) {
		return stale
	}
	return nil
}

func (r *Runner) applyRelease(ctx context.Context, c ReleaseChange, hr addon.HelmRelease) error {
	ev := store.AuditEvent{Command: "apply", Addon: c.Addon}
	switch c.Action {
	case Unchanged:
		return nil
	case Uninstall:
		if err := r.Cluster.Uninstall(ctx, c.Namespace, c.Release); err != nil {
			return fmt.Errorf("uninstall %s: %w", c.Release, err)
		}
		ev.Result = store.AuditSuccess
		r.audit(ctx, ev)
		return nil
	}
	chart, err := r.Fetch(ctx, c.Chart)
	if err != nil {
		return fmt.Errorf("%s: %w", c.Release, err)
	}
	st, err := r.Cluster.ReleaseState(ctx, c.Namespace, c.Release)
	if err != nil {
		return fmt.Errorf("%s: %w", c.Release, err)
	}
	if st.Exists && !st.ManagedByKAIO {
		return errs.New(errs.EForeignRelease, "KAIO does not take over existing releases in v0.1",
			"release %s/%s exists and is not managed by KAIO", c.Namespace, c.Release)
	}
	if st.Exists {
		if _, err := r.Cluster.Upgrade(ctx, hr, chart, false); err != nil {
			rbErr := r.Cluster.Rollback(ctx, c.Namespace, c.Release)
			ev.Result, ev.Code = store.AuditRollback, string(errs.EApplyFailed)
			r.audit(ctx, ev)
			return &errs.Error{Code: errs.EApplyFailed, Message: fmt.Sprintf("upgrade of %s failed and was rolled back", c.Release),
				Hint: "other addons are unchanged; see kaio status", Err: errors.Join(err, rbErr)}
		}
	} else {
		if _, err := r.Cluster.Install(ctx, hr, chart, false); err != nil {
			var cleanup error
			msg := fmt.Sprintf("install of %s failed and was uninstalled", c.Release)
			if r.KeepFailed {
				msg = fmt.Sprintf("install of %s failed (kept for inspection, --keep-failed)", c.Release)
			} else {
				cleanup = r.Cluster.Uninstall(ctx, c.Namespace, c.Release)
			}
			ev.Result, ev.Code = store.AuditFailure, string(errs.EApplyFailed)
			r.audit(ctx, ev)
			return &errs.Error{Code: errs.EApplyFailed, Message: msg, Hint: "earlier addons stay installed; fix the cause and apply again", Err: errors.Join(err, cleanup)}
		}
	}
	ev.Result = store.AuditSuccess
	r.audit(ctx, ev)
	return nil
}

// Uninstall removes every release of the platform in reverse apply order,
// deletes its wiring and its installation record (spec 001 AC6). CRDs stay.
func (r *Runner) Uninstall(ctx context.Context, platform string) (err error) {
	unlock, err := r.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if uerr := unlock(context.WithoutCancel(ctx)); uerr != nil && err == nil {
			err = uerr
		}
	}()
	rec, err := r.loadRecord(ctx, platform)
	if err != nil {
		return err
	}
	if rec == nil {
		return fmt.Errorf("platform %s is not installed (no installation record)", platform)
	}
	r.audit(ctx, store.AuditEvent{Command: "uninstall", Platform: platform, Result: store.AuditStarted})
	if err := r.Cluster.DeleteObjects(ctx, rec.Wiring); err != nil {
		return fmt.Errorf("delete wiring: %w", err)
	}
	for i := len(rec.Addons) - 1; i >= 0; i-- {
		a := rec.Addons[i]
		for j := len(a.Releases) - 1; j >= 0; j-- {
			rel := a.Releases[j]
			if err := r.Cluster.Uninstall(ctx, rel.Namespace, rel.Name); err != nil {
				r.audit(ctx, store.AuditEvent{Command: "uninstall", Platform: platform, Addon: a.Name, Result: store.AuditFailure})
				return fmt.Errorf("uninstall %s: %w", rel.Name, err)
			}
		}
		r.audit(ctx, store.AuditEvent{Command: "uninstall", Platform: platform, Addon: a.Name, Result: store.AuditSuccess})
	}
	o, err := r.Store.Get(ctx, record.Key(platform))
	if err == nil {
		err = r.Store.Delete(ctx, o.Key, o.Version)
	}
	if err != nil {
		return fmt.Errorf("delete installation record: %w", err)
	}
	r.audit(ctx, store.AuditEvent{Command: "uninstall", Platform: platform, Result: store.AuditSuccess})
	return nil
}
