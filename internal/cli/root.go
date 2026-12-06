// Package cli wires the kaio cobra command tree.
package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/internal/errs"
)

// Exit codes shared by all commands.
const (
	ExitOK    = 0
	ExitError = 1
	// ExitFindings: kaio doctor found problems at or above --fail-on.
	ExitFindings = 2
	// ExitUsage (EX_USAGE of sysexits.h) is distinct from ExitFindings so
	// CI can tell a gate failure from a wrong invocation.
	ExitUsage = 64
)

// usageError marks errors caused by invalid invocation (unknown flag,
// wrong arguments) so Execute can return ExitUsage.
type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// NewRootCommand builds the kaio command tree writing to out and errOut.
func NewRootCommand(out, errOut io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:   "kaio",
		Short: "Kubernetes All-In-One: plan, apply and diagnose a curated addon platform",
		Long: `KAIO installs and operates a curated set of Kubernetes addons from one
declarative kaio.yaml, with read-only diagnostics and an AI-safe MCP server.`,
		SilenceUsage:      true,
		SilenceErrors:     true,
		CompletionOptions: cobra.CompletionOptions{HiddenDefaultCmd: true},
		Args:              usageArgs(cobra.NoArgs),
		// The built-in addon graph is validated once, at startup (spec 200 AC1).
		PersistentPreRunE: func(*cobra.Command, []string) error {
			if _, err := registry.Builtin(); err != nil {
				return fmt.Errorf("built-in addon registry: %w", err)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	root.SetOut(out)
	root.SetErr(errOut)
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return usageError{err: err}
	})

	root.AddCommand(newVersionCommand(), newInitCommand(), newValidateCommand(), newRBACCommand(),
		newPlanCommand(), newApplyCommand(), newStatusCommand(), newUninstallCommand(), newMirrorCommand(), newRenderCommand(), newDoctorCommand(), newKnowledgeCommand(), newMCPCommand(), newServerCommand(), newUICommand())
	return root
}

// Execute runs the CLI with args and returns the process exit code.
func Execute(args []string, out, errOut io.Writer) int {
	root := NewRootCommand(out, errOut)
	root.SetArgs(args)
	cmd, err := root.ExecuteC()
	if err == nil {
		return ExitOK
	}
	fmt.Fprintf(errOut, "Error: %v\n", err)
	var coded *errs.Error
	if errors.As(err, &coded) && coded.Hint != "" {
		fmt.Fprintf(errOut, "Hint: %s\n", coded.Hint)
	}
	if errors.Is(err, errFindings) {
		return ExitFindings
	}
	var ue usageError
	if errors.As(err, &ue) {
		fmt.Fprintf(errOut, "Run '%s --help' for usage.\n", cmd.CommandPath())
		return ExitUsage
	}
	return ExitError
}

// usageArgs wraps a positional-argument validator so its failures are
// reported as usage errors (ExitUsage).
func usageArgs(fn cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := fn(cmd, args); err != nil {
			return usageError{err: err}
		}
		return nil
	}
}
