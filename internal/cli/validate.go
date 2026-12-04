package cli

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/internal/config"
)

// errInvalid signals validation failures already printed on stdout (exit code 1).
var errInvalid = errors.New("configuration is invalid")

func newValidateCommand() *cobra.Command {
	var (
		file, output  string
		allowExternal bool
	)
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate kaio.yaml offline (syntax, schema, semantics)",
		Long: `Validate checks a kaio.yaml file without contacting any cluster.
All errors are reported in one run with code, path, line and column.
Configuration values are never printed.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if output != "text" && output != "json" {
				return usageError{err: fmt.Errorf("invalid --output %q: must be one of text, json", output)}
			}
			r := config.LoadFile(file, config.Options{AllowExternalPaths: allowExternal})
			w := cmd.OutOrStdout()
			if output == "json" {
				diags := r.Diagnostics
				if diags == nil {
					diags = config.Diagnostics{}
				}
				enc := json.NewEncoder(w)
				enc.SetIndent("", "  ")
				if err := enc.Encode(diags); err != nil {
					return fmt.Errorf("encode diagnostics: %w", err)
				}
			} else {
				for _, d := range r.Diagnostics {
					if _, err := fmt.Fprintln(w, d.String()); err != nil {
						return fmt.Errorf("write diagnostics: %w", err)
					}
				}
				if r.OK() {
					if _, err := fmt.Fprintf(w, "%s is valid\n", file); err != nil {
						return fmt.Errorf("write result: %w", err)
					}
				}
			}
			if !r.OK() {
				return fmt.Errorf("%w: %d error(s)", errInvalid, len(r.Diagnostics))
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "kaio.yaml", "path to the kaio.yaml file")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "output format: text|json")
	cmd.Flags().BoolVar(&allowExternal, "allow-external-paths", false, "allow valuesFiles and knowledge dirs outside the config directory")
	return cmd
}
