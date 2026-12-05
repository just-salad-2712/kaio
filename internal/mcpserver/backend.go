package mcpserver

import (
	"context"
	"errors"

	"github.com/just-salad-2712/kaio/internal/doctor"
)

// Backend is what the tools read: the configuration and, through the
// caller's read-only identity, the cluster. Implementations never write.
type Backend interface {
	// Catalog lists the built-in addons and how kaio.yaml configures them.
	Catalog(ctx context.Context) (*Catalog, error)
	// Config is the effective configuration as indented JSON.
	Config(ctx context.Context) ([]byte, error)
	// Status reads the installation record and workload readiness.
	Status(ctx context.Context) (*Status, error)
	// Doctor runs the selected rules.
	Doctor(ctx context.Context, opts doctor.Options) (*doctor.Report, error)
	// Plan computes a client-mode plan (spec 200 §4.3).
	Plan(ctx context.Context) (*PlanSummary, error)
}

// Error is a tool error (spec 300 §4.4): a stable code, a message and a
// hint, returned with isError.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Error codes added by spec 300 §4.4; backends may return others (spec
// 100/200 codes) as *Error or *errs.Error.
const (
	ETimeout         = "E_TIMEOUT"
	ERateLimited     = "E_RATE_LIMITED"
	EForbidden       = "E_FORBIDDEN"
	EInvalidArgument = "E_INVALID_ARGUMENT"
	EInvalidCursor   = "E_INVALID_CURSOR"
	ENotFound        = "E_NOT_FOUND"
	ENotInstalled    = "E_NOT_INSTALLED"
	EConfig          = "E_CONFIG"
	EInternal        = "E_INTERNAL"
)

// ErrNotInstalled is returned by Backend.Status when there is no
// installation record.
var ErrNotInstalled = errors.New("platform is not installed")

// Catalog is the data of kaio_list_addons and kaio://catalog.
type Catalog struct {
	Platform string  `json:"platform,omitempty"`
	Addons   []Addon `json:"addons"`
}

// Addon is one built-in addon.
type Addon struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Version and Namespace are the configured (defaulted) values.
	Version      string       `json:"version,omitempty"`
	Namespace    string       `json:"namespace,omitempty"`
	Dependencies []Dependency `json:"dependencies"`
}

// Dependency is an edge to another addon (spec 200 §4.2).
type Dependency struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Status is the data of kaio_status.
type Status struct {
	Platform    string        `json:"platform"`
	KAIOVersion string        `json:"kaioVersion"`
	AppliedAt   string        `json:"appliedAt"`
	PlanHash    string        `json:"planHash"`
	Addons      []AddonStatus `json:"addons"`
}

// AddonStatus is the health of one installed addon.
type AddonStatus struct {
	Name           string `json:"name"`
	Version        string `json:"version"`
	Namespace      string `json:"namespace"`
	Ready          bool   `json:"ready"`
	WorkloadsReady int    `json:"workloadsReady"`
	Workloads      int    `json:"workloads"`
}

// PlanSummary is the data of kaio_plan.
type PlanSummary struct {
	Platform   string           `json:"platform"`
	DiffMode   string           `json:"diffMode"`
	BaseRecord string           `json:"baseRecord"`
	Hash       string           `json:"hash"`
	Changes    int              `json:"changes"`
	Releases   []PlannedRelease `json:"releases"`
	Wiring     PlannedWiring    `json:"wiring"`
	Notes      []string         `json:"notes"`
}

// PlannedRelease is the planned action for one Helm release.
type PlannedRelease struct {
	Addon        string `json:"addon"`
	Release      string `json:"release"`
	Namespace    string `json:"namespace"`
	Action       string `json:"action"`
	Chart        string `json:"chart"`
	ChartVersion string `json:"chartVersion"`
	FromVersion  string `json:"fromVersion,omitempty"`
}

// PlannedWiring is the planned wiring phase.
type PlannedWiring struct {
	Action  string `json:"action"`
	Objects int    `json:"objects"`
	Prune   int    `json:"prune"`
}
