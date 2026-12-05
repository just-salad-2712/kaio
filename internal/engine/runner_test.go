package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/internal/errs"
	"github.com/just-salad-2712/kaio/internal/record"
	"github.com/just-salad-2712/kaio/pkg/addon"
	"github.com/just-salad-2712/kaio/pkg/store"
	"github.com/just-salad-2712/kaio/pkg/store/memory"
)

type fakeCluster struct {
	mu       sync.Mutex
	releases map[string]ReleaseState
	calls    []string
	fail     map[string]bool // "install:<name>", "upgrade:<name>"
	wiring   map[string]bool
}

func newFakeCluster() *fakeCluster {
	return &fakeCluster{releases: map[string]ReleaseState{}, fail: map[string]bool{}, wiring: map[string]bool{}}
}

func (f *fakeCluster) call(s string) { f.mu.Lock(); f.calls = append(f.calls, s); f.mu.Unlock() }

func (f *fakeCluster) ReleaseState(_ context.Context, ns, name string) (ReleaseState, error) {
	return f.releases[ns+"/"+name], nil
}

func (f *fakeCluster) Install(_ context.Context, r addon.HelmRelease, chart []byte, dry bool) ([]ObjectChange, error) {
	if dry {
		return []ObjectChange{{Action: "create", Kind: "Deployment", Namespace: r.Namespace, Name: r.Name}}, nil
	}
	f.call("install:" + r.Name)
	if string(chart) != "chart:"+r.Chart.Digest {
		return nil, errors.New("wrong chart bytes")
	}
	f.releases[r.Namespace+"/"+r.Name] = ReleaseState{Exists: true, ManagedByKAIO: true, Status: "deployed"}
	if f.fail["install:"+r.Name] {
		f.releases[r.Namespace+"/"+r.Name] = ReleaseState{Exists: true, ManagedByKAIO: true, Status: "failed"}
		return nil, errors.New("timed out waiting for readiness")
	}
	return nil, nil
}

func (f *fakeCluster) Upgrade(_ context.Context, r addon.HelmRelease, _ []byte, dry bool) ([]ObjectChange, error) {
	if dry {
		return []ObjectChange{{Action: "update", Kind: "Deployment", Namespace: r.Namespace, Name: r.Name}}, nil
	}
	f.call("upgrade:" + r.Name)
	if f.fail["upgrade:"+r.Name] {
		return nil, errors.New("timed out waiting for readiness")
	}
	return nil, nil
}

func (f *fakeCluster) Rollback(_ context.Context, _, name string) error {
	f.call("rollback:" + name)
	return nil
}

func (f *fakeCluster) Uninstall(_ context.Context, ns, name string) error {
	f.call("uninstall:" + name)
	delete(f.releases, ns+"/"+name)
	return nil
}

func (f *fakeCluster) ApplyObjects(_ context.Context, objs []*unstructured.Unstructured) error {
	for _, o := range objs {
		f.wiring[o.GetKind()+"/"+o.GetName()] = true
	}
	f.call(fmt.Sprintf("wiring:%d", len(objs)))
	return nil
}

func (f *fakeCluster) DeleteObjects(_ context.Context, refs []record.ObjectRef) error {
	for _, r := range refs {
		delete(f.wiring, r.Kind+"/"+r.Name)
	}
	if len(refs) > 0 {
		f.call(fmt.Sprintf("prune:%d", len(refs)))
	}
	return nil
}

type auditLog struct{ events []store.AuditEvent }

func (a *auditLog) Write(_ context.Context, e store.AuditEvent) error {
	a.events = append(a.events, e)
	return nil
}

func (a *auditLog) results() string {
	var s []string
	for _, e := range a.events {
		r := string(e.Result)
		if e.Addon != "" {
			r = e.Addon + "=" + r
		}
		s = append(s, r)
	}
	return strings.Join(s, " ")
}

