// Package helm implements the engine's Cluster interface with the Helm v4
// SDK (ADR-0012) and controller-runtime server-side apply. It runs with the
// applier identity only; read paths never use it.
package helm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	chartv2 "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/kube"
	ri "helm.sh/helm/v4/pkg/release"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/just-salad-2712/kaio/internal/engine"
	"github.com/just-salad-2712/kaio/internal/errs"
	"github.com/just-salad-2712/kaio/internal/images"
	"github.com/just-salad-2712/kaio/internal/record"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// DefaultTimeout is the readiness timeout of one release (spec 200 §4.3).
const DefaultTimeout = 5 * time.Minute

// Executor implements engine.Cluster.
type Executor struct {
	// Config returns the Helm configuration for a release namespace.
	Config func(namespace string) (*action.Configuration, error)
	// Client is the applier client used for CRDs, wiring and pruning.
	Client   client.Client
	Platform string
	Timeout  time.Duration
	// Refresh, when set, drops cached API discovery after new CRDs are
	// established, so Helm maps their kinds.
	Refresh func()
}

var _ engine.Cluster = (*Executor)(nil)

// ConfigFromGetter returns a Config function backed by a kubeconfig getter.
// Release state is stored by Helm in Secrets of the release namespace.
func ConfigFromGetter(g genericclioptions.RESTClientGetter) func(string) (*action.Configuration, error) {
	return func(ns string) (*action.Configuration, error) {
		cfg := action.NewConfiguration(action.ConfigurationSetLogger(slog.NewTextHandler(io.Discard, nil)))
		if err := cfg.Init(g, ns, "secret"); err != nil {
			return nil, fmt.Errorf("helm init: %w", err)
		}
		return cfg, nil
	}
}

func (e *Executor) timeout() time.Duration {
	if e.Timeout > 0 {
		return e.Timeout
	}
	return DefaultTimeout
}

func (e *Executor) labels() map[string]string {
	return map[string]string{engine.LabelManagedBy: engine.ManagedBy, engine.LabelPlatform: e.Platform}
}

func (e *Executor) get(ns, name string) (*release.Release, error) {
	cfg, err := e.Config(ns)
	if err != nil {
		return nil, err
	}
	r, err := action.NewGet(cfg).Run(name)
	if err != nil {
		return nil, fmt.Errorf("get release %s/%s: %w", ns, name, err)
	}
	rel, ok := r.(*release.Release)
	if !ok {
		return nil, fmt.Errorf("release %s/%s: unsupported release type %T", ns, name, r)
	}
	return rel, nil
}

// ReleaseState implements engine.Cluster.
func (e *Executor) ReleaseState(_ context.Context, ns, name string) (engine.ReleaseState, error) {
	rel, err := e.get(ns, name)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return engine.ReleaseState{}, nil
	}
	if err != nil {
		return engine.ReleaseState{}, err
	}
	st := engine.ReleaseState{Exists: true, ManagedByKAIO: rel.Labels[engine.LabelManagedBy] == engine.ManagedBy}
	if rel.Info != nil {
		st.Status = rel.Info.Status.String()
	}
	if rel.Chart != nil && rel.Chart.Metadata != nil {
		st.ChartVersion = rel.Chart.Metadata.Version
	}
	return st, nil
}

func load(chart []byte) (*chartv2.Chart, error) {
	ch, err := loader.LoadArchive(bytes.NewReader(chart))
	if err != nil {
		return nil, fmt.Errorf("load chart: %w", err)
	}
	return ch, nil
}

