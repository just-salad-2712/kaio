package kube

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// controllerRuntimeOffset is the distance between a Kubernetes library minor
// (v0.N) and the controller-runtime minor built on it (v0.N-12; e.g.
// v0.37 ↔ v0.25).
const controllerRuntimeOffset = 12

// ADR-0012 §3 and §5: every k8s.io/* module that uses Kubernetes release
// versions (v0.N.x) shares one minor, controller-runtime is the release
// built on that minor, and go.mod has no replace directives.
func TestKubernetesLibrariesInLockstep(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`(?m)^\s*replace\b`).Match(data) {
		t.Fatal("go.mod has a replace directive (ADR-0012 §5)")
	}
	release := regexp.MustCompile(`(?m)^\s*(?:require\s+)?(k8s\.io/\S+|sigs\.k8s\.io/controller-runtime)\s+v0\.(\d+)\.\d+(?:\s|$)`)
	minors := map[string]int{}
	for _, m := range release.FindAllSubmatch(data, -1) {
		n, _ := strconv.Atoi(string(m[2]))
		minors[string(m[1])] = n
	}
	cr, ok := minors["sigs.k8s.io/controller-runtime"]
	if !ok {
		t.Fatal("sigs.k8s.io/controller-runtime not found in go.mod")
	}
	delete(minors, "sigs.k8s.io/controller-runtime")
	for _, mod := range []string{"k8s.io/api", "k8s.io/apimachinery", "k8s.io/client-go"} {
		if _, ok := minors[mod]; !ok {
			t.Errorf("%s not found in go.mod", mod)
		}
	}
	want := cr + controllerRuntimeOffset
	for mod, n := range minors {
		if n != want {
			t.Errorf("%s is v0.%d, want v0.%d (controller-runtime v0.%d)", mod, n, want, cr)
		}
	}
}