func newRunner(c *fakeCluster) (*Runner, *auditLog, *int) {
	a := &auditLog{}
	locks := 0
	return &Runner{
		Cluster: c,
		Fetch:   func(_ context.Context, ref addon.ChartRef) ([]byte, error) { return []byte("chart:" + ref.Digest), nil },
		Store:   memory.New(),
		Audit:   a,
		Lock: func(context.Context) (func(context.Context) error, error) {
			locks++
			return func(context.Context) error { locks--; return nil }, nil
		},
		Actor: "system:serviceaccount:ci:kaio", KAIOVersion: "v0.1.0",
	}, a, &locks
}

const twoAddons = head + "    cert-manager:\n      enabled: true\n      issuers: [{name: selfsigned, selfSigned: {}}]\n    keda: {enabled: true}\n"

func TestApplyLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := newFakeCluster()
	r, audit, locks := newRunner(c)
	d := render(t, twoAddons)

	p, err := r.Plan(ctx, d, DiffServer)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Releases[0].Objects) != 1 || p.Verify() != nil {
		t.Fatalf("server plan: %+v", p.Releases[0])
	}
	if err := r.Apply(ctx, d, p); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.calls, " "); got != "install:kaio-cert-manager install:kaio-keda wiring:1" {
		t.Fatalf("calls = %s", got)
	}
	if *locks != 0 {
		t.Fatal("lock not released")
	}
	if got := audit.results(); got != "started cert-manager=success keda=success success" {
		t.Fatalf("audit = %s", got)
	}
	if audit.events[0].Actor == "" || audit.events[0].KAIOVersion != "v0.1.0" {
		t.Fatalf("audit identity: %+v", audit.events[0])
	}

	// 001-AC2 / 200-AC6: a second plan is empty and apply changes nothing.
	p2, err := r.Plan(ctx, d, DiffServer)
	if err != nil || !p2.Empty() {
		t.Fatalf("second plan: %v %s", err, actions(p2))
	}
	c.calls = nil
	saved, _ := r.Store.Get(ctx, record.Key("demo-cluster"))
	r.Lock = nil // an empty plan must not even take the lock
	if err := r.Apply(ctx, d, p2); err != nil || len(c.calls) != 0 {
		t.Fatalf("re-apply: %v %v", err, c.calls)
	}
	if again, _ := r.Store.Get(ctx, record.Key("demo-cluster")); again.Version != saved.Version {
		t.Fatal("empty apply rewrote the record")
	}
	r.Lock = func(context.Context) (func(context.Context) error, error) {
		return func(context.Context) error { return nil }, nil
	}

	// The old plan is now stale (AC13).
	if err := r.Apply(ctx, d, p); errs.CodeOf(err) != errs.EPlanStale {
		t.Fatalf("stale plan: %v", err)
	}

	// An empty plan is stale too once the platform changed after it.
	dKeda := render(t, head+"    cert-manager:\n      enabled: true\n      issuers: [{name: selfsigned, selfSigned: {}}]\n    keda: {enabled: true, values: {replicaCount: 3}}\n")
	if err := r.Apply(ctx, dKeda, must(r.Plan(ctx, dKeda, DiffClient))); err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, d, p2); errs.CodeOf(err) != errs.EPlanStale {
		t.Fatalf("stale empty plan: %v", err)
	}
	if err := r.Apply(ctx, d, must(r.Plan(ctx, d, DiffClient))); err != nil {
		t.Fatal(err)
	}

	// Disable keda and drop the issuer: keda uninstalled, wiring pruned.
	d2 := render(t, head+"    cert-manager: {enabled: true}\n    keda: {enabled: false}\n")
	p3, err := r.Plan(ctx, d2, DiffServer)
	if err != nil {
		t.Fatal(err)
	}
	c.calls = nil
	if err := r.Apply(ctx, d2, p3); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.calls, " "); got != "uninstall:kaio-keda wiring:0 prune:1" {
		t.Fatalf("calls = %s", got)
	}

	// 001-AC6: uninstall in reverse order and delete the record.
	c.calls = nil
	if err := r.Uninstall(ctx, "demo-cluster"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.calls, " "); got != "uninstall:kaio-cert-manager" {
		t.Fatalf("calls = %s", got)
	}
	if _, err := record.Load(ctx, r.Store, "demo-cluster"); !errors.Is(err, record.ErrNoRecord) {
		t.Fatalf("record not deleted: %v", err)
	}
	if err := r.Uninstall(ctx, "demo-cluster"); err == nil {
		t.Fatal("second uninstall succeeded")
	}
}

func TestApplyStalePlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, audit, _ := newRunner(newFakeCluster())
	d := render(t, twoAddons)
	p, err := r.Plan(ctx, d, DiffClient)
	if err != nil {
		t.Fatal(err)
	}
	// The configuration changed after the plan was made.
	d2 := render(t, head+"    cert-manager: {enabled: true}\n    keda: {enabled: true, values: {replicaCount: 2}}\n")
	if err := r.Apply(ctx, d2, p); errs.CodeOf(err) != errs.EPlanStale {
		t.Fatalf("got %v", err)
	}
	if got := audit.results(); got != "refused" {
		t.Fatalf("audit = %s", got)
	}
	// An edited plan fails verification.
	p.Releases[0].Action = Unchanged
	if err := r.Apply(ctx, d, p); err == nil {
		t.Fatal("tampered plan applied")
	}
}

func TestApplyFailures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("failed first install is uninstalled and stops the apply", func(t *testing.T) {
		t.Parallel()
		c := newFakeCluster()
		c.fail["install:kaio-cert-manager"] = true
		r, audit, locks := newRunner(c)
		d := render(t, twoAddons)
		err := r.Apply(ctx, d, must(r.Plan(ctx, d, DiffClient)))
		if errs.CodeOf(err) != errs.EApplyFailed {
			t.Fatalf("got %v", err)
		}
		if got := strings.Join(c.calls, " "); got != "install:kaio-cert-manager uninstall:kaio-cert-manager" {
			t.Fatalf("calls = %s", got)
		}
		if got := audit.results(); got != "started cert-manager=failure failure" || *locks != 0 {
			t.Fatalf("audit = %s locks=%d", got, *locks)
		}
		if _, err := record.Load(ctx, r.Store, "demo-cluster"); !errors.Is(err, record.ErrNoRecord) {
			t.Fatal("record saved after failure")
		}
	})

	t.Run("keep failed", func(t *testing.T) {
		t.Parallel()
		c := newFakeCluster()
		c.fail["install:kaio-keda"] = true
		r, _, _ := newRunner(c)
		r.KeepFailed = true
		d := render(t, twoAddons)
		err := r.Apply(ctx, d, must(r.Plan(ctx, d, DiffClient)))
		if errs.CodeOf(err) != errs.EApplyFailed || !strings.Contains(err.Error(), "--keep-failed") {
			t.Fatalf("got %v", err)
		}
		if got := strings.Join(c.calls, " "); got != "install:kaio-cert-manager install:kaio-keda" {
			t.Fatalf("calls = %s", got)
		}
	})

	t.Run("failed upgrade is rolled back", func(t *testing.T) {
		t.Parallel()
		c := newFakeCluster()
		r, audit, _ := newRunner(c)
		d := render(t, twoAddons)
		if err := r.Apply(ctx, d, must(r.Plan(ctx, d, DiffClient))); err != nil {
			t.Fatal(err)
		}
		d2 := render(t, head+"    cert-manager:\n      enabled: true\n      issuers: [{name: selfsigned, selfSigned: {}}]\n    keda: {enabled: true, values: {replicaCount: 2}}\n")
		c.fail["upgrade:kaio-keda"], c.calls, audit.events = true, nil, nil
		err := r.Apply(ctx, d2, must(r.Plan(ctx, d2, DiffClient)))
		if errs.CodeOf(err) != errs.EApplyFailed {
			t.Fatalf("got %v", err)
		}
		if got := strings.Join(c.calls, " "); got != "upgrade:kaio-keda rollback:kaio-keda" {
			t.Fatalf("calls = %s", got)
		}
		if got := audit.results(); got != "started keda=rollback failure" {
			t.Fatalf("audit = %s", got)
		}
	})

	t.Run("foreign release", func(t *testing.T) {
		t.Parallel()
		c := newFakeCluster()
		c.releases["keda/kaio-keda"] = ReleaseState{Exists: true}
		r, _, _ := newRunner(c)
		d := render(t, twoAddons)
		if _, err := r.Plan(ctx, d, DiffServer); errs.CodeOf(err) != errs.EForeignRelease {
			t.Fatalf("plan: %v", err)
		}
		err := r.Apply(ctx, d, must(r.Plan(ctx, d, DiffClient)))
		if errs.CodeOf(err) != errs.EForeignRelease {
			t.Fatalf("apply: %v", err)
		}
	})

	t.Run("locked", func(t *testing.T) {
		t.Parallel()
		r, audit, _ := newRunner(newFakeCluster())
		r.Lock = func(context.Context) (func(context.Context) error, error) {
			return nil, errs.New(errs.ELocked, "", "held by someone")
		}
		d := render(t, twoAddons)
		if err := r.Apply(ctx, d, must(r.Plan(ctx, d, DiffClient))); errs.CodeOf(err) != errs.ELocked {
			t.Fatalf("got %v", err)
		}
		if audit.results() != "refused" {
			t.Fatalf("audit = %s", audit.results())
		}
	})

	t.Run("downgrade", func(t *testing.T) {
		t.Parallel()
		r, _, _ := newRunner(newFakeCluster())
		d := render(t, twoAddons)
		if err := r.Apply(ctx, d, must(r.Plan(ctx, d, DiffClient))); err != nil {
			t.Fatal(err)
		}
		r.KAIOVersion = "v0.0.9"
		d2 := render(t, head+"    cert-manager: {enabled: true}\n    keda: {enabled: false}\n")
		if err := r.Apply(ctx, d2, must(r.Plan(ctx, d2, DiffClient))); errs.CodeOf(err) != errs.EKAIODowngrade {
			t.Fatalf("got %v", err)
		}
	})
}

