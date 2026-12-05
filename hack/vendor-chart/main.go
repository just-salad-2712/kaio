// Command vendor-chart vendors an upstream Helm chart that is not published
// in a Helm repository (ADR-0015). It shallow-clones the repository at a
// tag, copies the chart directory unmodified to
// third_party/charts/<chart>-<version>/ together with the repository
// LICENSE and a PROVENANCE file, and prints the compat-matrix entry.
// Add the directory to the go:embed list in third_party/charts/embed.go.
//
//	go run ./hack/vendor-chart -repo https://github.com/rancher/local-path-provisioner \
//	    -tag v0.0.38 -path deploy/chart/local-path-provisioner
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/just-salad-2712/kaio/internal/artifact"
)

func main() {
	repo := flag.String("repo", "", "https:// Git repository")
	tag := flag.String("tag", "", "release tag")
	chartPath := flag.String("path", "", "chart directory inside the repository")
	out := flag.String("out", "third_party/charts", "vendor directory")
	flag.Parse()
	if err := run(*repo, *tag, *chartPath, *out); err != nil {
		fmt.Fprintln(os.Stderr, "vendor-chart:", err)
		os.Exit(1)
	}
}

func run(repo, tag, chartPath, out string) error {
	if !strings.HasPrefix(repo, "https://") || tag == "" || chartPath == "" || strings.Contains(chartPath, "..") {
		return errors.New("-repo (https://), -tag and -path are required")
	}
	tmp, err := os.MkdirTemp("", "vendor-chart")
	if err != nil {
		return fmt.Errorf("temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	src := filepath.Join(tmp, "src")
	if _, err := git("", "-c", "advice.detachedHead=false", "clone", "-q", "--depth", "1", "--branch", tag, "--filter=blob:none", "--sparse", "--", repo, src); err != nil {
		return err
	}
	if _, err := git(src, "sparse-checkout", "set", chartPath); err != nil {
		return err
	}
	commit, err := git(src, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	chartDir := filepath.Join(src, filepath.FromSlash(chartPath))
	raw, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml")) //nolint:gosec // path inside the temporary clone
	if err != nil {
		return fmt.Errorf("read Chart.yaml: %w", err)
	}
	var meta struct{ Name, Version string }
	if err := yaml.Unmarshal(raw, &meta); err != nil || meta.Name == "" || meta.Version == "" {
		if err != nil {
			return fmt.Errorf("parse Chart.yaml: %w", err)
		}
		return errors.New("name and version are required in Chart.yaml")
	}
	dirName := meta.Name + "-" + meta.Version
	dst := filepath.Join(out, dirName)
	if err := os.RemoveAll(dst); err != nil {
		return fmt.Errorf("clean %s: %w", dst, err)
	}
	if err := os.CopyFS(dst, os.DirFS(chartDir)); err != nil {
		return fmt.Errorf("copy chart: %w", err)
	}
	if err := copyFile(filepath.Join(src, "LICENSE"), filepath.Join(dst, "LICENSE")); err != nil {
		return fmt.Errorf("upstream LICENSE: %w", err)
	}
	prov := fmt.Sprintf("repository: %s\ntag: %s\ncommit: %s\npath: %s\n", repo, tag, strings.TrimSpace(string(commit)), chartPath)
	if err := os.WriteFile(filepath.Join(dst, "PROVENANCE"), []byte(prov), 0o644); err != nil { //nolint:gosec // public, checked-in file
		return fmt.Errorf("write PROVENANCE: %w", err)
	}
	b, err := artifact.Pack(os.DirFS(out), dirName, meta.Name)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(b)
	fmt.Printf("- name: %s\n  repo: %s%s\n  version: %s\n  digest: sha256:%s\n", meta.Name, artifact.EmbeddedScheme, dirName, meta.Version, hex.EncodeToString(sum[:]))
	return nil
}

// git runs git with fixed subcommands; the only variable arguments are the
// maintainer's -repo/-tag/-path flags and paths in the temporary clone.
func git(dir string, args ...string) ([]byte, error) {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	cmd := exec.CommandContext(context.Background(), "git", args...) //nolint:gosec // maintainer tool; arguments are flags given by the maintainer
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[len(args)-1], err)
	}
	return out, nil
}

func copyFile(from, to string) error {
	b, err := os.ReadFile(from) //nolint:gosec // path inside the temporary clone
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if err := os.WriteFile(to, b, 0o644); err != nil { //nolint:gosec // public, checked-in file
		return fmt.Errorf("write: %w", err)
	}
	return nil
}
