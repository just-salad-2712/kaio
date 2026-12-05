package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/just-salad-2712/kaio/internal/record"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// PlanSchemaVersion of the plan file format.
const PlanSchemaVersion = 1

// DiffMode says how a plan was computed (spec 200 §4.3).
type DiffMode string

// Diff modes.
const (
	// DiffServer: Helm server-side dry-run; needs the applier identity.
	DiffServer DiffMode = "server"
	// DiffClient: compared with the installation record through the
	// Secret-refusing ReadClient; works with kaio-reader.
	DiffClient DiffMode = "client"
)

// Action is what apply does with a release or the wiring.
type Action string

// Actions.
const (
	Install     Action = "install"
	Upgrade     Action = "upgrade"
	Unchanged   Action = "unchanged"
	Uninstall   Action = "uninstall"
	ApplyWiring Action = "apply"
)

// Plan is the reviewable outcome of plan; it never contains values or
// Secret data, only names, versions and hashes.
type Plan struct {
	SchemaVersion int      `json:"schemaVersion"`
	Platform      string   `json:"platform"`
	DiffMode      DiffMode `json:"diffMode"`
	// BaseRecord is the plan hash of the installation record the plan was
	// computed against ("" when the platform was never applied); apply
	// refuses a plan whose base no longer matches (E_PLAN_STALE).
	BaseRecord string          `json:"baseRecord"`
	Releases   []ReleaseChange `json:"releases"`
	Wiring     WiringChange    `json:"wiring"`
	Notes      []string        `json:"notes,omitempty"`
	Hash       string          `json:"hash"`
}

// ReleaseChange is the planned action for one Helm release.
type ReleaseChange struct {
	Addon       string         `json:"addon"`
	Release     string         `json:"release"`
	Namespace   string         `json:"namespace"`
	Action      Action         `json:"action"`
	Chart       addon.ChartRef `json:"chart"`
	FromVersion string         `json:"fromVersion,omitempty"`
	// Images are the references the release deploys: by digest, under the
	// image mirror when set (spec 001 AC5).
	Images []string `json:"images,omitempty"`
	// Hash of the desired inputs ("" for uninstall).
	Hash string `json:"hash,omitempty"`
	// Objects is the object-level diff (server mode only).
	Objects []ObjectChange `json:"objects,omitempty"`
}

