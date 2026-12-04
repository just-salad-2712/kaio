package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/internal/buildinfo"
)

func newVersionCommand() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print kaio build information",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			info := buildinfo.Get()
			w := cmd.OutOrStdout()
			switch output {
			case "text":
				if _, err := fmt.Fprintf(w, "kaio %s\n  commit:   %s\n  built:    %s\n  go:       %s\n  platform: %s\n",
					info.Version, info.Commit, info.Date, info.GoVersion, info.Platform); err != nil {
					return fmt.Errorf("write version info: %w", err)
				}
				return nil
			case "json":
				enc := json.NewEncoder(w)
				enc.SetIndent("", "  ")
				if err := enc.Encode(info); err != nil {
					return fmt.Errorf("encode version info: %w", err)
				}
				return nil
			default:
				return usageError{err: fmt.Errorf("invalid --output %q: must be one of text, json", output)}
			}
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "text", "output format: text|json")
	return cmd
}
