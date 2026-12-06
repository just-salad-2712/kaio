---
spec: 200
title: Addon interface, dependency graph, wiring & lifecycle engine
status: accepted
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [spec-001, spec-100, ADR-0005, ADR-0006, ADR-0012, spec-400]
personas: [P1, P2, P3]
use_cases: [UC1, UC2, UC3, UC5, UC7]
---

# Addon interface, dependency graph, wiring & lifecycle engine

## 1. Problem
Each addon has its own install order constraints, readiness signals, and
integration points with other addons. When this logic is scattered across
scripts, every new addon multiplies the chance of partial installs,
non-idempotent applies, unpinned artifacts, and tools that need more
privilege than they should.

## 2. Goals
- One small interface every addon implements; side effects live in one engine.
- Deterministic dependency graph and apply order.
- Cross-addon wiring that appears only when both sides are enabled.
- Idempotent `plan`/`apply` with an exact diff.
- Every chart and image pinned and verifiable; air-gap via mirrors.
- Least privilege enforced by types, not by convention.

## 3. Non-goals
- External plugins / Addon Packs (v0.3 spec).
- `gitops` delivery (v0.2).
- Automatic rollback of *other* addons when one fails.
- Adopting Helm releases not installed by KAIO.

## 4. Proposal

### 4.1 Addon interface (`pkg/addon`)
Addons are **mostly pure**: they describe, the engine acts.

```go
type Addon interface {
    Meta() Meta                                   // name, default namespace, docs URL
    Dependencies(cfg Config) []Dependency         // Hard | Soft
    ControlledKeys(cfg Config) []string           // Helm keys owned by typed fields/wiring (spec 100 §4.4)

    // Pure: no cluster access. Deterministic for the same input.
    Render(ctx context.Context, in RenderInput) (Release, error)       // chart ref + digest, merged values
    Wiring(ctx context.Context, in WiringInput) ([]Object, error)      // cross-addon objects

    // Read-only cluster access via a client that cannot write or read Secrets.
    Readiness(ctx context.Context, c ReadClient, in Release) (Health, error)
    Doctor(ctx context.Context, c ReadClient, in DoctorInput) ([]Finding, error)
}
```

- `ReadClient` exposes only get/list/watch and **refuses `Secret`** at the
  client layer. Addons never receive a write-capable client.
- **Doctor rules** *(amended 2026-12-05, M6)*: rules live in a rule registry
  (`internal/doctor`), one `Rule` per ID with the addon it diagnoses, not as a
  method of `Addon`: storage, platform and security rules must run on clusters
  where the addon is not enabled (spec 230 §4.3), and rules share one cached,
  paginated list per kind per run (§4.10). Rules receive the `ReadClient`
  only.
- **Cluster facts:** `RenderInput.Facts` carries read-only observations made
  before render by the caller (today: CSIDrivers not installed by KAIO for the
  platform, spec 230 AC8). Render stays pure: the same config and facts give
  the same output. Offline renders (`kaio render`, golden tests) pass no facts.
  An addon that changes its output because of a fact explains it with
  `Noter.Notes`; notes appear in the plan.
- Built-in addons register in `internal/addons/registry`; names are unique;
  registration validates the whole graph (cycles, unknown dependencies).

### 4.2 Dependencies & DAG
| Kind | Meaning | If dependency disabled |
|---|---|---|
| `Hard` | must be installed and Ready first | validation error `E_DEPENDENCY_MISSING` |
| `Soft` | ordering + wiring only | addon installs; wiring skipped |

- Topological sort; ties broken by addon name → same order every run.
- MVP graph: `cert-manager` → (`keda`, `kyverno`) soft; `storage` →
  `monitoring` soft (its PVCs may use KAIO StorageClasses).
  All wiring runs in a final phase, so `ServiceMonitor` ordering needs no edges.
  **MVP apply order** (all enabled): `cert-manager`, `keda`, `kyverno`,
  `storage`, `monitoring`; a subset keeps this relative order.
- **Early wiring:** an addon whose objects later addons need at install time
  (StorageClasses) implements `EarlyWirer`. Its early objects are applied right
  after its last release when the wiring changed, and again with the final
  wiring phase, which owns them (hash, prune).
