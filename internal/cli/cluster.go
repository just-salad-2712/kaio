package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	storagev1 "k8s.io/api/storage/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/internal/artifact"
	"github.com/just-salad-2712/kaio/internal/buildinfo"
	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/engine"
	"github.com/just-salad-2712/kaio/internal/errs"
	"github.com/just-salad-2712/kaio/internal/helm"
	"github.com/just-salad-2712/kaio/internal/kube"
	"github.com/just-salad-2712/kaio/internal/lock"
	"github.com/just-salad-2712/kaio/internal/prom"
	"github.com/just-salad-2712/kaio/internal/rbac"
	storekube "github.com/just-salad-2712/kaio/internal/store/kube"
	"github.com/just-salad-2712/kaio/pkg/addon"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// clusterFlags are the flags of commands that contact a cluster.
type clusterFlags struct {
	file, kubeconfig, context string
	allowExternal             bool
	timeout                   time.Duration
	// writes marks commands that change the cluster (apply, uninstall):
	// refused in gitops mode before any API call (spec 210 §4.1).
	writes bool
}

func (f *clusterFlags) add(cmd *cobra.Command, withTimeout bool) {
	cmd.Flags().StringVarP(&f.file, "file", "f", "kaio.yaml", "path to the kaio.yaml file")
	cmd.Flags().StringVar(&f.kubeconfig, "kubeconfig", "", "path to the kubeconfig file (default: $KUBECONFIG or ~/.kube/config)")
	cmd.Flags().StringVar(&f.context, "context", "", "kubeconfig context (default: spec.cluster.context, then the current context)")
	cmd.Flags().BoolVar(&f.allowExternal, "allow-external-paths", false, "allow valuesFiles and knowledge dirs outside the config directory")
	if withTimeout {
		cmd.Flags().DurationVar(&f.timeout, "timeout", helm.DefaultTimeout, "readiness timeout per release")
	}
}

// clusterConn is what commands use of a cluster. Tests replace connect.
type clusterConn struct {
	// Client acts with the caller's identity (kaio-reader or an applier).
	Client client.WithWatch
	// Cluster writes releases; used only by apply and uninstall, and by plan
	// in server mode.
	Cluster engine.Cluster
	Fetch   func(context.Context, addon.ChartRef) ([]byte, error)
	// Version is the cluster's Kubernetes minor ("1.36").
	Version string
	// Actor is the authenticated user name, for audit records.
	Actor string
	// CanApply reports whether the identity may take the apply lock, which
	// only the applier identity can.
	CanApply bool
	// APIServerCertNotAfter is the expiry of the API server's serving
	// certificate, seen in the TLS handshakes the client already makes
	// (spec 220 §4.5); zero when unknown.
	APIServerCertNotAfter time.Time
	// ServiceProxy reaches a Service through the API server service proxy
	// (spec 200 §4.9); nil when unavailable.
	ServiceProxy func(svc rbac.MetricsService) prom.Getter
}

var connect = realConnect

func scheme() (*runtime.Scheme, error) {
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		return nil, fmt.Errorf("scheme: %w", err)
	}
	if err := apiextensionsv1.AddToScheme(s); err != nil {
		return nil, fmt.Errorf("scheme: %w", err)
	}
	return s, nil
}

// kubeGetter loads the kubeconfig the flags and spec.cluster.context
// name; without a kubeconfig file, in-cluster configuration is used.
func kubeGetter(f *clusterFlags, p *v1alpha1.Platform) *genericclioptions.ConfigFlags {
	getter := genericclioptions.NewConfigFlags(true)
	if f.kubeconfig != "" {
		getter.KubeConfig = &f.kubeconfig
	}
	kctx := f.context
	if kctx == "" && p.Spec.Cluster != nil {
		kctx = p.Spec.Cluster.Context
	}
	if kctx != "" {
		getter.Context = &kctx
	}
	return getter
}

