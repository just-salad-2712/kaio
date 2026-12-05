package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/images"
)

// mirrorList is the air-gap inventory of `kaio mirror list` (spec 001
// §4.3, spec 200 §4.6), generated from the compatibility matrix.
type mirrorList struct {
	Charts []mirrorChart `json:"charts"`
	Images []mirrorImage `json:"images"`
}

type mirrorChart struct {
	Addon        string `json:"addon"`
	AddonVersion string `json:"addonVersion"`
	compat.Chart
	// Target is where KAIO pulls the chart from with registry.chartMirror.
	Target string `json:"target,omitempty"`
}

type mirrorImage struct {
	Addons []string `json:"addons"`
	// Ref is the tag reference the charts render; Source the digest
	// reference to copy; Target where KAIO deploys it from.
	Ref    string `json:"ref"`
	Source string `json:"source"`
	Target string `json:"target,omitempty"`
}

func newMirrorCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mirror",
		Short: "Air-gap helpers",
		Args:  usageArgs(cobra.NoArgs),
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newMirrorListCommand())
	return cmd
}

func newMirrorListCommand() *cobra.Command {
	var (
		file, output string
		all          bool
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the charts and images (with digests) a platform needs",
		Long: `List prints every chart and container image, pinned by digest, that the
enabled addons of kaio.yaml deploy, and where KAIO expects them when
spec.registry.imageMirror / chartMirror are set. Copy each source to its
target before applying in an air-gapped cluster. Offline: no network or
cluster access.

With --all, every addon version of the compatibility matrix is listed and
kaio.yaml is not read.`,
		Example: `  kaio mirror list
  kaio mirror list -f platform/kaio.yaml -o json
  kaio mirror list --all`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if output != "text" && output != "json" {
				return usageError{err: fmt.Errorf("invalid --output %q: use text|json", output)}
			}
			m := compat.Default()
			var (
				entries []addonEntry
				mirrors registryMirrors
			)
			if all {
				for _, n := range sortedKeys(m.Addons) {
					for _, e := range m.Addons[n].Versions {
						entries = append(entries, addonEntry{n, e})
					}
				}
			} else {
				r := config.LoadFile(file, config.Options{})
				if !r.OK() {
					if err := printValidation(cmd.OutOrStdout(), r, file, "text", false); err != nil {
						return err
					}
					return fmt.Errorf("%w: %d error(s)", errInvalid, r.Diagnostics.Errors())
				}
				for _, n := range sortedKeys(r.Effective.Spec.Addons) {
					ea := r.Effective.Spec.Addons[n]
					if e, ok := m.Lookup(n, ea.Version); ok && ea.Enabled {
						entries = append(entries, addonEntry{n, e})
					}
				}
				if reg := r.Platform.Spec.Registry; reg != nil {
					mirrors = registryMirrors{image: reg.ImageMirror, chart: reg.ChartMirror}
				}
			}
			return printMirrorList(cmd.OutOrStdout(), buildMirrorList(entries, mirrors), output)
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "kaio.yaml", "path to the kaio.yaml file")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "output format: text|json")
	cmd.Flags().BoolVar(&all, "all", false, "list every version of the compatibility matrix instead of reading kaio.yaml")
	return cmd
}

type addonEntry struct {
	name  string
	entry compat.Entry
}

type registryMirrors struct{ image, chart string }

func buildMirrorList(entries []addonEntry, mirrors registryMirrors) mirrorList {
	l := mirrorList{Charts: []mirrorChart{}, Images: []mirrorImage{}}
	byRef := map[string]*mirrorImage{}
	for _, a := range entries {
		for _, c := range a.entry.Charts {
			mc := mirrorChart{Addon: a.name, AddonVersion: a.entry.Version, Chart: c}
			if mirrors.chart != "" {
				mc.Target = strings.TrimSuffix(mirrors.chart, "/") + "/" + c.Name + ":" + c.Version
			}
			l.Charts = append(l.Charts, mc)
		}
		for _, im := range a.entry.Images {
			source := images.Pinned(im.Ref, im.Digest, "")
			key := im.Ref + "@" + im.Digest
			mi, ok := byRef[key]
			if !ok {
				mi = &mirrorImage{Ref: im.Ref, Source: source}
				if mirrors.image != "" {
					mi.Target = images.Pinned(im.Ref, im.Digest, mirrors.image)
				}
				byRef[key] = mi
			}
			if !slices.Contains(mi.Addons, a.name) {
				mi.Addons = append(mi.Addons, a.name)
			}
		}
	}
	for _, k := range sortedKeys(byRef) {
		l.Images = append(l.Images, *byRef[k])
	}
	return l
}

func printMirrorList(w io.Writer, l mirrorList, output string) error {
	if output == "json" {
		b, err := json.MarshalIndent(l, "", "  ")
		if err != nil {
			return fmt.Errorf("encode mirror list: %w", err)
		}
		_, err = fmt.Fprintf(w, "%s\n", b)
		return wrapWrite(err)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "CHART\tVERSION\tADDON\tSOURCE\tDIGEST\tTARGET")
	for _, c := range l.Charts {
		fmt.Fprintf(tw, "%s\t%s\t%s@%s\t%s\t%s\t%s\n", c.Name, c.Version, c.Addon, c.AddonVersion, c.Repo, c.Digest, orDash(c.Target))
	}
	fmt.Fprintln(tw)
	fmt.Fprintln(tw, "IMAGE\tADDONS\tSOURCE\tTARGET")
	for _, im := range l.Images {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", im.Ref, strings.Join(im.Addons, ","), im.Source, orDash(im.Target))
	}
	return wrapWrite(tw.Flush())
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