// Install implements engine.Cluster: CRDs of crds/ first (server-side
// apply), then the release with server-side apply, waiting for readiness.
func (e *Executor) Install(ctx context.Context, r addon.HelmRelease, chart []byte, dryRun bool) ([]engine.ObjectChange, error) {
	e.refresh() // CRDs installed by earlier releases (e.g. kyverno before kyverno-policies)
	ch, err := load(chart)
	if err != nil {
		return nil, err
	}
	crds, err := e.applyCRDs(ctx, ch, dryRun)
	if err != nil {
		return nil, err
	}
	cfg, err := e.Config(r.Namespace)
	if err != nil {
		return nil, err
	}
	i := action.NewInstall(cfg)
	i.ReleaseName, i.Namespace, i.CreateNamespace = r.Name, r.Namespace, true
	i.ServerSideApply, i.SkipCRDs = true, true
	i.WaitStrategy, i.WaitForJobs, i.Timeout = kube.StatusWatcherStrategy, true, e.timeout()
	i.Labels, i.PostRenderer = e.labels(), labeler{labels: map[string]string{engine.LabelPlatform: e.Platform}, images: r.Images}
	if dryRun {
		i.DryRunStrategy = action.DryRunServer
	}
	var rel ri.Releaser
	err = retryWebhook(ctx, WebhookWait, func(ctx context.Context) error {
		var err error
		rel, err = i.RunWithContext(ctx, ch, r.Values)
		// A failed attempt leaves a failed release behind: the next attempt
		// replaces it.
		i.Replace = true
		return err //nolint:wrapcheck // wrapped below
	})
	if dryRun && missingKinds(err) {
		// The chart uses kinds whose CRDs another addon (or this chart's
		// crds/) installs during apply: render client-side instead.
		i.DryRunStrategy = action.DryRunClient
		rel, err = i.RunWithContext(ctx, ch, r.Values)
	}
	if err != nil {
		return nil, fmt.Errorf("install %s: %w", r.Name, err)
	}
	if !dryRun {
		return nil, nil
	}
	nrel, ok := rel.(*release.Release)
	if !ok {
		return nil, fmt.Errorf("install %s: unsupported release type %T", r.Name, rel)
	}
	changes, err := e.diffManifests(r.Namespace, "", nrel.Manifest)
	return append(crds, changes...), err
}

// Upgrade implements engine.Cluster.
func (e *Executor) Upgrade(ctx context.Context, r addon.HelmRelease, chart []byte, dryRun bool) ([]engine.ObjectChange, error) {
	e.refresh() // CRDs installed by earlier releases (e.g. kyverno before kyverno-policies)
	ch, err := load(chart)
	if err != nil {
		return nil, err
	}
	crds, err := e.applyCRDs(ctx, ch, dryRun)
	if err != nil {
		return nil, err
	}
	var old string
	if dryRun {
		cur, err := e.get(r.Namespace, r.Name)
		if err != nil {
			return nil, err
		}
		old = cur.Manifest
	}
	cfg, err := e.Config(r.Namespace)
	if err != nil {
		return nil, err
	}
	u := action.NewUpgrade(cfg)
	u.Namespace, u.ServerSideApply, u.SkipCRDs = r.Namespace, "true", true
	u.WaitStrategy, u.WaitForJobs, u.Timeout = kube.StatusWatcherStrategy, true, e.timeout()
	u.Labels, u.PostRenderer, u.MaxHistory = e.labels(), labeler{labels: map[string]string{engine.LabelPlatform: e.Platform}, images: r.Images}, 10
	if dryRun {
		u.DryRunStrategy = action.DryRunServer
	}
	rel, err := u.RunWithContext(ctx, r.Name, ch, r.Values)
	if dryRun && missingKinds(err) {
		u.DryRunStrategy = action.DryRunClient
		rel, err = u.RunWithContext(ctx, r.Name, ch, r.Values)
	}
	if err != nil {
		return nil, fmt.Errorf("upgrade %s: %w", r.Name, err)
	}
	if !dryRun {
		return nil, nil
	}
	nrel, ok := rel.(*release.Release)
	if !ok {
		return nil, fmt.Errorf("upgrade %s: unsupported release type %T", r.Name, rel)
	}
	changes, err := e.diffManifests(r.Namespace, old, nrel.Manifest)
	return append(crds, changes...), err
}

// Rollback implements engine.Cluster: back to the previous revision.
func (e *Executor) Rollback(_ context.Context, ns, name string) error {
	cfg, err := e.Config(ns)
	if err != nil {
		return err
	}
	rb := action.NewRollback(cfg)
	rb.WaitStrategy, rb.Timeout, rb.ServerSideApply, rb.CleanupOnFail = kube.StatusWatcherStrategy, e.timeout(), "auto", true
	if err := rb.Run(name); err != nil {
		return fmt.Errorf("rollback %s: %w", name, err)
	}
	return nil
}

