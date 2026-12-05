package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/internal/engine"
)

func newPlanCommand() *cobra.Command {
	var (
		f                   clusterFlags
		output, out, diffMd string
	)
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Show what apply would change; changes nothing",
		Long: `Plan validates kaio.yaml, checks compatibility with the live cluster and
compares the desired platform with what is installed.

Diff modes (spec 200 §4.3):
  server  Helm server-side dry-run; exact, but needs the applier identity.
  client  compares with the installation record; works with kaio-reader.
  auto    server when the identity can apply, otherwise client (default).

The plan never contains values or Secret data. Save it with --out and apply
exactly that plan with 'kaio apply --plan'.`,
		Example: `  kaio plan
  kaio plan -o json --out plan.json
  kaio plan --diff-mode client`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if output != "text" && output != "json" {
				return usageError{err: fmt.Errorf("invalid --output %q: use text|json", output)}
			}
			if diffMd != "auto" && diffMd != "server" && diffMd != "client" {
				return usageError{err: fmt.Errorf("invalid --diff-mode %q: use auto|server|client", diffMd)}
			}
			s, err := open(cmd.Context(), &f, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			mode := engine.DiffClient
			switch {
			case diffMd == "server" && !s.conn.CanApply:
				return fmt.Errorf("--diff-mode server: %w", errNotApplier)
			case diffMd == "server" || diffMd == "auto" && s.conn.CanApply:
				mode = engine.DiffServer
			}
			p, err := s.runner(false, nil).Plan(cmd.Context(), s.desired, mode)
			if err != nil {
				return err
			}
			if out != "" {
				if err := writePlan(out, p); err != nil {
					return err
				}
			}
			return printPlan(cmd.OutOrStdout(), p, output)
		},
	}
	f.add(cmd, true)
	cmd.Flags().StringVarP(&output, "output", "o", "text", "output format: text|json")
	cmd.Flags().StringVar(&out, "out", "", "also write the plan as JSON to this file")
	cmd.Flags().StringVar(&diffMd, "diff-mode", "auto", "diff mode: auto|server|client")
	return cmd
}

func printPlan(w io.Writer, p *engine.Plan, output string) error {
	if output == "json" {
		b, err := p.MarshalIndent()
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return wrapWrite(err)
	}
	return wrapWrite(p.WriteText(w))
}

func writePlan(path string, p *engine.Plan) error {
	b, err := p.MarshalIndent()
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return fmt.Errorf("write plan: %w", err)
	}
	return nil
}

func readPlan(path string) (*engine.Plan, error) {
	b, err := os.ReadFile(path) //nolint:gosec // G304: the operator names the plan file
	if err != nil {
		return nil, fmt.Errorf("read plan: %w", err)
	}
	var p engine.Plan
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("read plan %s: %w", path, err)
	}
	return &p, nil
}