- `Dependencies(nil)` returns every dependency an addon can ever declare;
  registration validates that superset. For a config, the result is a subset
  with the same kind per name; anything else is `E_INTERNAL` (a KAIO bug).

### 4.3 Lifecycle phases (`kaio plan` / `kaio apply`)
1. **Load** — parse + validate config (spec 100 layers 1–3).
2. **Preflight** — cluster version, compat matrix, permission check via
   `SelfSubjectAccessReview`, lock availability, foreign-release detection.
3. **Render** — pure render of all enabled addons and wiring.
4. **Diff** — produces a plan (create/update/delete per object, no Secret
   contents; Secret objects shown as name only). Two modes, recorded in the
   plan as `diffMode`:
   - `server` — Helm server-side dry-run + server-side-apply dry-run. Most
     accurate (admission/defaulting applied), but Kubernetes authorizes
     dry-run like a real write, so it **requires the applier identity**.
     Default for `kaio apply`.
   - `client` — render locally and compare with live objects fetched via
     `ReadClient` (normalized three-way diff). Works with `kaio-reader`.
     Default for `kaio plan` when the identity lacks write permission
     (checked via `SelfSubjectAccessReview`); may miss admission-time mutations,
     which the output states.
5. **Apply** (apply only) — per addon in DAG order: CRDs → release → wait for
   `Readiness` (default timeout 5m, configurable) → next addon.
   CRDs shipped in a chart's `crds/` directory are **not upgraded by Helm**;
   the engine therefore applies them itself with server-side apply (field
   manager `kaio`) before installing/upgrading the release. CRDs are never
   deleted by apply or uninstall (except `uninstall --purge`).
6. **Wire** — server-side apply of wiring objects with field manager `kaio`.
7. **Verify** — `Readiness` for all; summary + audit record.

Server-mode object diff: the release manifest of a Helm server-side dry-run is
compared object by object with the deployed release's manifest (create /
update / delete; contents are only hashed, so Secrets show by name); CRDs of
`crds/` are compared with a server-side-apply dry-run. Helm keeps its release
storage in Secrets of the release namespace, which only the applier identity
reads; read paths use the installation record (§4.4).

Plans have a content hash; `kaio apply --plan <file>` applies exactly that
plan and refuses if the cluster drifted since it was produced.

Change detection: each release carries the hash of its inputs (chart digest,
namespace, merged values) and the wiring a hash of all wiring objects; the
installation record stores these hashes (never the values). Equal hashes mean
`unchanged`, so an unchanged config yields an empty plan and no writes. A
plan records the installation record it was computed against
(`baseRecord`); apply refuses it with `E_PLAN_STALE` when the record has
changed since. Releases of addons no longer enabled are uninstalled in
reverse apply order; wiring objects no longer rendered are pruned.

### 4.4 Ownership, idempotency, locking
- Helm release name `kaio-<addon>`; all objects labelled
  `kaio.io/platform: <metadata.name>`. Objects the engine applies itself
  (wiring, `crds/` CRDs) and Helm release records are labelled
  `app.kubernetes.io/managed-by: kaio`; objects rendered by a chart keep
  `app.kubernetes.io/managed-by: Helm`, which Helm's ownership check requires
  (e.g. to re-adopt CRDs kept by an earlier uninstall).
- A release or CRD of the same addon not managed by KAIO → `E_FOREIGN_RELEASE`;
  KAIO never takes it over in v0.1.
- Re-applying an unchanged config yields an empty plan and no API writes.
- **Installation record:** after each apply, the engine writes a non-secret
  record (`ConfigMap` `kaio-system/kaio-installation-<platform>`, later a CRD)
  with addon versions, chart digests, plan hash, and timestamp. Read paths
  (`status`, `doctor`, client-side `plan`, MCP, Web UI) use this record and
  never Helm's Secret-backed release storage.
- A `Lease` (`kaio-system/kaio-apply-lock`) prevents concurrent applies;
  stale locks expire after the apply timeout and are taken over with
  optimistic concurrency; a late release by a stale holder is refused.
- The installation record is the first user of the `Store` Kubernetes
  backend (ADR-0005): store key `installation/<platform>` ↔ ConfigMap
  `kaio-installation-<platform>`, labelled `kaio.io/store=true`, key in the
  annotation `kaio.io/store-key`. The lock uses the Lease API directly.