// Uninstall implements engine.Cluster. CRDs are not deleted.
func (e *Executor) Uninstall(_ context.Context, ns, name string) error {
	cfg, err := e.Config(ns)
	if err != nil {
		return err
	}
	u := action.NewUninstall(cfg)
	u.WaitStrategy, u.Timeout, u.IgnoreNotFound = kube.StatusWatcherStrategy, e.timeout(), true
	if _, err := u.Run(name); err != nil {
		return fmt.Errorf("uninstall %s: %w", name, err)
	}
	return nil
}

// applyCRDs server-side applies the CRDs of the chart's crds/ directory,
// which Helm never upgrades (spec 200 §4.3, AC18). A CRD not managed by
// KAIO is never taken over (E_FOREIGN_RELEASE).
func (e *Executor) applyCRDs(ctx context.Context, ch *chartv2.Chart, dryRun bool) ([]engine.ObjectChange, error) {
	var objs []*unstructured.Unstructured
	for _, crd := range ch.CRDObjects() {
		docs, err := decode(crd.File.Data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", crd.Filename, err)
		}
		objs = append(objs, docs...)
	}
	var changes []engine.ObjectChange
	for _, o := range objs {
		live := &metav1.PartialObjectMetadata{}
		live.SetGroupVersionKind(o.GroupVersionKind())
		err := e.Client.Get(ctx, client.ObjectKey{Name: o.GetName()}, live)
		switch {
		case apierrors.IsNotFound(err):
			if dryRun {
				changes = append(changes, engine.ObjectChange{Action: "create", Kind: o.GetKind(), Name: o.GetName()})
				continue
			}
		case err != nil:
			return nil, fmt.Errorf("get CRD %s: %w", o.GetName(), err)
		case live.GetLabels()[engine.LabelManagedBy] != engine.ManagedBy:
			return nil, errs.New(errs.EForeignRelease, "KAIO does not take over existing CRDs in v0.1",
				"CRD %s exists and is not managed by KAIO", o.GetName())
		}
		setLabels(o, e.labels())
		opts := []client.ApplyOption{client.FieldOwner(engine.FieldManager), client.ForceOwnership}
		if dryRun {
			opts = append(opts, client.DryRunAll)
		}
		if err := e.Client.Apply(ctx, client.ApplyConfigurationFromUnstructured(o), opts...); err != nil {
			return nil, fmt.Errorf("apply CRD %s: %w", o.GetName(), err)
		}
		if dryRun && o.GetGeneration() != live.GetGeneration() {
			changes = append(changes, engine.ObjectChange{Action: "update", Kind: o.GetKind(), Name: o.GetName()})
		}
	}
	if dryRun || len(objs) == 0 {
		return changes, nil
	}
	for _, o := range objs {
		if err := e.waitEstablished(ctx, o.GetName()); err != nil {
			return nil, err
		}
	}
	e.refresh()
	return nil, nil
}

func (e *Executor) refresh() {
	if e.Refresh != nil {
		e.Refresh()
	}
}

// CRDWait bounds the wait for an applied CRD to be served.
var CRDWait = time.Minute

