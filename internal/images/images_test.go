package images

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestSplitAndPinned(t *testing.T) {
	t.Parallel()
	tests := []struct{ ref, host, path, tag, pinned, mirrored string }{
		{"quay.io/jetstack/cert-manager-controller:v1.21.3", "quay.io", "jetstack/cert-manager-controller", "v1.21.3",
			"quay.io/jetstack/cert-manager-controller@" + digest, "registry.example.com/kaio/jetstack/cert-manager-controller@" + digest},
		{"busybox:1.37", "docker.io", "library/busybox", "1.37", "docker.io/library/busybox@" + digest, "registry.example.com/kaio/library/busybox@" + digest},
		{"registry.example.com:5000/team/app", "registry.example.com:5000", "team/app", "", "registry.example.com:5000/team/app@" + digest, "registry.example.com/kaio/team/app@" + digest},
	}
	for _, tt := range tests {
		h, p, tag := Split(tt.ref)
		if h != tt.host || p != tt.path || tag != tt.tag {
			t.Errorf("Split(%q) = %q %q %q", tt.ref, h, p, tag)
		}
		if got := Pinned(tt.ref, digest, ""); got != tt.pinned {
			t.Errorf("Pinned(%q) = %q", tt.ref, got)
		}
		if got := Pinned(tt.ref, digest, "registry.example.com/kaio/"); got != tt.mirrored {
			t.Errorf("Pinned(%q, mirror) = %q", tt.ref, got)
		}
	}
}

func TestRewriteAndCheck(t *testing.T) {
	t.Parallel()
	manifest := []byte(`spec:
  containers:
  - image: "quay.io/a/b:v1"
    args: ["--reloader=quay.io/a/b-reloader:v1", --other=quay.io/a/b:v1.2]
  - image: quay.io/a/b:v1.2
  - image: quay.io/unknown/x:v9
`)
	pins := map[string]string{
		"quay.io/a/b:v1":          "quay.io/a/b@" + digest,
		"quay.io/a/b-reloader:v1": "quay.io/a/b-reloader@" + digest,
	}
	out := string(Rewrite(manifest, pins))
	for _, want := range []string{`image: "quay.io/a/b@` + digest + `"`, `--reloader=quay.io/a/b-reloader@` + digest, `image: quay.io/a/b:v1.2`, `--other=quay.io/a/b:v1.2`} {
		if !strings.Contains(out, want) {
			t.Errorf("rewritten manifest lacks %q:\n%s", want, out)
		}
	}
	obj := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"containers": []any{
		map[string]any{"image": "quay.io/a/b@" + digest},
		map[string]any{"image": "quay.io/a/b:v1.2"},
	}}, "image": "quay.io/prometheus/prometheus:v3"}}
	if got := strings.Join(Unpinned([]*unstructured.Unstructured{obj}), " "); got != "quay.io/a/b:v1.2 quay.io/prometheus/prometheus:v3" {
		t.Errorf("Unpinned = %s", got)
	}
	found := Find([]*unstructured.Unstructured{obj}, manifest)
	// The manifest is the unrewritten text: its image lines count too.
	if strings.Join(found, " ") != "quay.io/a/b-reloader:v1 quay.io/a/b:v1 quay.io/a/b:v1.2 quay.io/a/b@"+digest+" quay.io/prometheus/prometheus:v3 quay.io/unknown/x:v9" {
		t.Errorf("Find = %v", found)
	}
}

// Find sees references in args list items and in Pod templates held as
// ConfigMap data, and keeps already-pinned tag@digest references whole.
func TestFindTextReferences(t *testing.T) {
	t.Parallel()
	manifest := []byte(`kind: Deployment
spec:
  template:
    spec:
      containers:
        - image: ghcr.io/a/ctl:0.23.0@` + digest + `
          args:
            - --helper-image
            - "docker.io/library/busybox:1.37.0"
---
kind: ConfigMap
data:
  helperPod.yaml: |-
    spec:
      containers:
        - name: helper-pod
          image: docker.io/library/busybox:1.37.0
`)
	got := strings.Join(Find(nil, manifest), " ")
	if got != "docker.io/library/busybox:1.37.0 ghcr.io/a/ctl:0.23.0@"+digest {
		t.Fatalf("Find = %s", got)
	}
	pins := map[string]string{
		"docker.io/library/busybox:1.37.0": Pinned("docker.io/library/busybox:1.37.0", digest, "registry.example.com/kaio"),
		"ghcr.io/a/ctl:0.23.0@" + digest:   Pinned("ghcr.io/a/ctl:0.23.0@"+digest, digest, "registry.example.com/kaio"),
	}
	out := string(Rewrite(manifest, pins))
	if strings.Contains(out, "docker.io/") || strings.Contains(out, "ghcr.io/") || strings.Count(out, "registry.example.com/kaio/") != 3 {
		t.Fatalf("Rewrite:\n%s", out)
	}
}