### 4.5 Failure handling
- Apply stops at the first addon that fails; earlier healthy addons stay.
- Failed **upgrade** → Helm rollback of that release only.
- Failed **first install** → that release is uninstalled unless `--keep-failed`.
- Every outcome (success, failure, rollback) is an audit record.

### 4.6 Compatibility matrix & artifact pinning (`internal/compat/matrix.yaml`, embedded)
Per addon version: chart repo/name/version, **chart digest** (OCI digest or
sha256 of the `.tgz`), **image digests**, supported Kubernetes range, peer
constraints (e.g. KEDA version ↔ Prometheus Operator CRD version), and the
SPDX `license` + `upstream` of the addon and of each `component` from another
project that ships its own image (ADR-0011 §3, ADR-0014 §4). Licenses outside
the ADR-0014 §2 allowlist fail matrix loading (and therefore CI).
- Charts are verified against the digest before rendering; mismatch → `E_ARTIFACT_DIGEST`.
- All rendered images are rewritten to `image@sha256:...` (and to the mirror if set).
  Each entry's `images` lists `ref` (the `registry/repo:tag` the charts render) and
  `digest` (an index digest for multi-arch images). The Helm post-renderer replaces
  every occurrence of a `ref` (in `image` fields and in flag values such as
  `--prometheus-config-reloader=<ref>`, hooks included) by
  `<registry>/<repo>@<digest>`; with `registry.imageMirror` the registry host is
  replaced by the mirror prefix and the repository path kept
  (`quay.io/jetstack/x` → `<imageMirror>/jetstack/x@sha256:…`). An `image` field
  left without a digest fails the release with `E_IMAGE_UNPINNED` (e.g. a user
  value enabling an image the matrix does not list).
- With `registry.chartMirror` (`oci://…`), charts are pulled over OCI as
  `<chartMirror>/<chart>:<version>` (credentials from `helm registry login` or the
  Docker config) and verified against the same digest.
- Upstream charts not published in any Helm repository are vendored and embedded
  in the binary (`repo: embedded://<name>-<version>`, ADR-0015); the digest is
  the sha256 of a deterministic `.tgz` of the embedded directory.
- `helm test` hooks are neither rendered nor installed: they are upstream test
  pods with unpinned images and no role in an install.
- `images` are generated by `hack/pin-images` (`make pin-images`): it renders every
  entry offline with all addons enabled and the `production` profile and resolves
  each tag at its registry. `hack/verify-matrix` re-checks chart digests and
  reports image tags that moved; KAIO keeps deploying the pinned digest.
- `kaio mirror list [-f kaio.yaml | --all]` is generated from this matrix: charts
  and images with digests, source and mirror target.
- `plan -o json` lists the image references each release deploys.
- CI test: every entry has chart + image digests; no tag-only references.
- Charts are fetched over HTTPS from the repository index (`HTTPS_PROXY`
  honoured), verified, then cached content-addressed (`sha256-<hex>.tgz`);
  a cached file is re-verified on every use. A `compat matrix` workflow
  re-downloads every pinned chart on matrix changes and weekly.

### 4.7 Wiring contract
Wiring objects are owned by the *consumer* side and declared in `Wiring()`:

| Producer | Consumer | Objects |
|---|---|---|
| monitoring | cert-manager, keda, kyverno | `ServiceMonitor`, `PrometheusRule` |
| cert-manager | keda, kyverno | `Issuer`/`Certificate` for webhooks (when enabled) |
| monitoring | storage | `PrometheusRule` with PVC usage alerts; autoresizer Prometheus URL (values) |
| monitoring | keda | default Prometheus server address (`ConfigMap` `kaio-prometheus`, key `serverAddress`; KEDA has no chart value for it) |

Disabling a producer removes the corresponding wiring on the next apply.

### 4.8 Read access inventory (`kaio-reader`)
Explicit, minimal, and generated by `kaio rbac --role reader` (cluster-wide
unless noted):