func (e *Executor) waitEstablished(ctx context.Context, name string) error {
	deadline := time.Now().Add(CRDWait)
	for {
		crd := &apiextensionsv1.CustomResourceDefinition{}
		if err := e.Client.Get(ctx, client.ObjectKey{Name: name}, crd); err != nil {
			return fmt.Errorf("CRD %s: %w", name, err)
		}
		for _, c := range crd.Status.Conditions {
			if c.Type == apiextensionsv1.Established && c.Status == apiextensionsv1.ConditionTrue {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("CRD %s is not established after %s", name, CRDWait)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("CRD %s: %w", name, ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

// missingKinds reports a dry-run failure caused by kinds the cluster does
// not serve yet.
func missingKinds(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return meta.IsNoMatchError(err) || strings.Contains(msg, "no matches for kind") || strings.Contains(msg, "resource mapping not found")
}

// WebhookWait bounds how long ApplyObjects retries while an addon's
// admission webhook is still starting (e.g. cert-manager right after install).
var WebhookWait = 2 * time.Minute

// ApplyObjects implements engine.Cluster.
func (e *Executor) ApplyObjects(ctx context.Context, objs []*unstructured.Unstructured) error {
	for _, o := range objs {
		apply := func(ctx context.Context) error {
			return e.Client.Apply(ctx, client.ApplyConfigurationFromUnstructured(o.DeepCopy()), client.FieldOwner(engine.FieldManager), client.ForceOwnership)
		}
		if err := retryTransient(ctx, WebhookWait, apply); err != nil {
			return fmt.Errorf("apply %s %s/%s: %w", o.GetKind(), o.GetNamespace(), o.GetName(), err)
		}
	}
	return nil
}

// retryTransient retries fn while it fails with errors that clear up on
// their own: webhooks not yet serving, CRDs not yet established.
func retryTransient(ctx context.Context, limit time.Duration, fn func(context.Context) error) error {
	return retryWhile(ctx, limit, transient, fn)
}

// retryWhile retries fn with backoff (1s doubling to 10s) while its error
// satisfies retry and the time limit allows another attempt.
func retryWhile(ctx context.Context, limit time.Duration, retry func(error) bool, fn func(context.Context) error) error {
	deadline := time.Now().Add(limit)
	delay := time.Second
	for {
		err := fn(ctx)
		if err == nil || !retry(err) || time.Now().Add(delay).After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(delay):
		}
		delay = min(2*delay, 10*time.Second)
	}
}

// retryWebhook retries an install while an admission webhook of an earlier
// release is not serving yet (e.g. kyverno right before kyverno-policies:
// its pods are Ready before the Service routes to them). Only webhook
// connection failures are retried, never readiness timeouts.
func retryWebhook(ctx context.Context, limit time.Duration, fn func(context.Context) error) error {
	return retryWhile(ctx, limit, webhookDown, fn)
}

func webhookDown(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "failed calling webhook") &&
		(strings.Contains(msg, "connection refused") || strings.Contains(msg, "no endpoints available") || strings.Contains(msg, "i/o timeout"))
}

func transient(err error) bool {
	return apierrors.IsInternalError(err) || apierrors.IsServiceUnavailable(err) || apierrors.IsTimeout(err) ||
		apierrors.IsTooManyRequests(err) || meta.IsNoMatchError(err) ||
		strings.Contains(err.Error(), "failed calling webhook")
}

// DeleteObjects implements engine.Cluster. Objects that are gone, whose kind
// is no longer served, or that are not managed by KAIO are skipped; volumes
// are refused (spec 230 AC10).
func (e *Executor) DeleteObjects(ctx context.Context, refs []record.ObjectRef) error {
	for _, r := range refs {
		gvk := schema.FromAPIVersionAndKind(r.APIVersion, r.Kind)
		if engine.IsVolumeKind(gvk.GroupKind()) {
			return fmt.Errorf("delete %s %s/%s: KAIO never deletes volumes (spec 230 AC10)", r.Kind, r.Namespace, r.Name)
		}
		m := &metav1.PartialObjectMetadata{}
		m.SetGroupVersionKind(gvk)
		err := e.Client.Get(ctx, client.ObjectKey{Namespace: r.Namespace, Name: r.Name}, m)
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("get %s %s/%s: %w", r.Kind, r.Namespace, r.Name, err)
		}
		if m.GetLabels()[engine.LabelManagedBy] != engine.ManagedBy {
			continue
		}
		uid := m.GetUID()
		err = e.Client.Delete(ctx, m, client.Preconditions{UID: &uid})
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete %s %s/%s: %w", r.Kind, r.Namespace, r.Name, err)
		}
	}
	return nil
}

// diffManifests compares two release manifests object by object. Object
// contents (including Secret data) are only hashed, never returned.
func (e *Executor) diffManifests(ns, oldManifest, newManifest string) ([]engine.ObjectChange, error) {
	before, err := e.index(ns, oldManifest)
	if err != nil {
		return nil, err
	}
	after, err := e.index(ns, newManifest)
	if err != nil {
		return nil, err
	}
	var out []engine.ObjectChange
	for k, n := range after {
		o, ok := before[k]
		switch {
		case !ok:
			out = append(out, n.change("create"))
		case o.hash != n.hash:
			out = append(out, n.change("update"))
		}
	}
	for k, o := range before {
		if _, ok := after[k]; !ok {
			out = append(out, o.change("delete"))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	return out, nil
}

type indexed struct {
	kind, namespace, name string
	hash                  [sha256.Size]byte
}

func (i indexed) change(action string) engine.ObjectChange {
	return engine.ObjectChange{Action: action, Kind: i.kind, Namespace: i.namespace, Name: i.name}
}

func (e *Executor) index(ns, manifest string) (map[string]indexed, error) {
	objs, err := decode([]byte(manifest))
	if err != nil {
		return nil, err
	}
	m := make(map[string]indexed, len(objs))
	for _, o := range objs {
		b, err := o.MarshalJSON()
		if err != nil {
			return nil, fmt.Errorf("encode %s/%s: %w", o.GetKind(), o.GetName(), err)
		}
		on := o.GetNamespace()
		if on == "" {
			if namespaced, err := e.Client.IsObjectNamespaced(o); err != nil || namespaced {
				on = ns
			}
		}
		gk := o.GroupVersionKind().GroupKind()
		m[gk.String()+"/"+on+"/"+o.GetName()] = indexed{kind: o.GetKind(), namespace: on, name: o.GetName(), hash: sha256.Sum256(b)}
	}
	return m, nil
}

// decode splits a multi-document YAML stream into objects, skipping empty
// documents.
func decode(data []byte) ([]*unstructured.Unstructured, error) {
	d := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	var out []*unstructured.Unstructured
	for {
		var m map[string]any
		if err := d.Decode(&m); err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return nil, fmt.Errorf("decode manifest: %w", err)
		}
		if len(m) == 0 {
			continue
		}
		out = append(out, &unstructured.Unstructured{Object: m})
	}
}

func setLabels(o *unstructured.Unstructured, labels map[string]string) {
	l := o.GetLabels()
	if l == nil {
		l = map[string]string{}
	}
	for k, v := range labels {
		l[k] = v
	}
	o.SetLabels(l)
}

// labeler is a Helm post-renderer that adds the kaio.io/platform label to
// every rendered object (spec 200 §4.4) and refuses volumes KAIO would own
// (spec 230 AC10). app.kubernetes.io/managed-by stays
// Helm's: Helm's ownership checks require it, e.g. to adopt CRDs kept by an
// earlier uninstall. With images set it rewrites every image reference to
// its pinned form and refuses any image left without a digest (§4.6).
type labeler struct {
	labels map[string]string
	images map[string]string
}

func (l labeler) Run(in *bytes.Buffer) (*bytes.Buffer, error) {
	b := in.Bytes()
	if l.images != nil {
		b = images.Rewrite(b, l.images)
	}
	objs, err := decode(b)
	if err != nil {
		return nil, err
	}
	if err := engine.CheckNoVolumeOwnership(objs); err != nil {
		return nil, err
	}
	if l.images != nil {
		if refs := images.Unpinned(withoutTestHooks(objs)); len(refs) > 0 {
			return nil, errs.New(errs.EImageUnpinned,
				"the compatibility matrix lacks these images; run hack/pin-images and report it to the KAIO maintainers",
				"%s", (&images.UnpinnedError{Refs: refs}).Error())
		}
	}
	out := &bytes.Buffer{}
	for _, o := range objs {
		setLabels(o, l.labels)
		b, err := yaml.Marshal(o.Object)
		if err != nil {
			return nil, fmt.Errorf("encode %s/%s: %w", o.GetKind(), o.GetName(), err)
		}
		out.WriteString("---\n")
		out.Write(b)
	}
	return out, nil
}

// withoutTestHooks drops `helm test` hook objects, which KAIO never runs.
func withoutTestHooks(objs []*unstructured.Unstructured) []*unstructured.Unstructured {
	out := objs[:0:0]
	for _, o := range objs {
		if !strings.Contains(o.GetAnnotations()["helm.sh/hook"], "test") {
			out = append(out, o)
		}
	}
	return out
}

// Decode splits a rendered multi-document manifest into objects.
func Decode(manifest []byte) ([]*unstructured.Unstructured, error) { return decode(manifest) }
