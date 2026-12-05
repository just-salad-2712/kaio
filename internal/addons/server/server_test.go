package server_test

import (
	"bytes"
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	"github.com/just-salad-2712/kaio/internal/addons/server"
	"github.com/just-salad-2712/kaio/internal/artifact"
	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/helm"
	"github.com/just-salad-2712/kaio/internal/rbac"
)

const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

const base = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  server:
    enabled: true
    image: registry.example.com/kaio@` + digest + `
    tls: TLS
    ingress: {enabled: true, host: kaio.example.com}
    auth: {allowedGroups: [platform-team]}
  addons:
    cert-manager:
      enabled: true
      defaultIssuer: selfsigned
      issuers: [{name: selfsigned, selfSigned: {}}]
      values: {replicaCount: 2}
    monitoring: {enabled: true}
`

func load(t *testing.T, body string) *config.Result {
	t.Helper()
	r := config.Validate([]byte(body), config.Options{})
	if !r.OK() {
		t.Fatalf("config: %+v", r.Diagnostics)
	}
	return r
}

func objects(t *testing.T, manifest string) []*unstructured.Unstructured {
	t.Helper()
	dec := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), 4096)
	var out []*unstructured.Unstructured
	for {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			break
		}
		if len(m) > 0 {
			out = append(out, &unstructured.Unstructured{Object: m})
		}
	}
	return out
}

func find(objs []*unstructured.Unstructured, kind, name string) *unstructured.Unstructured {
	for _, o := range objs {
		if o.GetKind() == kind && o.GetName() == name {
			return o
		}
	}
	return nil
}

func render(t *testing.T, tls, mirror string) []*unstructured.Unstructured {
	t.Helper()
	body := strings.Replace(base, "TLS", tls, 1)
	if mirror != "" {
		body = strings.Replace(body, "spec:\n", "spec:\n  registry: {imageMirror: "+mirror+"}\n", 1)
	}
	r := load(t, body)
	rel, err := server.Render(r.Platform, r.Effective)
	if err != nil {
		t.Fatal(err)
	}
	if rel.Name != server.Release || rel.Namespace != server.Namespace || !strings.HasPrefix(rel.Chart.Repo, artifact.EmbeddedScheme) {
		t.Fatalf("release %+v", rel)
	}
	chart, err := (&artifact.Fetcher{}).Fetch(context.Background(), compat.Chart{Name: rel.Chart.Name, Repo: rel.Chart.Repo, Version: rel.Chart.Version, Digest: rel.Chart.Digest})
	if err != nil {
		t.Fatal(err)
	}
	m, err := helm.RenderOffline(context.Background(), rel, chart, "1.36")
	if err != nil {
		t.Fatal(err)
	}
	return objects(t, m)
}

// Spec 500 AC13 (chart part): non-root, read-only root filesystem, no
// capabilities, RuntimeDefault seccomp, image by digest, 2 replicas, PDB.
func TestChartHardening(t *testing.T) {
	t.Parallel()
	objs := render(t, "{certManager: true}", "")
	d := find(objs, "Deployment", server.Release)
	if d == nil {
		t.Fatal("no Deployment")
	}
	if n, _, _ := unstructured.NestedFieldNoCopy(d.Object, "spec", "replicas"); toYAML(n) != "2\n" {
		t.Errorf("replicas %v", n)
	}
	pod, _, _ := unstructured.NestedMap(d.Object, "spec", "template", "spec")
	if v, _, _ := unstructured.NestedBool(pod, "securityContext", "runAsNonRoot"); !v {
		t.Error("pod runAsNonRoot")
	}
	if v, _, _ := unstructured.NestedString(pod, "securityContext", "seccompProfile", "type"); v != "RuntimeDefault" {
		t.Error("seccomp")
	}
	cs, _, _ := unstructured.NestedSlice(pod, "containers")
	c := cs[0].(map[string]any)
	if c["image"] != "registry.example.com/kaio@"+digest {
		t.Errorf("image %v", c["image"])
	}
	sc := c["securityContext"].(map[string]any)
	if sc["readOnlyRootFilesystem"] != true || sc["allowPrivilegeEscalation"] != false {
		t.Errorf("container securityContext %v", sc)
	}
	if drop, _, _ := unstructured.NestedStringSlice(sc, "capabilities", "drop"); !slices.Equal(drop, []string{"ALL"}) {
		t.Errorf("capabilities %v", drop)
	}
	for _, kind := range []string{"PodDisruptionBudget", "NetworkPolicy", "Service", "ServiceAccount", "ConfigMap"} {
		if !slices.ContainsFunc(objs, func(o *unstructured.Unstructured) bool { return o.GetKind() == kind }) {
			t.Errorf("no %s", kind)
		}
	}
	// The Certificate is part of the release, so pods find their Secret.
	cert := find(objs, "Certificate", server.Release)
	if cert == nil {
		t.Fatal("no Certificate")
	}
	if n, _, _ := unstructured.NestedString(cert.Object, "spec", "issuerRef", "name"); n != "selfsigned" {
		t.Errorf("issuer %s", n)
	}
	if dns, _, _ := unstructured.NestedStringSlice(cert.Object, "spec", "dnsNames"); !slices.Contains(dns, "kaio.example.com") || !slices.Contains(dns, "kaio-server.kaio-system.svc") {
		t.Errorf("dnsNames %v", dns)
	}
	// Metrics scraping is allowed from the monitoring namespace.
	np := find(objs, "NetworkPolicy", server.Release)
	b, _ := yaml.Marshal(np.Object)
	if !strings.Contains(string(b), "kubernetes.io/metadata.name: monitoring") {
		t.Errorf("network policy:\n%s", b)
	}
}

func TestImageMirrorAndSecretTLS(t *testing.T) {
	t.Parallel()
	objs := render(t, "{secretName: my-tls}", "mirror.example.com/platform")
	d := find(objs, "Deployment", server.Release)
	b, _ := yaml.Marshal(d.Object)
	if !strings.Contains(string(b), "image: mirror.example.com/platform/kaio@"+digest) || !strings.Contains(string(b), "secretName: my-tls") {
		t.Errorf("deployment:\n%s", b)
	}
	if find(objs, "Certificate", server.Release) != nil {
		t.Error("Certificate with a referenced Secret")
	}
}

// Spec 500 AC2/AC15 (static part): the server's RBAC grants no write
// outside its namespace and no secrets access.
func TestChartRBAC(t *testing.T) {
	t.Parallel()
	objs := render(t, "{certManager: true}", "")
	cr := find(objs, "ClusterRole", rbac.ServerName)
	if cr == nil {
		t.Fatal("no ClusterRole")
	}
	rules, _, _ := unstructured.NestedSlice(cr.Object, "rules")
	for _, r := range rules {
		rule := r.(map[string]any)
		res, _, _ := unstructured.NestedStringSlice(rule, "resources")
		verbs, _, _ := unstructured.NestedStringSlice(rule, "verbs")
		if slices.Contains(res, "secrets") || slices.Contains(res, "*") {
			t.Errorf("rule %v", rule)
		}
		for _, v := range verbs {
			review := slices.Equal(res, []string{"tokenreviews"}) || slices.Equal(res, []string{"selfsubjectaccessreviews"})
			if !slices.Contains([]string{"get", "list", "watch"}, v) && (v != "create" || !review) {
				t.Errorf("cluster-wide verb %s on %v", v, res)
			}
		}
	}
	role := find(objs, "Role", rbac.ServerName)
	if role == nil || role.GetNamespace() != server.Namespace {
		t.Fatalf("role %v", role)
	}
	m := find(objs, "Role", "kaio-server-metrics")
	if m == nil || m.GetNamespace() != "monitoring" {
		t.Fatal("no metrics Role")
	}
	if names, _, _ := unstructured.NestedSlice(m.Object, "rules"); !strings.Contains(toYAML(names), "prometheus-operated:9090") {
		t.Errorf("metrics role %s", toYAML(names))
	}
	if find(objs, "Role", "kaio-server-argocd") != nil {
		t.Error("argocd Role outside gitops mode")
	}
	// Without the monitoring addon there is no Prometheus Service, and no
	// Role in a namespace that may not exist.
	r := load(t, strings.Replace(strings.Replace(base, "TLS", "{certManager: true}", 1), "    monitoring: {enabled: true}\n", "", 1))
	rel, err := server.Render(r.Platform, r.Effective)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rel.Values["metricsService"]; ok {
		t.Errorf("metricsService without monitoring: %v", rel.Values["metricsService"])
	}
}

func toYAML(v any) string {
	b, _ := yaml.Marshal(v)
	return string(b)
}

// ADR-0018: templates/rbac.yaml is generated from internal/rbac.
func TestChartRBACUpToDate(t *testing.T) {
	t.Parallel()
	want, err := rbac.ServerChartTemplate()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../../charts/kaio-server/templates/rbac.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("charts/kaio-server/templates/rbac.yaml is stale: run make chart-rbac")
	}
}

// The server's kaio.yaml loads in the pod: values are inlined, paths
// that only exist on the CLI's machine are gone.
func TestConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/extra.yaml", []byte("global: {leaderElection: {namespace: kube-system}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir+"/runbooks", 0o700); err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(base, "TLS", "{certManager: true}", 1)
	body = strings.Replace(body, "      values: {replicaCount: 2}\n", "      values: {replicaCount: 2}\n      valuesFiles: [extra.yaml]\n", 1)
	body += "  knowledge: {dirs: [runbooks]}\n  audit: {sink: file, path: audit.jsonl}\n"
	if err := os.WriteFile(dir+"/kaio.yaml", []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r := config.LoadFile(dir+"/kaio.yaml", config.Options{})
	if !r.OK() {
		t.Fatalf("%+v", r.Diagnostics)
	}
	out, err := server.Config(r.Platform, r.Effective)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"valuesFiles", "runbooks", "audit.jsonl"} {
		if strings.Contains(string(out), s) {
			t.Errorf("%s in server config:\n%s", s, out)
		}
	}
	back := load(t, string(out))
	got := back.Effective.Spec.Addons["cert-manager"].Values
	want := r.Effective.Spec.Addons["cert-manager"].Values
	if toYAML(got) != toYAML(want) || !strings.Contains(toYAML(got), "leaderElection") {
		t.Errorf("values %s, want %s", toYAML(got), toYAML(want))
	}
}

// ADR-0019: in oidc mode the Secrets are mounted as files (the server has
// no Secret RBAC) and the issuer is reachable on 443.
func TestChartOIDC(t *testing.T) {
	t.Parallel()
	body := strings.Replace(base, "TLS", "{certManager: true}", 1)
	body = strings.Replace(body, "    auth: {allowedGroups: [platform-team]}\n",
		"    auth:\n      mode: oidc\n      allowedGroups: [platform-team]\n      oidc: {issuerURL: \"https://idp.example.com\", clientID: kaio, clientSecretRef: {name: kaio-oidc}, sessionKeyRef: {name: kaio-session}}\n", 1)
	r := load(t, body)
	rel, err := server.Render(r.Platform, r.Effective)
	if err != nil {
		t.Fatal(err)
	}
	chart, err := (&artifact.Fetcher{}).Fetch(context.Background(), compat.Chart{Name: rel.Chart.Name, Repo: rel.Chart.Repo, Version: rel.Chart.Version, Digest: rel.Chart.Digest})
	if err != nil {
		t.Fatal(err)
	}
	m, err := helm.RenderOffline(context.Background(), rel, chart, "1.36")
	if err != nil {
		t.Fatal(err)
	}
	objs := objects(t, m)
	d := toYAML(find(objs, "Deployment", server.Release).Object)
	for _, want := range []string{
		"--session-key-file=/var/run/kaio/session/key", "--oidc-client-secret-file=/var/run/kaio/oidc/client-secret",
		"secretName: kaio-session", "secretName: kaio-oidc", "path: client-secret",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("deployment lacks %q:\n%s", want, d)
		}
	}
	if np := toYAML(find(objs, "NetworkPolicy", server.Release).Object); !strings.Contains(np, "cidr: 0.0.0.0/0") || !strings.Contains(np, "port: 443") {
		t.Errorf("network policy:\n%s", np)
	}
	if strings.Contains(toYAML(find(objs, "ClusterRole", rbac.ServerName).Object), "secrets") {
		t.Error("secrets in the server ClusterRole")
	}
	// kubernetes mode mounts nothing and opens no IdP egress.
	plain := toYAML(find(render(t, "{certManager: true}", ""), "Deployment", server.Release).Object)
	if strings.Contains(plain, "session-key") {
		t.Errorf("session key in kubernetes mode:\n%s", plain)
	}
}
