//go:build e2e

package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// shBlock matches a ```sh block and the line before it.
var shBlock = regexp.MustCompile("(?m)^(.*)\n```sh\n((?s:.*?))```$")

// Spec 001 AC18: the quickstart runs end to end on kind, as written.
func TestQuickstart(t *testing.T) {
	e := newEnv(t)
	doc, err := os.ReadFile("../../docs/quickstart.md")
	if err != nil {
		t.Fatal(err)
	}
	blocks := shBlock.FindAllStringSubmatch(string(doc), -1)
	if len(blocks) < 4 {
		t.Fatalf("found %d sh blocks", len(blocks))
	}
	bin, err := filepath.Abs(os.Getenv("KAIO_BIN"))
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir()
	if err := os.Symlink(bin, filepath.Join(path, "kaio")); err != nil {
		t.Fatal(err)
	}
	e.waitNoTerminatingNamespaces()
	ran := 0
	for _, b := range blocks {
		if strings.HasPrefix(b[1], "<!-- ci: skip") {
			continue
		}
		ran++
		script := b[2]
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		cmd := exec.CommandContext(ctx, "bash", "-euo", "pipefail", "-xc", script)
		cmd.Dir = e.dir
		cmd.Env = append(os.Environ(), "PATH="+path+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		cancel()
		t.Logf("quickstart block %d:\n%s", ran, out)
		if err != nil {
			t.Fatalf("quickstart block %d failed: %v", ran, err)
		}
	}
	if ran < 4 {
		t.Fatalf("ran %d blocks", ran)
	}
}