func realConnect(ctx context.Context, f *clusterFlags, p *v1alpha1.Platform) (*clusterConn, error) {
	getter := kubeGetter(f, p)
	rc, err := getter.ToRESTConfig()
	if err != nil {
		return nil, fmt.Errorf("kubeconfig: %w", err)
	}
	rc.UserAgent = "kaio/" + buildinfo.Get().Version
	rc.QPS, rc.Burst = 50, 100
	serving := &servingCert{}
	rc.Wrap(serving.wrap)
	s, err := scheme()
	if err != nil {
		return nil, err
	}
	c, err := client.NewWithWatch(rc, client.Options{Scheme: s})
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	cs, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	sv, err := cs.Discovery().ServerVersion()
	if err != nil {
		return nil, fmt.Errorf("connect: server version: %w", err)
	}
	conn := &clusterConn{Client: c, Version: sv.Major + "." + strings.TrimRight(sv.Minor, "+"), Actor: "unknown", APIServerCertNotAfter: serving.notAfter()}
	if r, err := cs.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authenticationv1.SelfSubjectReview{}, metav1.CreateOptions{}); err == nil {
		conn.Actor = r.Status.UserInfo.Username
	}
	ssar := &authorizationv1.SelfSubjectAccessReview{Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authorizationv1.ResourceAttributes{
		Namespace: rbac.DefaultSystemNamespace, Verb: "create", Group: "coordination.k8s.io", Resource: "leases",
	}}}
	if r, err := cs.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, ssar, metav1.CreateOptions{}); err == nil {
		conn.CanApply = r.Status.Allowed
	}
	conn.Cluster = &helm.Executor{Config: helm.ConfigFromGetter(getter), Client: c, Platform: p.Metadata.Name, Timeout: f.timeout,
		Refresh: func() {
			if dc, err := getter.ToDiscoveryClient(); err == nil {
				dc.Invalidate()
			}
			if m, err := getter.ToRESTMapper(); err == nil {
				if r, ok := m.(meta.ResettableRESTMapper); ok {
					r.Reset()
				}
			}
		}}
	conn.ServiceProxy = serviceProxy(cs)
	fetcher := &artifact.Fetcher{}
	if dir, err := os.UserCacheDir(); err == nil {
		fetcher.CacheDir = filepath.Join(dir, "kaio", "charts")
	}
	conn.Fetch = func(ctx context.Context, r addon.ChartRef) ([]byte, error) {
		return fetcher.Fetch(ctx, compat.Chart{Name: r.Name, Repo: r.Repo, Version: r.Version, Digest: r.Digest})
	}
	return conn, nil
}

// session is a validated config with a cluster connection.
type session struct {
	flags    *clusterFlags
	config   *config.Result
	desired  *engine.Desired
	conn     *clusterConn
	platform string
}

// open validates the config, connects, re-validates against the live
// Kubernetes version and renders the desired platform.
func open(ctx context.Context, f *clusterFlags, diag io.Writer) (*session, error) {
	opts := config.Options{AllowExternalPaths: f.allowExternal}
	r := config.LoadFile(f.file, opts)
	if !r.OK() {
		return nil, reportInvalid(diag, r, f.file)
	}
	if d := r.Platform.Spec.Delivery; f.writes && d != nil && d.Mode == v1alpha1.DeliveryGitOps {
		return nil, errs.New(errs.EGitOpsMode, "run kaio render and commit its output; Argo CD applies it",
			"delivery.mode is gitops: KAIO does not write to the cluster")
	}
	conn, err := connect(ctx, f, r.Platform)
	if err != nil {
		return nil, err
	}
	opts.ClusterVersion = conn.Version
	if r = config.LoadFile(f.file, opts); !r.OK() {
		return nil, reportInvalid(diag, r, f.file)
	}
	reg, err := registry.Builtin()
	if err != nil {
		return nil, fmt.Errorf("built-in addon registry: %w", err)
	}
	facts, err := gatherFacts(ctx, kube.NewReadClient(conn.Client), r.Platform.Metadata.Name)
	if err != nil {
		return nil, err
	}
	d, err := engine.Render(ctx, reg, r.Platform, r.Effective, facts)
	if err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	return &session{flags: f, config: r, desired: d, conn: conn, platform: r.Platform.Metadata.Name}, nil
}

func reportInvalid(w io.Writer, r *config.Result, file string) error {
	if err := printValidation(w, r, file, "text", false); err != nil {
		return err
	}
	return fmt.Errorf("%w: %d error(s)", errInvalid, r.Diagnostics.Errors())
}

// readStore is the installation-record store with the read-only client.
func (s *session) readStore() store.Store {
	return storekube.NewReader(kube.NewReadClient(s.conn.Client), rbac.DefaultSystemNamespace)
}

