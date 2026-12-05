// Package record reads and writes the installation record (spec 200 §4.4):
// a non-secret summary of the last apply that every read path uses instead
// of Helm's Secret-backed release storage.
package record

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/just-salad-2712/kaio/internal/errs"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// SchemaVersion of the record format.
const SchemaVersion = 1

// Record is the installation record of one platform.
type Record struct {
	SchemaVersion int       `json:"schemaVersion"`
	Platform      string    `json:"platform"`
	KAIOVersion   string    `json:"kaioVersion"`
	AppliedAt     time.Time `json:"appliedAt"`
	PlanHash      string    `json:"planHash"`
	// Addons in apply order.
	Addons []Addon `json:"addons"`
	// Wiring objects applied by KAIO (pruned when no longer desired).
	Wiring     []ObjectRef `json:"wiring,omitempty"`
	WiringHash string      `json:"wiringHash,omitempty"`
}

// Addon is one installed addon.
type Addon struct {
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	Namespace string    `json:"namespace"`
	Releases  []Release `json:"releases"`
}

// Release is one installed Helm release.
type Release struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Chart     Chart  `json:"chart"`
	// Hash of the release inputs (chart digest, namespace, values); the
	// values themselves are not recorded.
	Hash string `json:"hash"`
}

// Chart is an installed chart artifact.
type Chart struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
}

// ObjectRef identifies a Kubernetes object.
type ObjectRef struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
}

// Key returns the store key of the record of platform; with the Kubernetes
// backend it is the ConfigMap kaio-installation-<platform>.
func Key(platform string) store.Key { return store.Key("installation/" + platform) }

// ErrNoRecord means the platform has never been applied.
var ErrNoRecord = errors.New("no installation record")

// Load returns the record of platform.
func Load(ctx context.Context, s store.Store, platform string) (*Record, error) {
	o, err := s.Get(ctx, Key(platform))
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNoRecord
	}
	if err != nil {
		return nil, fmt.Errorf("load installation record: %w", err)
	}
	r := &Record{}
	if err := json.Unmarshal(o.Data, r); err != nil {
		return nil, fmt.Errorf("decode installation record: %w", err)
	}
	if r.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf("installation record schema %d is newer than this KAIO supports (%d)", r.SchemaVersion, SchemaVersion)
	}
	return r, nil
}

// Save creates or replaces the record. Concurrent writers are serialized by
// the apply lock; a version conflict is returned, not overwritten.
func Save(ctx context.Context, s store.Store, r *Record) error {
	r.SchemaVersion = SchemaVersion
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("encode installation record: %w", err)
	}
	o := &store.Object{Key: Key(r.Platform), Data: b}
	cur, err := s.Get(ctx, o.Key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		err = s.Create(ctx, o)
	case err == nil:
		o.Version = cur.Version
		err = s.Update(ctx, o)
	}
	if err != nil {
		return fmt.Errorf("save installation record: %w", err)
	}
	return nil
}

var semverMinor = regexp.MustCompile(`^v?(\d+)\.(\d+)\.\d+`)

// CheckDowngrade returns E_KAIO_DOWNGRADE when the record was written by a
// newer KAIO minor than current (spec 200 §4.10). Development builds
// (non-semver versions) are not checked.
func CheckDowngrade(r *Record, current string) error {
	rm, ok1 := minorOf(r.KAIOVersion)
	cm, ok2 := minorOf(current)
	if !ok1 || !ok2 || !rm.newerThan(cm) {
		return nil
	}
	return errs.New(errs.EKAIODowngrade, "upgrade kaio to "+r.KAIOVersion+" or later; read-only commands still work",
		"the installation record of %s was written by KAIO %s, newer than this KAIO %s", r.Platform, r.KAIOVersion, current)
}

type minorVersion struct{ major, minor int }

func (a minorVersion) newerThan(b minorVersion) bool {
	return a.major > b.major || (a.major == b.major && a.minor > b.minor)
}

func minorOf(v string) (minorVersion, bool) {
	m := semverMinor.FindStringSubmatch(v)
	if m == nil {
		return minorVersion{}, false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return minorVersion{major, minor}, true
}
