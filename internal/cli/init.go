package cli

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"text/template"

	"github.com/spf13/cobra"

	"github.com/just-salad-2712/kaio/internal/schemagen"
)

//go:embed templates/kaio.yaml.tmpl
var initTemplate string

var dns1123Label = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

func newInitCommand() *cobra.Command {
	var file, profile, name string
	var force bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write a commented starter kaio.yaml",
		Example: `  kaio init
  kaio init --profile production --name demo-cluster -f platform/kaio.yaml
  kaio init -f -   # print to stdout`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if profile != "dev" && profile != "production" {
				return usageError{err: fmt.Errorf("invalid --profile %q: must be dev or production", profile)}
			}
			if !dns1123Label.MatchString(name) {
				return usageError{err: fmt.Errorf("invalid --name: must be a DNS-1123 label")}
			}
			content, err := renderInit(profile, name)
			if err != nil {
				return err
			}
			if file == "-" {
				_, err := cmd.OutOrStdout().Write(content)
				return wrapWrite(err)
			}
			flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
			if force {
				flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
			}
			// kaio.yaml holds no secrets and is meant to be committed.
			f, err := os.OpenFile(file, flags, 0o644) //nolint:gosec // G302/G304: user-chosen, non-secret config file
			if errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("%s already exists (use --force to overwrite)", file)
			}
			if err != nil {
				return fmt.Errorf("create %s: %w", file, err)
			}
			if _, err := f.Write(content); err != nil {
				_ = f.Close()
				return fmt.Errorf("write %s: %w", file, err)
			}
			if err := f.Close(); err != nil {
				return fmt.Errorf("write %s: %w", file, err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (profile %s); next: kaio validate -f %s\n", file, profile, file)
			return wrapWrite(err)
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "kaio.yaml", "file to write, or - for stdout")
	cmd.Flags().StringVar(&profile, "profile", "dev", "defaults profile: dev|production")
	cmd.Flags().StringVar(&name, "name", "my-platform", "platform name (metadata.name)")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite an existing file")
	return cmd
}

func renderInit(profile, name string) ([]byte, error) {
	t, err := template.New("init").Parse(initTemplate)
	if err != nil {
		return nil, fmt.Errorf("parse init template: %w", err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, map[string]string{"Profile": profile, "Name": name, "SchemaID": schemagen.SchemaID}); err != nil {
		return nil, fmt.Errorf("render init template: %w", err)
	}
	return buf.Bytes(), nil
}
