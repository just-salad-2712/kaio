package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

func TestIsVolumeKind(t *testing.T) {
	t.Parallel()
	for gk, want := range map[schema.GroupKind]bool{
		{Kind: "PersistentVolume"}:                        true,
		{Kind: "PersistentVolumeClaim"}:                   true,
		{Kind: "ConfigMap"}:                               false,
		{Group: "example.com", Kind: "PersistentVolume"}:  false,
		{Group: "storage.k8s.io", Kind: "StorageClass"}:   false,
		{Group: "snapshot.storage.k8s.io", Kind: "Other"}: false,
	} {
		if IsVolumeKind(gk) != want {
			t.Errorf("%v: want %v", gk, want)
		}
	}
}

func TestCheckNoVolumeOwnership(t *testing.T) {
	t.Parallel()
	obj := func(doc string) []*unstructured.Unstructured {
		m := map[string]any{}
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil {
			t.Fatal(err)
		}
		return []*unstructured.Unstructured{{Object: m}}
	}
	for doc, ok := range map[string]bool{
		"apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata: {name: d}":                                                                 false,
		"apiVersion: v1\nkind: PersistentVolume\nmetadata: {name: d}":                                                                      false,
		"apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: s}\nspec: {persistentVolumeClaimRetentionPolicy: {whenDeleted: Delete}}": false,
		"apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: s}":                                                                      true,
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c}":                                                                             true,
	} {
		if err := CheckNoVolumeOwnership(obj(doc)); (err == nil) != ok {
			t.Errorf("%q: err %v", doc, err)
		}
	}
}

// deleteSites are the only places KAIO's code deletes cluster objects
// (spec 230 AC10). None of them can reach a PersistentVolume or
// PersistentVolumeClaim; adding one needs review of this list.
var deleteSites = []string{
	"internal/cli/uninstall.go: Delete",        // KAIO-managed CRDs, with --delete-crds
	"internal/helm/helm.go: Delete",            // DeleteObjects: wiring, refuses volume kinds
	"internal/helm/helm.go: NewUninstall",      // Helm releases, which never own volumes (labeler)
	"internal/lock/lock.go: Delete",            // the KAIO Lease
	"internal/store/kube/kube.go: Delete",      // installation-record ConfigMaps
	"internal/scan/scan.go: Delete",            // scan ConfigMaps (Store.Delete)
	"internal/server/ring.go: Delete",          // slices.Delete on the in-memory audit ring
	"internal/engine/runner.go: DeleteObjects", // through helm.Executor.DeleteObjects
	"internal/engine/runner.go: Delete",        // store records (Store.Delete)
	"internal/engine/runner.go: Uninstall",     // through helm.Executor.Uninstall
}

// Static analysis for spec 230 AC10: every call that deletes something is
// one of deleteSites, and no code uses the typed PersistentVolume(Claim)
// clients.
func TestNoVolumeDeletes(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	var got []string
	for _, dir := range []string{"cmd", "internal", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "pkg/store/conformance/") {
				return nil // a test suite for store implementations
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				name := sel.Sel.Name
				switch {
				case name == "PersistentVolumes" || name == "PersistentVolumeClaims":
					t.Errorf("%s: typed %s client", rel, name)
				case name == "DeleteCollection" || name == "DeleteAllOf":
					t.Errorf("%s: %s", rel, name)
				case name == "Delete" || name == "DeleteObjects" || name == "NewUninstall" ||
					(name == "Uninstall" && strings.HasSuffix(rel, "runner.go")):
					if site := rel + ": " + name; !slices.Contains(got, site) {
						got = append(got, site)
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	want := slices.Clone(deleteSites)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("delete call sites changed (spec 230 AC10): review that none can delete volumes, then update deleteSites\ngot  %q\nwant %q", got, want)
	}
}
