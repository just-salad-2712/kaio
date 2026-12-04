package schemagen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

const (
	apiDir     = "../../api/v1alpha1"
	schemaFile = "../../schemas/v1alpha1/platform.json"
)

// AC12: the committed schema must match the Go types.
func TestSchemaUpToDate(t *testing.T) {
	t.Parallel()
	got, err := Generate(apiDir)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(schemaFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is out of date with api/v1alpha1: run `make schema` and commit the result", schemaFile)
	}
}

func compile(t *testing.T, path string) *jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile(abs)
	if err != nil {
		t.Fatalf("compile %s: %v", path, err)
	}
	return s
}

func yamlToJSON(t *testing.T, y string) any {
	t.Helper()
	var v any
	if err := yaml.Unmarshal([]byte(y), &v); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The generated schema accepts the spec examples and rejects what the
// decoder rejects at the schema layer.
func TestSchemaAgreesWithDecoder(t *testing.T) {
	t.Parallel()
	s := compile(t, schemaFile)
	for _, f := range []string{"spec-example.yaml", "gitops-server.yaml", "issuers-example.yaml"} {
		b, err := os.ReadFile(filepath.Join("../config/testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(yamlToJSON(t, string(b))); err != nil {
			t.Errorf("%s rejected by schema: %v", f, err)
		}
	}
	const h = "apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata: {name: demo}\n"
	invalid := map[string]string{
		"unknown field":   h + "spec: {addons: {keda: {replicaz: 2}}}\n",
		"unknown addon":   h + "spec: {addons: {istio: {}}}\n",
		"bad enum":        h + "spec: {profile: prod}\n",
		"bad name":        "apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata: {name: Demo_1}\nspec: {}\n",
		"empty name":      "apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata: {name: \"\"}\nspec: {}\n",
		"missing spec":    h,
		"wrong kind":      "apiVersion: kaio.io/v1alpha1\nkind: Cluster\nmetadata: {name: demo}\nspec: {}\n",
		"replicas zero":   h + "spec: {server: {replicas: 0}}\n",
		"bad duration":    h + "spec: {addons: {monitoring: {retention: 2weeks}}}\n",
		"argocd required": h + "spec: {delivery: {mode: gitops, argocd: {path: p}}}\n",
		"port too large":  h + "spec: {metrics: {source: external, serviceRef: {namespace: m, name: p, port: 70000}}}\n",
		"partial ref":     h + "spec: {metrics: {serviceRef: {name: p}}}\n",
	}
	for name, y := range invalid {
		if err := s.Validate(yamlToJSON(t, y)); err == nil {
			t.Errorf("%s: schema accepted invalid input", name)
		}
	}
	// Empty optional formatted strings mean "unset".
	if err := s.Validate(yamlToJSON(t, h+"spec: {server: {tls: {secretName: \"\"}}}\n")); err != nil {
		t.Errorf("empty optional string rejected: %v", err)
	}
}

func TestSchemaHasDescriptions(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(schemaFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Name of the platform, a DNS-1123 label.", "RepoURL is the Git repository holding the rendered output."} {
		if !strings.Contains(string(b), want) {
			t.Errorf("schema lacks description %q", want)
		}
	}
}