// ObjectChange is one object created, updated or deleted by a release.
// Secret objects appear by name only.
type ObjectChange struct {
	Action    string `json:"action"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// WiringChange is the planned wiring phase.
type WiringChange struct {
	Action  Action             `json:"action"`
	Hash    string             `json:"hash"`
	Objects []record.ObjectRef `json:"objects,omitempty"`
	// Prune lists wiring objects of the record that are no longer desired.
	Prune []record.ObjectRef `json:"prune,omitempty"`
}

// Diff compares the desired platform with the installation record (nil
// when never applied). Releases come in apply order; uninstalls of addons
// no longer desired come last, in reverse record order.
func Diff(d *Desired, rec *record.Record, mode DiffMode) (*Plan, error) {
	p := &Plan{SchemaVersion: PlanSchemaVersion, Platform: d.Platform, DiffMode: mode}
	installed := map[string]record.Release{}
	if rec != nil {
		p.BaseRecord = rec.PlanHash
		for _, a := range rec.Addons {
			for _, r := range a.Releases {
				installed[r.Namespace+"/"+r.Name] = r
			}
		}
	}
	desired := map[string]bool{}
	for _, a := range d.Addons {
		for _, r := range a.Releases {
			key := r.Namespace + "/" + r.Name
			desired[key] = true
			c := ReleaseChange{Addon: a.Name, Release: r.Name, Namespace: r.Namespace, Chart: r.Chart, Hash: r.Hash, Action: Install, Images: deployedImages(r.Images)}
			if cur, ok := installed[key]; ok {
				c.FromVersion = cur.Chart.Version
				c.Action = Upgrade
				if cur.Hash == r.Hash {
					c.Action = Unchanged
				}
			}
			p.Releases = append(p.Releases, c)
		}
	}
	if rec != nil {
		for i := len(rec.Addons) - 1; i >= 0; i-- {
			a := rec.Addons[i]
			for j := len(a.Releases) - 1; j >= 0; j-- {
				r := a.Releases[j]
				if desired[r.Namespace+"/"+r.Name] {
					continue
				}
				p.Releases = append(p.Releases, ReleaseChange{
					Addon: a.Name, Release: r.Name, Namespace: r.Namespace, Action: Uninstall, FromVersion: r.Chart.Version,
					Chart: addon.ChartRef{Name: r.Chart.Name, Version: r.Chart.Version, Digest: r.Chart.Digest},
				})
			}
		}
	}

	for _, a := range d.Addons {
		for _, n := range a.Notes {
			p.Notes = append(p.Notes, a.Name+": "+n)
		}
	}
	p.Wiring = WiringChange{Action: ApplyWiring, Hash: d.WiringHash, Objects: WiringRefs(d)}
	want := map[record.ObjectRef]bool{}
	for _, o := range p.Wiring.Objects {
		want[o] = true
	}
	if rec != nil {
		for _, o := range rec.Wiring {
			if !want[o] {
				p.Wiring.Prune = append(p.Wiring.Prune, o)
			}
		}
		if rec.WiringHash == d.WiringHash && len(p.Wiring.Prune) == 0 {
			p.Wiring.Action = Unchanged
		}
	}
	if mode == DiffClient {
		p.Notes = append(p.Notes, "diffMode client: compared with the installation record; admission-time mutations and out-of-band drift are not shown")
	}
	return p, p.seal()
}

// WiringRefs returns the object references of the desired wiring.
func WiringRefs(d *Desired) []record.ObjectRef {
	refs := make([]record.ObjectRef, 0, len(d.Wiring))
	for _, o := range d.Wiring {
		refs = append(refs, record.ObjectRef{APIVersion: o.GetAPIVersion(), Kind: o.GetKind(), Namespace: o.GetNamespace(), Name: o.GetName()})
	}
	return refs
}

// Empty reports whether applying the plan changes nothing.
func (p *Plan) Empty() bool {
	if p.Wiring.Action != Unchanged {
		return false
	}
	return !slices.ContainsFunc(p.Releases, func(c ReleaseChange) bool { return c.Action != Unchanged })
}

// seal sets Hash over the canonical JSON of the plan without its hash.
func (p *Plan) seal() error {
	p.Hash = ""
	h, err := hashJSON(p)
	if err != nil {
		return err
	}
	p.Hash = h
	return nil
}

// Verify checks that the plan's hash matches its content (a plan file was
// not edited after it was produced).
func (p *Plan) Verify() error {
	want := p.Hash
	c := *p
	if err := c.seal(); err != nil {
		return err
	}
	if c.Hash != want {
		return fmt.Errorf("plan hash mismatch: the plan file was modified")
	}
	return nil
}

// WriteText prints a human-readable plan.
func (p *Plan) WriteText(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Plan for platform %s (diffMode: %s)\n\n", p.Platform, p.DiffMode)
	for _, c := range p.Releases {
		ver := c.Chart.Version
		if c.Action == Upgrade && c.FromVersion != "" && c.FromVersion != ver {
			ver = c.FromVersion + " -> " + ver
		}
		fmt.Fprintf(&b, "  %-9s %s/%s (%s %s)\n", c.Action, c.Namespace, c.Release, c.Chart.Name, ver)
		for _, o := range c.Objects {
			ns := o.Namespace
			if ns != "" {
				ns += "/"
			}
			fmt.Fprintf(&b, "      %-6s %s %s%s\n", o.Action, o.Kind, ns, o.Name)
		}
	}
	fmt.Fprintf(&b, "  %-9s wiring (%d objects", p.Wiring.Action, len(p.Wiring.Objects))
	if n := len(p.Wiring.Prune); n > 0 {
		fmt.Fprintf(&b, ", prune %d", n)
	}
	b.WriteString(")\n")
	for _, n := range p.Notes {
		b.WriteString("\nNote: " + n + "\n")
	}
	if p.Empty() {
		b.WriteString("\nNo changes.\n")
	}
	fmt.Fprintf(&b, "\nPlan hash: %s\n", p.Hash)
	_, err := io.WriteString(w, b.String())
	if err != nil {
		return fmt.Errorf("write plan: %w", err)
	}
	return nil
}

// MarshalIndent returns the plan as indented JSON.
func (p *Plan) MarshalIndent() ([]byte, error) {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode plan: %w", err)
	}
	return append(b, '\n'), nil
}

// NewRecord builds the installation record for an applied plan.
func NewRecord(d *Desired, p *Plan, kaioVersion string) *record.Record {
	r := &record.Record{Platform: d.Platform, KAIOVersion: kaioVersion, PlanHash: p.Hash, WiringHash: d.WiringHash, Wiring: WiringRefs(d)}
	for _, a := range d.Addons {
		ra := record.Addon{Name: a.Name, Version: a.Version, Namespace: a.Namespace}
		for _, rel := range a.Releases {
			ra.Releases = append(ra.Releases, record.Release{
				Name: rel.Name, Namespace: rel.Namespace, Hash: rel.Hash,
				Chart: record.Chart{Name: rel.Chart.Name, Version: rel.Chart.Version, Digest: rel.Chart.Digest},
			})
		}
		r.Addons = append(r.Addons, ra)
	}
	return r
}

// deployedImages returns the pinned references of pins, sorted.
func deployedImages(pins map[string]string) []string {
	if len(pins) == 0 {
		return nil
	}
	out := make([]string, 0, len(pins))
	for _, v := range pins {
		out = append(out, v)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