// Spec 200 §4.2 (EarlyWirer): storage's StorageClasses are applied right
// after the storage releases, before monitoring installs and may create
// PVCs; the final wiring phase applies them again with everything else.
func TestApplyEarlyWiring(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := newFakeCluster()
	r, _, _ := newRunner(c)
	d := render(t, head+`    monitoring: {enabled: true}
    storage:
      enabled: true
      provider: local-path
      classes: [{name: local, default: true}]
`)
	if err := r.Apply(ctx, d, must(r.Plan(ctx, d, DiffClient))); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.calls, " "); got != "install:kaio-local-path-provisioner wiring:1 install:kaio-monitoring wiring:2" {
		t.Fatalf("calls = %s", got)
	}
	if !c.wiring["StorageClass/local"] || !c.wiring["PrometheusRule/kaio-storage"] {
		t.Fatalf("wiring = %v", c.wiring)
	}
}

// ADR-0018: the server's Certificate needs the ClusterIssuers, so the
// wiring phase runs before the server release.
func TestApplyWiringBeforeServer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := newFakeCluster()
	r, _, _ := newRunner(c)
	cfg := head + "    cert-manager:\n      enabled: true\n      defaultIssuer: selfsigned\n      issuers: [{name: selfsigned, selfSigned: {}}]\n" +
		"  server:\n    enabled: true\n    image: registry.example.com/kaio@sha256:" + strings.Repeat("ab", 32) +
		"\n    tls: {certManager: true}\n    auth: {allowedGroups: [platform-team]}\n"
	d := render(t, cfg)
	p, err := r.Plan(ctx, d, DiffServer)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, d, p); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.calls, " "); got != "install:kaio-cert-manager wiring:1 install:kaio-server" {
		t.Fatalf("calls = %s", got)
	}
}