// runner builds an engine runner. Write access is only wired when write is set.
func (s *session) runner(write bool, audit store.AuditSink) *engine.Runner {
	r := &engine.Runner{
		Cluster: s.conn.Cluster, Fetch: s.conn.Fetch, Store: s.readStore(), Audit: audit,
		Actor: s.conn.Actor, KAIOVersion: buildinfo.Get().Version,
	}
	if !write {
		return r
	}
	r.Store = storekube.New(s.conn.Client, rbac.DefaultSystemNamespace)
	r.Lock = func(ctx context.Context) (func(context.Context) error, error) {
		host, _ := os.Hostname()
		ttl := s.flags.timeout * time.Duration(2+releaseCount(s.desired))
		ttl = min(max(ttl, time.Minute), 24*time.Hour)
		l, err := lock.Acquire(ctx, s.conn.Client, lock.Options{Namespace: rbac.DefaultSystemNamespace, Holder: s.conn.Actor + "@" + host, TTL: ttl})
		if err != nil {
			return nil, fmt.Errorf("apply lock: %w", err)
		}
		return l.Release, nil
	}
	return r
}

func releaseCount(d *engine.Desired) int {
	n := 0
	for _, a := range d.Addons {
		n += len(a.Releases)
	}
	return n
}

var errNotApplier = errors.New("this identity cannot take the apply lock (create leases in " + rbac.DefaultSystemNamespace +
	"); apply and uninstall need the applier identity, plan works read-only with kaio-reader")

// gatherFacts reads the cluster facts render decisions depend on, with the
// read-only client: CSIDrivers not installed by KAIO for this platform.
func gatherFacts(ctx context.Context, c addon.ReadClient, platform string) (addon.ClusterFacts, error) {
	var f addon.ClusterFacts
	drivers := &storagev1.CSIDriverList{}
	if err := c.List(ctx, drivers); err != nil {
		return f, fmt.Errorf("list CSIDrivers: %w", err)
	}
	for _, d := range drivers.Items {
		if d.Labels[engine.LabelPlatform] != platform {
			f.ForeignCSIDrivers = append(f.ForeignCSIDrivers, d.Name)
		}
	}
	slices.Sort(f.ForeignCSIDrivers)
	return f, nil
}

// serviceProxy reaches a Service through the API server service proxy. The
// proxy name is <service>:<port> with no scheme (the API server defaults to
// http), so that it equals the resourceNames entry of the kaio-reader-metrics
// Role (spec 200 §4.8): with a scheme RBAC would see "http:<service>:<port>".
func serviceProxy(cs kubernetes.Interface) func(svc rbac.MetricsService) prom.Getter {
	return func(svc rbac.MetricsService) prom.Getter {
		return func(ctx context.Context, path string, params url.Values) ([]byte, error) {
			p := map[string]string{}
			for k, v := range params {
				p[k] = v[0]
			}
			b, err := cs.CoreV1().Services(svc.Namespace).ProxyGet("", svc.Name, strconv.Itoa(svc.Port), path, p).DoRaw(ctx)
			if err != nil {
				return nil, fmt.Errorf("service proxy %s/%s: %w", svc.Namespace, svc.ProxyName(), err)
			}
			if len(b) > prom.MaxResponse {
				return nil, errors.New("response too large")
			}
			return b, nil
		}
	}
}

// servingCert records the earliest expiry of the API server certificates
// presented in TLS handshakes: no extra connection, no extra permission.
type servingCert struct {
	mu    sync.Mutex
	after time.Time
}

func (s *servingCert) wrap(rt http.RoundTripper) http.RoundTripper {
	return certRecorder{rt: rt, s: s}
}

func (s *servingCert) notAfter() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.after
}

type certRecorder struct {
	rt http.RoundTripper
	s  *servingCert
}

func (r certRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.rt.RoundTrip(req)
	if resp != nil && resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		na := resp.TLS.PeerCertificates[0].NotAfter
		r.s.mu.Lock()
		if r.s.after.IsZero() || na.Before(r.s.after) {
			r.s.after = na
		}
		r.s.mu.Unlock()
	}
	return resp, err //nolint:wrapcheck // a transport passes errors through
}
