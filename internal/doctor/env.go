package doctor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/record"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// pageSize is the list page size (spec 200 §4.10: paginated lists).
const pageSize = 500

// Env is what rules see of the world. Lists are cached for the run, so
// rules that read the same kind cost one paginated list.
type Env struct {
	Client addon.ReadClient
	// Now is the time the run observes; rules never call time.Now.
	Now time.Time
	// Config is the platform configuration, if one was given.
	Config *v1alpha1.Platform
	// Platform is the platform name (labels kaio.io/platform).
	Platform string
	// Namespaces are the addon namespaces by addon name.
	Namespaces map[string]string
	// KubeVersion is the cluster's Kubernetes minor ("1.36"), if known.
	KubeVersion string
	// APIServerCertNotAfter is when the API server's serving certificate
	// expires; zero when unknown.
	APIServerCertNotAfter time.Time
	// Metrics answers PromQL queries; nil when no source is reachable,
	// with MetricsReason saying why.
	Metrics       Querier
	MetricsReason string
	// Installed are the addon versions of the installation record, by
	// addon name; empty when the platform is not installed.
	Installed map[string]string
	// Record is the installation record; nil when not installed.
	Record *record.Record

	mu    sync.Mutex
	cache map[string]listResult
}

type listResult struct {
	items []unstructured.Unstructured
	err   error
}

// ErrNotServed is returned when the cluster does not serve a kind (its
// CRD is not installed).
var ErrNotServed = errors.New("kind not served")

// Production reports whether the configuration uses the production profile.
func (e *Env) Production() bool {
	return e.Config != nil && e.Config.Spec.Profile == v1alpha1.ProfileProduction
}

// Namespace returns the namespace of an addon: from the configuration, or
// the given default.
func (e *Env) Namespace(addonName, def string) string {
	if ns := e.Namespaces[addonName]; ns != "" {
		return ns
	}
	return def
}

// List returns every object of a kind in all namespaces. A kind the
// cluster does not serve gives no objects and no error.
func (e *Env) List(ctx context.Context, apiVersion, kind string) ([]unstructured.Unstructured, error) {
	items, err := e.list(ctx, apiVersion, kind)
	if errors.Is(err, ErrNotServed) {
		return nil, nil
	}
	return items, err
}

func (e *Env) list(ctx context.Context, apiVersion, kind string) ([]unstructured.Unstructured, error) {
	key := apiVersion + "/" + kind
	e.mu.Lock()
	defer e.mu.Unlock()
	if r, ok := e.cache[key]; ok {
		return r.items, r.err
	}
	var items []unstructured.Unstructured
	cont := ""
	var err error
	for {
		l := &unstructured.UnstructuredList{}
		l.SetAPIVersion(apiVersion)
		l.SetKind(kind + "List")
		err = e.Client.List(ctx, l, client.Limit(pageSize), client.Continue(cont))
		if err != nil {
			break
		}
		items = append(items, l.Items...)
		if cont = l.GetContinue(); cont == "" {
			break
		}
	}
	if err != nil {
		items = nil
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) || strings.Contains(err.Error(), "no matches for kind") {
			err = fmt.Errorf("%s: %w", key, ErrNotServed)
		} else {
			err = fmt.Errorf("list %s: %w", key, err)
		}
	}
	if e.cache == nil {
		e.cache = map[string]listResult{}
	}
	e.cache[key] = listResult{items: items, err: err}
	return items, err
}

// ListAs lists a built-in kind and converts the objects to T.
func ListAs[T any](ctx context.Context, e *Env, apiVersion, kind string) ([]T, error) {
	items, err := e.List(ctx, apiVersion, kind)
	if err != nil {
		return nil, err
	}
	out := make([]T, len(items))
	for i := range items {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(items[i].Object, &out[i]); err != nil {
			return nil, fmt.Errorf("convert %s %s: %w", kind, items[i].GetName(), err)
		}
	}
	return out, nil
}

// Served reports whether the cluster serves a kind.
func (e *Env) Served(ctx context.Context, apiVersion, kind string) (bool, error) {
	_, err := e.list(ctx, apiVersion, kind)
	if errors.Is(err, ErrNotServed) {
		return false, nil
	}
	return err == nil, err
}