| API group | Resources | Verbs | Why |
|---|---|---|---|
| core | pods, services, endpoints, nodes, namespaces, persistentvolumes, persistentvolumeclaims, events, serviceaccounts, resourcequotas | get, list, watch | status, doctor, storage, security rules |
| core | configmaps — **only in `kaio-system`** (namespaced Role) | get, list, watch | installation record, reports |
| apps | deployments, daemonsets, statefulsets, replicasets | get, list, watch | readiness, workload rules |
| events.k8s.io | events | get, list, watch | evidence |
| autoscaling | horizontalpodautoscalers | get, list, watch | `keda.hpa-conflict` |
| networking.k8s.io | ingresses, ingressclasses | get, list, watch | `platform.ingress-nginx-retired` |
| apiregistration.k8s.io | apiservices | get, list, watch | `keda.metrics-apiserver-unavailable` |
| rbac.authorization.k8s.io | roles, rolebindings, clusterroles, clusterrolebindings | get, list, watch | `--security` rules |
| storage.k8s.io | storageclasses, volumeattachments, csidrivers, csinodes | get, list, watch | storage rules |
| apiextensions.k8s.io | customresourcedefinitions | get, list, watch | compat, foreign-release detection |
| admissionregistration.k8s.io | validating/mutatingwebhookconfigurations | get, list, watch | webhook rules |
| addon CRD groups | cert-manager.io, acme.cert-manager.io, monitoring.coreos.com, keda.sh, kyverno.io, policies.kyverno.io, wgpolicyk8s.io, snapshot.storage.k8s.io | get, list, watch | addon status, PolicyReports |
| core | services/proxy — **`resourceNames`: the one Prometheus Service** | get | CLI metrics access (§4.9) |
| core | configmaps — **`resourceNames`: `argocd-cm`**, Role in the Argo CD namespace, gitops mode only | get | `gitops.argocd-app-health-disabled` (spec 210) |
| authorization.k8s.io | selfsubjectaccessreviews | create | permission checks (no cluster change) |

Addon CRD groups list their resources explicitly (never `*`); the exact
output is the golden file `internal/rbac/testdata/reader.yaml`. The
`services/proxy` rule is a Role in the Prometheus namespace whose single
`resourceNames` entry is `<service>:<port>` as used in the proxy path; with
`metrics.source: kaio` that is `prometheus-operated:9090` in the monitoring
addon's namespace, with `serviceRef` the referenced Service, and with an
external `url` the rule is omitted.

Never granted: `secrets`, `pods/log`, `pods/exec`, `pods/portforward`,
`nodes/proxy`, cluster-wide `configmaps`, any write verb. **KAIO does not read
container logs in beta** — logs often contain credentials; evidence comes from
status, conditions, and events only.

### 4.9 Metrics access (Prometheus)
Doctor rules that need metrics (storage usage, rightsizing, target health)
query Prometheus with PromQL, read-only:
- **Source** (spec 100 `spec.metrics`): KAIO's own `monitoring` addon by
  default, or an existing Prometheus/Thanos/Mimir endpoint (`url`, or an
  in-cluster `serviceRef`), with optional bearer token **by Secret reference**
  (read only by the component that needs it — kaio-server via a named-Secret Role).
- **CLI outside the cluster:** reaches an in-cluster Prometheus through the API
  server service proxy, permitted only for the single named Service
  (`resourceNames`); or uses `url` directly.
- **kaio-server in-cluster:** calls the Prometheus Service directly; its
  NetworkPolicy allows egress only to that Service (spec 500).
- Queries are fixed templates compiled into the binary (no user-supplied
  PromQL through MCP/UI), with per-query timeouts and result limits.
- If metrics are unavailable, metric-based rules report `metrics-unavailable`
  (info) instead of guessing.

### 4.10 Upgrades, version skew, API load
- **Addon upgrades:** change `version` in `kaio.yaml` (must exist in the compat
  matrix) → `plan` → `apply`. New addon versions arrive with new KAIO releases
  (embedded matrix). Doctor `platform.addon-update-available` (info) lists
  newer matrix versions, and `high` when the running version has a known
  security advisory recorded in the matrix.
- **KAIO version skew:** the installation record stores the KAIO version that
  wrote it. An older KAIO refuses to `apply` over a record written by a newer
  minor (`E_KAIO_DOWNGRADE`); read-only commands still work with a warning.
- **API server load:** list calls are paginated (limit 500), client QPS/burst
  default 20/40 (configurable), scans reuse a single informer cache per run.
- **Corporate proxies:** chart/OCI pulls honour `HTTPS_PROXY`/`NO_PROXY`;
  in-cluster traffic is never proxied.

