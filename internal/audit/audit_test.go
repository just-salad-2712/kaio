package audit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/pkg/store"
)

func TestWriterJSONLines(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.now = func() time.Time { return time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC) }
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = w.Write(context.Background(), store.AuditEvent{Actor: "system:serviceaccount:kaio-system:kaio", Command: "apply", Result: store.AuditSuccess, Addon: "keda"})
		}()
	}
	wg.Wait()
	sc := bufio.NewScanner(&buf)
	lines := 0
	for sc.Scan() {
		lines++
		var e store.AuditEvent
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("line %d is not JSON: %v", lines, err)
		}
		if e.Time.IsZero() || e.KAIOVersion == "" || e.Result != store.AuditSuccess || e.Addon != "keda" {
			t.Fatalf("unexpected record %+v", e)
		}
	}
	if lines != 20 {
		t.Fatalf("got %d lines, want 20", lines)
	}
}

func TestFileSink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	if err := os.WriteFile(path, []byte("{\"previous\":true}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, closeFn, err := FromConfig(&v1alpha1.AuditSpec{Sink: v1alpha1.AuditFile, Path: path}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Write(context.Background(), store.AuditEvent{Command: "uninstall", Result: store.AuditFailure, Code: "E_LOCKED"}); err != nil {
		t.Fatal(err)
	}
	if err := closeFn(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 2 || !strings.Contains(lines[1], `"code":"E_LOCKED"`) {
		t.Fatalf("file content:\n%s", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("audit file mode %v is group/world accessible", fi.Mode().Perm())
	}
	fresh := filepath.Join(dir, "fresh.log")
	if _, closeFn, err := FromConfig(&v1alpha1.AuditSpec{Sink: v1alpha1.AuditFile, Path: fresh}, nil); err != nil {
		t.Fatal(err)
	} else {
		_ = closeFn()
	}
	if fi, _ := os.Stat(fresh); fi.Mode().Perm() != 0o600 {
		t.Errorf("new audit file mode %v, want 0600", fi.Mode().Perm())
	}

	link := filepath.Join(dir, "link.log")
	if err := os.Symlink(path, link); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	if _, _, err := FromConfig(&v1alpha1.AuditSpec{Sink: v1alpha1.AuditFile, Path: link}, nil); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink accepted: %v", err)
	}
}

func TestStdoutDefault(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	for _, spec := range []*v1alpha1.AuditSpec{nil, {}, {Sink: v1alpha1.AuditStdout}} {
		buf.Reset()
		w, closeFn, err := FromConfig(spec, &buf)
		if err != nil {
			t.Fatal(err)
		}
		_ = w.Write(context.Background(), store.AuditEvent{Command: "apply", Result: store.AuditStarted})
		_ = closeFn()
		if !strings.Contains(buf.String(), `"result":"started"`) {
			t.Fatalf("spec %+v: stdout = %q", spec, buf.String())
		}
	}
}

func TestHashArgs(t *testing.T) {
	t.Parallel()
	a := HashArgs([]string{"apply", "-f", "kaio.yaml"})
	if a != HashArgs([]string{"apply", "-f", "kaio.yaml"}) || a == HashArgs([]string{"apply", "-fkaio.yaml"}) ||
		!strings.HasPrefix(a, "sha256:") || strings.Contains(a, "kaio.yaml") {
		t.Fatalf("HashArgs = %s", a)
	}
}
