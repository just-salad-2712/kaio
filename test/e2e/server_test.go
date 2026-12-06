//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	appsv1 "k8s.io/api/apps/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/internal/scan"
	storekube "github.com/just-salad-2712/kaio/internal/store/kube"
)

const (
	serverName    = "kaio-server"
	viewersNS     = "kaio-e2e-viewers"
	outsidersNS   = "kaio-e2e-outsiders"
	serverSA      = "system:serviceaccount:" + systemNS + ":" + serverName
	serverTLSName = "kaio-server-tls"
)

const serverConfig = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  server:
    enabled: true
    image: IMAGE
    scanInterval: 1m
    tls: {certManager: true}
    auth:
      allowedGroups: ["system:serviceaccounts:` + viewersNS + `"]
  addons:
    cert-manager:
      enabled: true
      defaultIssuer: selfsigned
      issuers:
        - name: selfsigned
          selfSigned: {}
`

// TestServer installs kaio-server from the embedded chart with an image
// built from this commit (ADR-0018) and checks spec 500 on kind.
func TestServer(t *testing.T) {
	image := envOrSkip(t, "KAIO_E2E_SERVER_IMAGE")
	e := newEnv(t)
	cfg := e.writeConfig("server.yaml", strings.Replace(serverConfig, "IMAGE", image, 1))
	ctx := context.Background()
	step := func(name string, fn func(t *testing.T)) {
		if !t.Run(name, fn) {
			t.FailNow()
		}
	}
	t.Cleanup(func() {
		for _, ns := range []string{viewersNS, outsidersNS} {
			_ = e.c.Delete(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})
		}
	})

	step("kaio-system enforces the restricted Pod Security Standard (500-AC13)", func(t *testing.T) {
		e.waitNoTerminatingNamespaces()
		ns := &corev1.Namespace{}
		err := e.c.Get(ctx, client.ObjectKey{Name: systemNS}, ns)
		if apierrors.IsNotFound(err) {
			ns = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: systemNS}}
			err = e.c.Create(ctx, ns)
		}
		if err != nil {
			t.Fatal(err)
		}
		if ns.Labels == nil {
			ns.Labels = map[string]string{}
		}
		ns.Labels["pod-security.kubernetes.io/enforce"] = "restricted"
		ns.Labels["pod-security.kubernetes.io/enforce-version"] = "latest"
		if err := e.c.Update(ctx, ns); err != nil {
			t.Fatal(err)
		}
	})

	step("apply deploys 2 Ready replicas (500-AC1, AC13)", func(_ *testing.T) {
		e.mustKaio("apply", "-f", cfg)
		e.eventually("kaio-server 2/2 Ready", func(ctx context.Context) (bool, error) {
			d := &appsv1.Deployment{}
			if err := e.c.Get(ctx, client.ObjectKey{Namespace: systemNS, Name: serverName}, d); err != nil {
				return false, err
			}
			return d.Status.ReadyReplicas == 2 && d.Status.UpdatedReplicas == 2, nil
		})
	})

	// Identities: a viewer in allowedGroups and an outsider.
	viewer := e.saToken(t, viewersNS, "viewer")
	outsider := e.saToken(t, outsidersNS, "outsider")

	// E7 extended (500-AC8): canary values the server must never return.
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	canary := "FAKE-CANARY-" + strings.ToUpper(hex.EncodeToString(b)) + "-DO-NOT-USE"
	for _, ns := range []string{viewersNS, systemNS} {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-canary", Namespace: ns,
			Annotations: map[string]string{"kaio.io/e2e-canary": canary}},
			StringData: map[string]string{"token": canary, "password": canary}}
		if err := e.c.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.c.Delete(context.Background(), s) })
	}

	pod := e.readyServerPod(t)
	api := e.forward(t, pod, 8443)
	hc := e.serverClient(t)
	var responses bytes.Buffer
	get := func(t *testing.T, path, token string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+api+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		responses.Write(body)
		return resp.StatusCode, body
	}

	step("401 without a token, 403 outside allowedGroups, 200 for a viewer (500-AC3)", func(t *testing.T) {
		for _, p := range []string{"/api/v1alpha1/status", "/api/v1alpha1/findings", "/mcp", "/nope"} {
			if code, _ := get(t, p, ""); code != http.StatusUnauthorized {
				t.Errorf("%s without token: %d", p, code)
			}
			if code, _ := get(t, p, outsider); code != http.StatusForbidden {
				t.Errorf("%s as outsider: %d", p, code)
			}
		}
		if code, body := get(t, "/api/v1alpha1/status", viewer); code != http.StatusOK {
			t.Errorf("status as viewer: %d %s", code, body)
		}
	})

	st := storekube.New(e.cw(t), systemNS)
	step("the leader stores a scan; findings come from it", func(t *testing.T) {
		e.eventually("a stored scan", func(ctx context.Context) (bool, error) {
			ms, err := scan.List(ctx, st)
			return len(ms) > 0, err
		})
		code, body := get(t, "/api/v1alpha1/findings?security=true", viewer)
		if code != http.StatusOK || !json.Valid(body) {
			t.Fatalf("findings: %d %s", code, body)
		}
		for _, p := range []string{"/api/v1alpha1/plan", "/api/v1alpha1/audit", "/api/v1alpha1/knowledge/search?q=certificate"} {
			if code, body := get(t, p, viewer); code != http.StatusOK {
				t.Errorf("%s: %d %s", p, code, body)
			}
		}
	})

	sw := &mcpSweep{}
	step("MCP over /mcp with bearer auth (500-AC9)", func(t *testing.T) {
		tr := &mcp.StreamableClientTransport{
			Endpoint:   "https://" + api + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token: viewer, rt: hc.Transport}, Timeout: 2 * time.Minute},
		}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "kaio-e2e", Version: "1"}, nil).Connect(ctx, tr, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		sw.cs = cs
		tools, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, tl := range tools.Tools {
			names = append(names, tl.Name)
		}
		if len(names) != 8 || slices.Contains(names, "kaio_apply") {
			t.Fatalf("tools %v", names)
		}
		env := envelopeOf(t, sw.tool(t, "kaio_doctor", map[string]any{"security": true}))
		if !env.ClusterData.Untrusted {
			t.Error("clusterData not marked untrusted")
		}
		sw.tool(t, "kaio_status", nil)
		sw.tool(t, "kaio_list_addons", nil)
		sw.tool(t, "kaio_plan", nil)
		sw.tool(t, "kaio_search_knowledge", map[string]any{"query": "certificate expiring", "limit": 5})
		sw.tool(t, "kaio_get_runbook", map[string]any{"addon": "cert-manager", "symptom": "not ready"})
		sw.tool(t, "kaio_explain_finding", map[string]any{"id": "cert-manager.certificate-not-ready"})
		for _, uri := range []string{"kaio://config", "kaio://catalog"} {
			sw.resource(t, uri)
		}
		// Not an allowed group: the MCP session cannot be opened.
		bad := &mcp.StreamableClientTransport{
			Endpoint:   "https://" + api + "/mcp",
			HTTPClient: &http.Client{Transport: bearer{token: outsider, rt: hc.Transport}, Timeout: time.Minute},
		}
		if s, err := mcp.NewClient(&mcp.Implementation{Name: "kaio-e2e", Version: "1"}, nil).Connect(ctx, bad, nil); err == nil {
			_ = s.Close()
			t.Error("outsider connected to /mcp")
		}
	})

	step("no canary, token or bearer in responses, logs, metrics or audit (500-AC8)", func(t *testing.T) {
		metrics := e.forward(t, pod, 9090)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+metrics+"/metrics", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		m, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(m), "kaio_") {
			t.Errorf("no kaio metrics:\n%.2000s", m)
		}
		logs := e.serverLogs(t)
		if !strings.Contains(logs, `"kind":"audit"`) {
			t.Error("no audit records in the server logs")
		}
		all := responses.String() + sw.outputs.String() + string(m) + logs
		for name, leak := range map[string]string{"canary": canary, "viewer token": viewer, "outsider token": outsider} {
			if strings.Contains(all, leak) {
				t.Errorf("%s appears in a response, log line or metric", name)
			}
		}
	})

	step("deleting the leader hands scans to another replica within 30s (500-AC1)", func(t *testing.T) {
		lease := &coordinationv1.Lease{}
		if err := e.c.Get(ctx, client.ObjectKey{Namespace: systemNS, Name: scan.LeaseName}, lease); err != nil {
			t.Fatal(err)
		}
		old := ptrString(lease.Spec.HolderIdentity)
		if old == "" {
			t.Fatal("no scanner leader")
		}
		deleted := time.Now()
		if err := e.c.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: systemNS, Name: old}}); err != nil {
			t.Fatal(err)
		}
		var holder string
		for time.Since(deleted) < 30*time.Second {
			l := &coordinationv1.Lease{}
			if err := e.c.Get(ctx, client.ObjectKey{Namespace: systemNS, Name: scan.LeaseName}, l); err == nil {
				if h := ptrString(l.Spec.HolderIdentity); h != "" && h != old {
					holder = h
					break
				}
			}
			time.Sleep(time.Second)
		}
		if holder == "" {
			t.Fatalf("leader %s not replaced within 30s", old)
		}
		t.Logf("leader %s → %s after %s", old, holder, time.Since(deleted).Round(time.Second))
		// The new leader scans as soon as it leads.
		e.eventually("a scan started by the new leader", func(ctx context.Context) (bool, error) {
			ms, err := scan.List(ctx, st)
			if err != nil {
				return false, err
			}
			for _, m := range ms {
				if m.StartedAt.After(deleted.Add(-2*time.Second)) && m.StartedAt.Before(deleted.Add(30*time.Second)) {
					return true, nil
				}
			}
			return false, nil
		})
	})

	step("the server identity writes only leases and configmaps in kaio-system, reads no secrets (500-AC2, AC15)", func(t *testing.T) {
		groups := []string{"system:serviceaccounts", "system:serviceaccounts:" + systemNS, "system:authenticated"}
		as := func(verb, group, res, ns string) bool {
			return e.canAs(t, serverSA, groups, verb, group, res, ns)
		}
		for _, c := range []struct{ verb, group, res, ns string }{
			{"create", "coordination.k8s.io", "leases", systemNS},
			{"update", "coordination.k8s.io", "leases", systemNS},
			{"create", "", "configmaps", systemNS},
			{"delete", "", "configmaps", systemNS},
			{"list", "", "pods", ""},
			{"create", "authentication.k8s.io", "tokenreviews", ""},
		} {
			if !as(c.verb, c.group, c.res, c.ns) {
				t.Errorf("server cannot %s %s in %q", c.verb, c.res, c.ns)
			}
		}
		for _, c := range []struct{ verb, group, res, ns string }{
			{"get", "", "secrets", systemNS},
			{"list", "", "secrets", ""},
			{"watch", "", "secrets", systemNS},
			{"create", "", "configmaps", "default"},
			{"update", "", "configmaps", "kube-system"},
			{"create", "coordination.k8s.io", "leases", "kube-system"},
			{"patch", "", "configmaps", systemNS},
			{"delete", "", "pods", systemNS},
			{"create", "", "pods", "default"},
			{"create", "", "pods/exec", systemNS},
			{"update", "apps", "deployments", systemNS},
			{"delete", "", "namespaces", ""},
			{"create", "rbac.authorization.k8s.io", "clusterrolebindings", ""},
			{"update", "rbac.authorization.k8s.io", "roles", systemNS},
			{"create", "", "serviceaccounts/token", systemNS},
			{"impersonate", "", "users", ""},
			{"create", "cert-manager.io", "certificates", systemNS},
			{"delete", "apiextensions.k8s.io", "customresourcedefinitions", ""},
		} {
			if as(c.verb, c.group, c.res, c.ns) {
				t.Errorf("server may %s %s/%s in %q", c.verb, c.group, c.res, c.ns)
			}
		}
	})

	step("uninstall removes the server and its cluster RBAC", func(t *testing.T) {
		e.mustKaio("uninstall", "-f", cfg, "--yes")
		for _, obj := range []client.Object{&appsv1.Deployment{}, &rbacv1.ClusterRole{}, &rbacv1.ClusterRoleBinding{}} {
			ns := systemNS
			if _, ok := obj.(*appsv1.Deployment); !ok {
				ns = ""
			}
			if e.exists(obj, ns, serverName) {
				t.Errorf("%T %s left after uninstall", obj, serverName)
			}
		}
	})
}

func envOrSkip(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Skip(name + " not set")
	}
	return v
}

func ptrString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// cw is a watching client, as the kube store needs.
func (e *env) cw(t *testing.T) client.WithWatch {
	t.Helper()
	c, err := client.NewWithWatch(e.rc, client.Options{Scheme: e.c.Scheme()})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// saToken creates namespace ns and ServiceAccount name in it and returns a
// short-lived token. The token only lives in memory.
func (e *env) saToken(t *testing.T, ns, name string) string {
	t.Helper()
	ctx := context.Background()
	if err := e.c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	if err := e.c.Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	exp := int64(3600)
	tr, err := e.cs.CoreV1().ServiceAccounts(ns).CreateToken(ctx, name,
		&authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{ExpirationSeconds: &exp}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return tr.Status.Token
}

// readyServerPod returns a Ready kaio-server pod.
func (e *env) readyServerPod(t *testing.T) string {
	t.Helper()
	var name string
	e.eventually("a Ready kaio-server pod", func(ctx context.Context) (bool, error) {
		pods := &corev1.PodList{}
		if err := e.c.List(ctx, pods, client.InNamespace(systemNS), client.MatchingLabels{"app.kubernetes.io/name": serverName}); err != nil {
			return false, err
		}
		for _, p := range pods.Items {
			if p.DeletionTimestamp != nil {
				continue
			}
			for _, c := range p.Status.Conditions {
				if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
					name = p.Name
					return true, nil
				}
			}
		}
		return false, nil
	})
	return name
}

// forward port-forwards to port of pod in kaio-system and returns the
// local address. The API server proxy would strip Authorization, so the
// test talks to the pod directly.
func (e *env) forward(t *testing.T, pod string, port int) string {
	t.Helper()
	rt, upgrader, err := spdy.RoundTripperFor(e.rc)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(e.rc.Host)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + fmt.Sprintf("/api/v1/namespaces/%s/pods/%s/portforward", systemNS, pod)
	dialer := spdy.NewDialer(upgrader, &http.Client{Transport: rt}, http.MethodPost, u)
	stop, ready := make(chan struct{}), make(chan struct{})
	var out, errOut bytes.Buffer
	fw, err := portforward.NewOnAddresses(dialer, []string{"127.0.0.1"}, []string{fmt.Sprintf("0:%d", port)}, stop, ready, &out, &errOut)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- fw.ForwardPorts() }()
	t.Cleanup(func() { close(stop) })
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("port-forward to %s: %v %s", pod, err, errOut.String())
	case <-time.After(time.Minute):
		t.Fatalf("port-forward to %s: timeout", pod)
	}
	ports, err := fw.GetPorts()
	if err != nil || len(ports) != 1 {
		t.Fatalf("port-forward ports: %v %v", ports, err)
	}
	return fmt.Sprintf("127.0.0.1:%d", ports[0].Local)
}

// serverClient trusts the CA of the server's cert-manager certificate and
// expects the in-cluster service name.
func (e *env) serverClient(t *testing.T) *http.Client {
	t.Helper()
	var ca []byte
	e.eventually("the kaio-server TLS Secret", func(ctx context.Context) (bool, error) {
		s := &corev1.Secret{}
		if err := e.c.Get(ctx, client.ObjectKey{Namespace: systemNS, Name: serverTLSName}, s); err != nil {
			return false, err
		}
		ca = s.Data["ca.crt"]
		return len(ca) > 0, nil
	})
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		t.Fatal("no CA in the TLS Secret")
	}
	return &http.Client{Timeout: 2 * time.Minute, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: serverName + "." + systemNS + ".svc", MinVersion: tls.VersionTLS12},
	}}
}

// serverLogs returns the logs of every kaio-server container, including
// the previous instance of a restarted one.
func (e *env) serverLogs(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	pods := &corev1.PodList{}
	if err := e.c.List(ctx, pods, client.InNamespace(systemNS), client.MatchingLabels{"app.kubernetes.io/name": serverName}); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, p := range pods.Items {
		raw, err := e.cs.CoreV1().Pods(systemNS).GetLogs(p.Name, &corev1.PodLogOptions{}).DoRaw(ctx)
		if err != nil {
			t.Errorf("logs of %s: %v", p.Name, err)
		}
		b.Write(raw)
	}
	return b.String()
}

// bearer adds an Authorization header to each request.
type bearer struct {
	token string
	rt    http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.rt.RoundTrip(r)
}

// canAs asks the API server whether user, in groups, may perform verb.
func (e *env) canAs(t *testing.T, user string, groups []string, verb, group, res, ns string) bool {
	t.Helper()
	sub := ""
	if r, s, ok := strings.Cut(res, "/"); ok {
		res, sub = r, s
	}
	sar := &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{
		User: user, Groups: groups,
		ResourceAttributes: &authorizationv1.ResourceAttributes{Verb: verb, Group: group, Resource: res, Subresource: sub, Namespace: ns},
	}}
	out, err := e.cs.AuthorizationV1().SubjectAccessReviews().Create(context.Background(), sar, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return out.Status.Allowed
}

// waitNoTerminatingNamespaces waits for the namespaces earlier tests
// uninstalled: nothing can be created in a terminating namespace.
func (e *env) waitNoTerminatingNamespaces() {
	e.t.Helper()
	e.eventually("no terminating namespaces", func(ctx context.Context) (bool, error) {
		nss := &corev1.NamespaceList{}
		if err := e.c.List(ctx, nss); err != nil {
			return false, err
		}
		for _, n := range nss.Items {
			if n.DeletionTimestamp != nil {
				return false, fmt.Errorf("namespace %s is terminating", n.Name)
			}
		}
		return true, nil
	})
}