## 5. Security considerations
- **Least privilege by type:** addons only get `ReadClient`; the engine alone
  holds the applier client. `ReadClient` refuses `Secret` reads (unit-tested).
- **RBAC:** `kaio-applier` ClusterRole is generated from what the enabled
  addons render (namespaces, CRDs, cluster-scoped kinds) and printed by
  `kaio rbac --role applier`; `kaio-reader` has no `secrets` access.
- **Supply chain:** digest verification for charts and images; no `latest`
  or tag-only references can be rendered.
- **Plans** never contain Secret data; Secret objects appear by name only.
- **Audit:** apply start/end, per-addon result, plan hash, actor (kube identity).
- **Air-gap:** with mirrors set, no network access outside the mirrors is attempted.

## 6. Acceptance Criteria
- [x] AC1: Registering built-in addons with a cycle or an unknown dependency fails at startup with the cycle path (unit test).
- [x] AC2: For any config, the computed apply order is identical across 100 runs and equals the documented MVP order.
- [x] AC3: A `Hard` dependency that is disabled yields `E_DEPENDENCY_MISSING` in `validate`.
- [x] AC4: `Render` and `Wiring` of every built-in addon are pure: golden-file tests pass with no cluster and no network.
- [x] AC5: `ReadClient` returns an error for any `Secret` get/list/watch and exposes no write methods (compile-time + unit test).
- [x] AC6: On kind, applying the same config twice results in an empty second plan and zero write API calls (audit + API server audit log check).
- [x] AC7: With `monitoring` disabled then enabled, `ServiceMonitor`s for the other addons appear; disabling again removes them.
- [x] AC8: A pre-existing, non-KAIO Helm release of an addon causes `E_FOREIGN_RELEASE` in `plan` and no changes.
- [x] AC9: Two concurrent `kaio apply` runs: exactly one proceeds; the other exits with `E_LOCKED`.
- [x] AC10: A chart whose digest differs from the matrix fails with `E_ARTIFACT_DIGEST` before any API call.
- [x] AC11: Every image in rendered manifests is referenced by digest; with `imageMirror` set, every image starts with the mirror prefix.
- [x] AC12: A failing upgrade of one addon rolls back only that release; other addons remain unchanged and Ready.
- [x] AC13: `kaio apply --plan p.json` refuses when the cluster changed after the plan was created (`E_PLAN_STALE`).
- [x] AC14: `kaio rbac --role reader` contains no rule granting access to `secrets` and no write verbs.
- [x] AC15: With only `kaio-reader`, `kaio plan` succeeds in `client` mode, reports `diffMode: client`, and issues no dry-run or write requests (API audit log check).
- [x] AC16: After `kaio apply`, the installation record exists, contains no Secret data, and `kaio status` reads versions from it without any `secrets` request.
- [x] AC17: `kaio rbac --role reader` equals the §4.8 inventory exactly (golden test); it grants no `secrets`, `pods/log`, `pods/exec`, `nodes/proxy`, cluster-wide `configmaps`, or write verbs, and `services/proxy` only with a single `resourceNames` entry.
- [ ] AC18: Upgrading an addon whose chart ships CRDs in `crds/` updates those CRDs (server-side apply) before the release upgrade; uninstall without `--purge` leaves CRDs in place.
- [ ] AC19: With `spec.metrics.url` pointing to an external Prometheus, metric-based rules work; with metrics unreachable, they emit `metrics-unavailable` and no other metric finding.
- [ ] AC20: An installation record written by a newer KAIO minor makes `apply` fail with `E_KAIO_DOWNGRADE` while `status`/`doctor` still run.
- [ ] AC21: A doctor run on a cluster with 5,000 pods issues only paginated lists and stays within the configured QPS (client metrics assertion).

## 7. Alternatives considered
- **Addons perform their own installs:** flexible, but spreads side effects and privileges across every addon.
- **Helmfile/Argo CD under the hood for `direct`:** extra binaries and less control over dry-run diffs; Helm SDK is enough.
- **Wiring via Helm values only:** some wiring needs standalone objects (`ServiceMonitor`, `Certificate`).

## 8. Open questions
- Helm v3 vs v4 SDK: pick the newest stable major whose server-side dry-run fits §4.3 (decide in implementation PR, record in ADR).
