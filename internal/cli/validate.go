package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/internal/config"
)

// errInvalid signals validation failures already printed on stdout (exit code 1).
var errInvalid = errors.New("configuration is invalid")

func newValidateCommand() *cobra.Command {
	var (
		file, output             string
		allowExternal, effective bool
	)
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate kaio.yaml offline (syntax, schema, semantics)",
		Long: `Validate checks a kaio.yaml file without contacting any cluster.
All errors are reported in one run with code, path, line and column.
Values from the file are never printed in error messages.

With --effective, a valid file is printed fully defaulted (compat matrix,
profile, wiring, typed fields, valuesFiles, values) with sorted keys.`,
		Example: `  kaio validate
  kaio validate -f platform/kaio.yaml -o json
  kaio validate --effective -o yaml`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if output == "" {
				output = "text"
				if effective {
					output = "yaml"
				}
			}
			allowed := map[string]bool{"text": !effective, "json": true, "yaml": effective}
			if !allowed[output] {
				return usageError{err: fmt.Errorf("invalid --output %q: use text|json, or yaml|json with --effective", output)}
			}
			r := config.LoadFile(file, config.Options{AllowExternalPaths: allowExternal})
			w := cmd.OutOrStdout()
			if err := printValidation(w, r, file, output, effective); err != nil {
				return err
			}
			if !r.OK() {
				return fmt.Errorf("%w: %d error(s)", errInvalid, r.Diagnostics.Errors())
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "kaio.yaml", "path to the kaio.yaml file")
	cmd.Flags().StringVarP(&output, "output", "o", "", "output format: text|json (default text), or yaml|json with --effective (default yaml)")
	cmd.Flags().BoolVar(&effective, "effective", false, "print the fully defaulted configuration")
	cmd.Flags().BoolVar(&allowExternal, "allow-external-paths", false, "allow valuesFiles and knowledge dirs outside the config directory")
	return cmd
}

func printValidation(w io.Writer, r *config.Result, file, output string, effective bool) error {
	switch {
	case effective && r.OK() && output == "yaml":
		b, err := r.Effective.MarshalYAML()
		if err != nil {
			return fmt.Errorf("render effective config: %w", err)
		}
		_, err = w.Write(b)
		return wrapWrite(err)
	case effective && r.OK():
		b, err := r.Effective.MarshalJSONIndent()
		if err != nil {
			return fmt.Errorf("render effective config: %w", err)
		}
		_, err = w.Write(b)
		return wrapWrite(err)
	case output == "json":
		diags := r.Diagnostics
		if diags == nil {
			diags = config.Diagnostics{}
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return wrapWrite(enc.Encode(diags))
	}
	for _, d := range r.Diagnostics {
		if _, err := fmt.Fprintln(w, d.String()); err != nil {
			return wrapWrite(err)
		}
	}
	if r.OK() {
		suffix := ""
		if n := len(r.Diagnostics); n > 0 {
			suffix = fmt.Sprintf(" (%d warning(s))", n)
		}
		_, err := fmt.Fprintf(w, "%s is valid%s\n", file, suffix)
		return wrapWrite(err)
	}
	return nil
}

func wrapWrite(err error) error {
	if err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}
