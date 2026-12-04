# ADR-0012: Use the Helm v4 SDK with Kubernetes client libraries pinned in lockstep

- **Status:** accepted
- **Date:** 2026-12-04

## Context
M3/M4 (spec 200) need a Helm executor and a Kubernetes client. Spec 001 left
"minimum Helm/Kubernetes client library versions" open for the implementation
PR. The choice decides the shape of the engine (server-side apply, dry-run,
readiness waiting) and a large part of KAIO's dependency tree. It is
hard to reverse once addons and tests are built on it.

Forces:
- **Spec 200 needs:** server-side apply with field manager `kaio`, a
  server-side dry-run diff for `apply` and a client-side diff for `kaio-reader`,
  readiness waiting, rollback of one release, and charts pinned by digest
  (verified before rendering).
- **Supported clusters:** Kubernetes 1.35–1.37 (spec 001 §4.8, compat matrix).
- **Go:** ≥ 1.26 (M1). **Licenses:** Apache-2.0 compatible only (ADR-0002, ADR-0011).
- **Supply chain:** one copy of each Kubernetes library; no `replace`
  directives; govulncheck clean.

Options considered (latest releases as of 2026-12-04):

| Option | Notes |
|---|---|
| **Helm v4** `helm.sh/helm/v4` v4.3.x | Current major. Server-side apply is the default (`ServerSideApply`, `ForceConflicts`), `DryRunStrategy` (client/server), kstatus-based `WaitStrategy`, OCI via oras-go v2. Requires Go 1.26, built on Kubernetes libs v0.37. Apache-2.0, CNCF graduated. |
| Helm v3 `helm.sh/helm/v3` v3.22.x | Maintenance line. The Helm project limits v3 to bug and security fixes for a fixed period after v4's release, and that window ends before KAIO's beta has a useful lifetime. Client-side three-way merge by default. Starting on v3 means migrating soon. |
| Shell out to the `helm` binary | No library surface, but an extra binary to ship, pin and sign; brittle output parsing; violates the "single static binary" goal (spec 001 §4.8). |
| Render with the SDK, apply ourselves | Possible later for `--format manifests` (spec 210), but re-implementing release history, hooks and rollback is out of scope for beta. |

For the Kubernetes client:

| Option | Notes |
|---|---|
| **controller-runtime** v0.25.x (`client.Client`, fake client, envtest) + client-go v0.37.x | Typed and unstructured client with one API, a fake client for unit tests, and envtest for integration tests. Helm v4 already depends on it, so it costs nothing extra. Leader election (spec 500) is available from client-go. |
| Raw client-go only | Smaller API surface, but more boilerplate for unstructured objects and no fake client of comparable quality. |

## Decision
1. **Helm SDK:** `helm.sh/helm/v4`, minimum **v4.3**. The executor uses
   `pkg/action` with `ServerSideApply: true`, field manager `kaio`,
   `DryRunStrategy` server (applier) or client (reader, spec 200 §4.3), and
   the status-watcher wait strategy. Helm's release storage is used as is, with
   the default Secret driver and the applier identity only. All read paths keep
   using the installation record (spec 200 §4.4) and never Helm storage.
2. **Kubernetes libraries:** `k8s.io/{api,apimachinery,client-go,apiextensions-apiserver}`
   **v0.37.x** and `sigs.k8s.io/controller-runtime` **v0.25.x**.
   `ReadClient` (spec 200 §4.1) wraps a controller-runtime `client.Reader`
   and refuses `Secret` at that layer.
3. **Lockstep rule:** the Kubernetes library minor is the one Helm v4 is built
   on. All `k8s.io/*` modules share one minor; controller-runtime is the
   release built on that minor. They are upgraded together, and only when
   Helm moves. Dependabot groups them in one PR (`k8s` group).
4. **Skew policy:** client libraries v0.N may manage clusters N-2…N. When
   the compat matrix range moves past that window, upgrading the libraries
   is a blocking task of that release.
5. **No `replace` directives** in `go.mod`, and no vendoring of patched
   copies. A needed upstream fix waits for a release, or is recorded in an ADR.
6. **Not adopted:** shelling out to `helm`/`kubectl`, the Helm v3 SDK, and
   `k8s.io/kubectl` beyond what Helm pulls in transitively.

## Consequences
- Matches the newest supported Kubernetes minor (1.37) and needs Go 1.26,
  which M1 already requires.
- The dependency tree grows substantially (Helm pulls in cli-runtime, kubectl
  and oras-go). This is accepted: these are CNCF-governed Apache-2.0 projects.
  govulncheck and dependency review gate every bump, and SBOMs (M10) list
  them.
- Server-side apply as the default lines up with KAIO's wiring phase
  (field manager `kaio`) and spec 210 manifests. Conflicts with other field
  managers surface as errors instead of silent overwrites. `ForceConflicts`
  stays off by default.
- Follow-ups: the M3 PRs add these modules, together with a Dependabot `k8s`
  group in `.github/dependabot.yml` and a test that all `k8s.io/*` modules
  in `go.mod` share one minor.
