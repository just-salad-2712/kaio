---
spec: 200
title: Addon interface, dependency graph, wiring & lifecycle engine
status: accepted
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [spec-001, spec-100, ADR-0005, ADR-0006, ADR-0012]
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
- Built-in addons register in `internal/addons/registry`; names are unique;
  registration validates the whole graph (cycles, unknown dependencies).

### 4.2 Dependencies & DAG
| Kind | Meaning | If dependency disabled |
|---|---|---|
| `Hard` | must be installed and Ready first | validation error `E_DEPENDENCY_MISSING` |
| `Soft` | ordering + wiring only | addon installs; wiring skipped |

- Topological sort; ties broken by addon name → same order every run.
- MVP graph: `cert-manager` → (`keda`, `kyverno`) soft; `monitoring` has no deps.
  All wiring runs in a final phase, so `ServiceMonitor` ordering needs no edges.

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
6. **Wire** — server-side apply of wiring objects with field manager `kaio`.
7. **Verify** — `Readiness` for all; summary + audit record.

Plans have a content hash; `kaio apply --plan <file>` applies exactly that
plan and refuses if the cluster drifted since it was produced.

### 4.4 Ownership, idempotency, locking
- Helm release name `kaio-<addon>`; all objects labelled
  `app.kubernetes.io/managed-by: kaio`, `kaio.io/platform: <metadata.name>`.
- A release or CRD of the same addon not managed by KAIO → `E_FOREIGN_RELEASE`;
  KAIO never takes it over in v0.1.
- Re-applying an unchanged config yields an empty plan and no API writes.
- **Installation record:** after each apply, the engine writes a non-secret
  record (`ConfigMap` `kaio-system/kaio-installation-<platform>`, later a CRD)
  with addon versions, chart digests, plan hash, and timestamp. Read paths
  (`status`, `doctor`, client-side `plan`, MCP, Web UI) use this record and
  never Helm's Secret-backed release storage.
- A `Lease` (`kaio-system/kaio-apply-lock`) prevents concurrent applies;
  stale locks expire after the apply timeout. This is the first user of the
  `Store` Kubernetes backend (ADR-0005).

### 4.5 Failure handling
- Apply stops at the first addon that fails; earlier healthy addons stay.
- Failed **upgrade** → Helm rollback of that release only.
- Failed **first install** → that release is uninstalled unless `--keep-failed`.
- Every outcome (success, failure, rollback) is an audit record.

### 4.6 Compatibility matrix & artifact pinning (`internal/compat/matrix.yaml`, embedded)
Per addon version: chart repo/name/version, **chart digest** (OCI digest or
sha256 of the `.tgz`), **image digests**, supported Kubernetes range, peer
constraints (e.g. KEDA version ↔ Prometheus Operator CRD version).
- Charts are verified against the digest before rendering; mismatch → `E_ARTIFACT_DIGEST`.
- All rendered images are rewritten to `image@sha256:...` (and to the mirror if set).
- `kaio mirror list` is generated from this matrix.
- CI test: every entry has chart + image digests; no tag-only references.

### 4.7 Wiring contract
Wiring objects are owned by the *consumer* side and declared in `Wiring()`:

| Producer | Consumer | Objects |
|---|---|---|
| monitoring | cert-manager, keda, kyverno | `ServiceMonitor`, `PrometheusRule` |
| cert-manager | keda, kyverno | `Issuer`/`Certificate` for webhooks (when enabled) |
| monitoring | keda | default Prometheus server address (values, not object) |

Disabling a producer removes the corresponding wiring on the next apply.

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
- [ ] AC1: Registering built-in addons with a cycle or an unknown dependency fails at startup with the cycle path (unit test).
- [ ] AC2: For any config, the computed apply order is identical across 100 runs and equals the documented MVP order.
- [ ] AC3: A `Hard` dependency that is disabled yields `E_DEPENDENCY_MISSING` in `validate`.
- [ ] AC4: `Render` and `Wiring` of every built-in addon are pure: golden-file tests pass with no cluster and no network.
- [ ] AC5: `ReadClient` returns an error for any `Secret` get/list/watch and exposes no write methods (compile-time + unit test).
- [ ] AC6: On kind, applying the same config twice results in an empty second plan and zero write API calls (audit + API server audit log check).
- [ ] AC7: With `monitoring` disabled then enabled, `ServiceMonitor`s for the other addons appear; disabling again removes them.
- [ ] AC8: A pre-existing, non-KAIO Helm release of an addon causes `E_FOREIGN_RELEASE` in `plan` and no changes.
- [ ] AC9: Two concurrent `kaio apply` runs: exactly one proceeds; the other exits with `E_LOCKED`.
- [ ] AC10: A chart whose digest differs from the matrix fails with `E_ARTIFACT_DIGEST` before any API call.
- [ ] AC11: Every image in rendered manifests is referenced by digest; with `imageMirror` set, every image starts with the mirror prefix.
- [ ] AC12: A failing upgrade of one addon rolls back only that release; other addons remain unchanged and Ready.
- [ ] AC13: `kaio apply --plan p.json` refuses when the cluster changed after the plan was created (`E_PLAN_STALE`).
- [ ] AC14: `kaio rbac --role reader` contains no rule granting access to `secrets` and no write verbs.
- [ ] AC15: With only `kaio-reader`, `kaio plan` succeeds in `client` mode, reports `diffMode: client`, and issues no dry-run or write requests (API audit log check).
- [ ] AC16: After `kaio apply`, the installation record exists, contains no Secret data, and `kaio status` reads versions from it without any `secrets` request.

## 7. Alternatives considered
- **Addons perform their own installs:** flexible, but spreads side effects and privileges across every addon.
- **Helmfile/Argo CD under the hood for `direct`:** extra binaries and less control over dry-run diffs; Helm SDK is enough.
- **Wiring via Helm values only:** some wiring needs standalone objects (`ServiceMonitor`, `Certificate`).

## 8. Open questions
- Helm v3 vs v4 SDK: pick the newest stable major whose server-side dry-run fits §4.3 (decide in implementation PR, record in ADR).
