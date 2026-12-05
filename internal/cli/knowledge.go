package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/internal/buildinfo"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/knowledge"
)

// knowledgeFlags select the local runbook directories: --knowledge-dir and,
// with -f, spec.knowledge.dirs (relative to the config file).
type knowledgeFlags struct {
	dirs          []string
	file          string
	allowExternal bool
}

func (k *knowledgeFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&k.dirs, "knowledge-dir", nil, "directory of local Markdown runbooks to index (repeatable; never uploaded, never written)")
	cmd.Flags().StringVarP(&k.file, "file", "f", "", "kaio.yaml whose spec.knowledge.dirs are indexed too (optional)")
	cmd.Flags().BoolVar(&k.allowExternal, "allow-external-paths", false, "allow knowledge dirs outside the config directory")
}

// load builds the knowledge base; warnings about skipped files go to warn.
func (k *knowledgeFlags) load(warn io.Writer) (*knowledge.Base, error) {
	dirs := append([]string{}, k.dirs...)
	if k.file != "" {
		r := config.LoadFile(k.file, config.Options{AllowExternalPaths: k.allowExternal})
		if !r.OK() {
			if err := printValidation(warn, r, k.file, "text", false); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("%w: %d error(s)", errInvalid, r.Diagnostics.Errors())
		}
		if ks := r.Platform.Spec.Knowledge; ks != nil {
			base := filepath.Dir(k.file)
			for _, d := range ks.Dirs {
				if !filepath.IsAbs(d) {
					d = filepath.Join(base, d)
				}
				dirs = append(dirs, d)
			}
		}
	}
	b, err := knowledge.Load(knowledge.Options{Version: buildinfo.Get().Version, Dirs: dirs, Warn: warn})
	if err != nil {
		return nil, fmt.Errorf("load knowledge: %w", err)
	}
	return b, nil
}

func newKnowledgeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "knowledge",
		Short: "Search KAIO's knowledge pack and your local runbooks",
		Args:  usageArgs(cobra.NoArgs),
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newKnowledgeSearchCommand())
	return cmd
}

func newKnowledgeSearchCommand() *cobra.Command {
	var (
		k      knowledgeFlags
		limit  int
		output string
	)
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search the knowledge pack and local runbooks",
		Long: `Search ranks sections of KAIO's embedded knowledge pack (one document per
doctor rule, one runbook per addon) and of your local Markdown runbooks with
BM25. The index is built in memory on every run: local runbooks are never
written anywhere and never leave this machine.`,
		Example: `  kaio knowledge search "certificate not renewed"
  kaio knowledge search keda prometheus --knowledge-dir ./runbooks -o json
  kaio knowledge search "disk full" -f kaio.yaml`,
		Args: usageArgs(cobra.MinimumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if output != "table" && output != "json" {
				return usageError{err: fmt.Errorf("invalid --output %q: use table|json", output)}
			}
			if limit < 1 || limit > knowledge.MaxResults {
				return usageError{err: fmt.Errorf("invalid --limit %d: use 1..%d", limit, knowledge.MaxResults)}
			}
			b, err := k.load(cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			rs := b.Search(strings.Join(args, " "), limit)
			w := cmd.OutOrStdout()
			if output == "json" {
				enc := json.NewEncoder(w)
				enc.SetIndent("", "  ")
				if rs == nil {
					rs = []knowledge.Result{}
				}
				return wrapWrite(enc.Encode(map[string]any{"results": rs}))
			}
			if len(rs) == 0 {
				_, err := fmt.Fprintln(w, "No results.")
				return wrapWrite(err)
			}
			tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "SCORE\tSOURCE\tDOCUMENT\tSECTION")
			for _, r := range rs {
				fmt.Fprintf(tw, "%.2f\t%s\t%s\t%s\n", r.Score, r.Source, r.URI, oneLine(r.Section))
			}
			if err := tw.Flush(); err != nil {
				return wrapWrite(err)
			}
			for _, r := range rs {
				fmt.Fprintf(w, "\n%s — %s\n  %s\n", r.URI, oneLine(r.Title), oneLine(r.Snippet))
			}
			return nil
		},
	}
	k.register(cmd)
	cmd.Flags().IntVar(&limit, "limit", 5, fmt.Sprintf("maximum results (1..%d)", knowledge.MaxResults))
	cmd.Flags().StringVarP(&output, "output", "o", "table", "output format: table|json")
	return cmd
}
