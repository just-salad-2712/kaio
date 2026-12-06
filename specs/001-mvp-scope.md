---
spec: 001
title: MVP scope (v0.1) & acceptance criteria
status: accepted
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [spec-000, spec-002, ADR-0004, ADR-0005, ADR-0006, ADR-0012, ADR-0016, ADR-0020]
personas: [P1, P2, P3, P4, P5]
use_cases: [UC1, UC2, UC3, UC4, UC5, UC6, UC7, UC8, UC9, UC13]
---

# MVP scope (v0.1) & acceptance criteria

## 1. Problem
See spec 000 §1. v0.1 must prove the core thesis on a small, deep slice:
**KAIO knows how addons fit together, and can show — safely and with
evidence — whether the platform is healthy and secure.**

## 2. Goals
- Install, wire, and upgrade-check 4 addons with one declarative file.
- Diagnose health, misconfiguration, and security posture with evidence.
- Serve the same evidence and platform knowledge to AI clients via read-only MCP.
- Be adoptable in read-only mode by regulated organizations (spec 000 §6, step 1).

## 3. Non-goals (v0.1)
`gitops` mode · Istio and other addons · `kaio-server`/HA · MCP over HTTP ·
MCP write tools · Addon Packs / plugins · vector retrieval · Web UI ·
non-Kubernetes storage backends · multi-cluster.

## 4. Proposal

### 4.1 Addons and wiring
| Addon | Chart (upstream) | Depends on | Wiring when peer enabled |
|---|---|---|---|
| `cert-manager` | jetstack/cert-manager | — | ServiceMonitor; expiry alert rules (monitoring) |
| `monitoring` | prometheus-community/kube-prometheus-stack | — | scrapes all enabled addons; KAIO dashboards |
| `keda` | kedacore/keda | cert-manager (optional) | webhook certs from cert-manager; default Prometheus scaler address → KAIO Prometheus; ServiceMonitor |
| `kyverno` | kyverno/kyverno + kyverno/kyverno-policies | cert-manager (optional) | ServiceMonitor; PolicyReports consumed by `doctor` |

- Install order is a DAG; **wiring objects are applied in a final phase**
  after all addon CRDs exist.
- Kyverno installs the **upstream Pod Security policies** (`kyverno/kyverno-policies`
  chart, `baseline` by default, `restricted` optional) in **Audit** mode by default;
  profile `production` may set Enforce per policy. KAIO does not fork or rewrite them.
- Profiles: `dev`, `production` (HA replicas, PDBs, persistent storage, resource requests).

### 4.2 Configuration (detailed in spec 100)
```yaml
apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  profile: production
  registry:                     # air-gap: rewrite all image/chart refs (spec 100)
    imageMirror: registry.example.com/kaio
    chartMirror: oci://registry.example.com/charts
  addons:
    cert-manager: { enabled: true }
    monitoring:   { enabled: true }
    keda:         { enabled: true }
    kyverno:      { enabled: true, policies: baseline }
```

### 4.3 CLI
| Command | Purpose |
|---|---|
| `kaio init` | scaffold `kaio.yaml` (interactive or `--profile`) |
| `kaio validate` | schema + semantic validation, offline |
| `kaio plan` | DAG, compat check, diff vs cluster; no changes |
| `kaio apply` | apply plan in DAG order, wait for readiness, then wiring phase |
| `kaio status` | per-addon health summary |
| `kaio doctor [--security] [--addon X]` | findings with evidence + remediation |
| `kaio mirror list` | images + charts (with digests) needed for air-gap |
| `kaio knowledge search <q>` | search built-in + local runbooks |
| `kaio mcp serve` | MCP server, stdio, read-only |
| `kaio uninstall --yes` | reverse DAG order, keeps CRDs unless `--purge`; refuses without `--yes` |

All commands: `-o table|json|yaml`; `doctor` also `-o sarif`. Exit codes:
`0` ok, `1` error, `2` findings ≥ `--fail-on` severity, `64` usage error
(EX_USAGE; *amended 2026-12-05, M6: usage errors exited 2 before, which a CI
gate could not tell from findings*).

### 4.4 Doctor
Finding schema: `id`, `severity` (info|low|medium|high|critical), `addon`,
`resource` (kind/ns/name), `message`, `evidence[]` (`source`, `text`,
`untrusted`), `remediation`, `knowledgeRef`. Evidence copied from cluster
objects (conditions, events, user-defined fields) is `untrusted: true`,
control characters replaced, at most 1 KiB. Rules that cannot run (e.g. a
forbidden kind) are reported as warnings; the other rules still run.
Without `--addon`, all non-security rules run; kinds the cluster does not
serve yield no findings. Rules that need metrics and cannot query Prometheus
are reported together as one `platform.metrics-unavailable` (info) finding.
The CLI reaches KAIO's Prometheus through the API server service proxy, or an
external `spec.metrics.url` without credentials (spec 200 §4.9).
Initial rules (≥ 20):

| Area | Rule IDs |
|---|---|
| cert-manager | `certificate-not-ready`, `certificate-expiring` (<14d), `issuer-not-ready`, `webhook-unavailable` |
| monitoring | `target-down`, `storage-ephemeral` (production), `alertmanager-no-receivers` |
| keda | `scaledobject-not-ready`, `trigger-query-error`, `metrics-apiserver-unavailable`, `hpa-conflict` |
| kyverno | `policy-not-ready`, `admission-single-replica` (production), `policyreport-failures` |
| platform | `version-incompatible`, `image-not-pinned`, `addon-drift`, `ingress-nginx-retired` |
| security (`--security`) | `rbac-wildcard`, `cluster-admin-binding`, `psa-not-enforced`, `privileged-container`, `default-sa-automount` |

`addon-drift` compares the cluster with the installation record using only
what `kaio-reader` can see (Helm's release storage is in Secrets): a recorded
wiring object that is gone, or a workload of a recorded release whose
`helm.sh/chart` label names another version of that chart (a `helm upgrade`
outside KAIO). Wiring the reader cannot list (ConfigMaps outside the KAIO
namespace) is not checked.

### 4.5 MCP (stdio, read-only)
Tools: `kaio_list_addons`, `kaio_status`, `kaio_doctor`, `kaio_plan`,
`kaio_explain_finding`, `kaio_search_knowledge`, `kaio_get_runbook`.
Resources: `kaio://config`, `kaio://catalog`, `kaio://findings/{id}`.

### 4.6 Knowledge
- Embedded, versioned knowledge pack: one doc per doctor rule + one runbook per addon.
- Local runbooks: Markdown files under `--knowledge-dir`, indexed locally, never uploaded.
- BM25 index, in memory (ADR-0016; amended from `bleve`): nothing is written to disk; results include source path and version.
- Includes a manual runbook "Migrate from ingress-nginx to Gateway API" (the
  community controller was retired in March 2026 and receives no security fixes).
- Knowledge content is **original** KAIO writing (Apache-2.0) that links to upstream
  docs; upstream documentation is never copied into the pack (copyright).

### 4.7 Eval harness
Scenarios on kind in `test/e2e/eval_test.go`, run inside the all-addons e2e
on the platform it installed (no second install); each breaks the platform,
then asserts `doctor` (and, from M7, MCP) return the expected finding and
evidence. Time-based rules are judged with doctor's hidden `--assume-time`
flag (doctor only reads, so evaluating at another time changes nothing):

| ID | Scenario | Expected |
|---|---|---|
| E1 | Certificate expires in 3 days | `cert-manager.certificate-expiring` high |
| E2 | ClusterIssuer misconfigured | `cert-manager.issuer-not-ready` |
| E3 | ScaledObject with invalid PromQL | `keda.trigger-query-error` with query in evidence |
| E4 | Exporter down | `monitoring.target-down` |
| E5 | Kyverno policy blocks a Deployment | `kyverno.policyreport-failures` naming the policy |
| E6 | Annotation containing prompt-injection text | returned only inside untrusted field; tool output unchanged otherwise |
| E7 | Secret referenced by a failing resource | no Secret value in any output |

### 4.8 Release & supported platforms
- Single static binary: linux/darwin × amd64/arm64; container image.
- goreleaser + cosign (keyless) + SBOM (SPDX) + SLSA provenance.
- Kubernetes: the three newest upstream minor versions at release time,
  tested on kind; AKS/EKS/GKE best effort.
- Quickstart: kind → healthy platform in ≤ 10 minutes on a laptop.

## 5. Security considerations
- **RBAC:** two ClusterRoles shipped — `kaio-reader` (get/list/watch, **no**
  `secrets`) and `kaio-applier` (scoped to addon namespaces + required CRDs).
  `doctor`, `status`, `plan` (client-side diff), `mcp serve` must work with
  `kaio-reader` only. *(Amended: server-side dry-run is authorized like a real
  write, so read-only plans use a client-side diff — see spec 200 §4.3.)*
- **Secrets:** KAIO never requests `secrets` get/list in read paths. Helm keeps
  release state in Secrets, so read paths use KAIO's non-secret installation
  record instead (spec 200 §4.4); Helm storage is touched only by `apply`
  (applier role). Outputs pass through a redaction filter (tokens, keys, JWTs).
- **MCP:** stdio only; no network listener in v0.1. Cluster-originated strings
  are returned in fields marked `untrusted: true`; tool descriptions are static.
- **Audit:** every `apply`/`uninstall` and MCP tool call → JSON lines to
  stdout/file (`AuditSink`), including actor, command, args hash, result.
- **Supply chain:** all addon images pinned by digest in the compat matrix;
  `kaio mirror list` exposes them for air-gap review.
- **Egress:** none at runtime except chart/image pulls from configured registries. No telemetry.

## 6. Acceptance Criteria
**Install & lifecycle**
- [x] AC1: Given an empty kind cluster and the sample `kaio.yaml`, when `kaio apply` runs, then all 4 addons are Ready and wiring objects exist, within 10 minutes.
- [x] AC2: Given AC1 completed, when `kaio apply` runs again, then the plan reports zero changes and no resources are modified.
- [x] AC3: Given an addon/Kubernetes version combination not in the compat matrix, when `kaio plan` runs, then it exits non-zero with `E_K8S_INCOMPATIBLE` (or `E_VERSION_UNSUPPORTED` for an unknown addon version; spec 100 §4.7) before any change.
- [x] AC4: Given `monitoring` disabled, when `kaio apply` runs, then no ServiceMonitor or PrometheusRule objects are created and KEDA has no default Prometheus address.
- [x] AC5: Given `registry.imageMirror` and `registry.chartMirror` set, when `kaio plan -o json` runs, then every image and chart reference points to the mirror.
- [x] AC6: When `kaio uninstall` runs, addons are removed in reverse DAG order and CRDs remain unless `--purge`.

**Doctor**
- [x] AC7: Eval scenarios E1–E5 each produce exactly the expected rule ID with non-empty evidence and remediation.
- [x] AC8: `kaio doctor --security -o sarif` produces SARIF 2.1.0 that validates against the schema.
- [x] AC9: `kaio doctor --fail-on high` exits 2 when a high finding exists, else 0.
- [x] AC9a: On a cluster running the community ingress-nginx controller (detected by IngressClass `spec.controller: k8s.io/ingress-nginx` or controller images from `registry.k8s.io/ingress-nginx/`), `doctor` reports `platform.ingress-nginx-retired` with severity **high**, evidence listing the controller workloads and the number of Ingress objects using that class, and a link to the Gateway API migration runbook. Vendor-maintained NGINX controllers (different controller name/images) are not flagged. *(Added 2026-12-04 by maintainer override of the ADR-0010 scope freeze; the migration assistant itself is v0.3.)* *(Fixture test; the runbook ships with M7.)*

**Security**
- [x] AC10: Running `status`, `doctor`, `plan` (client-side diff), and `mcp serve` with only `kaio-reader` succeeds; `kaio-reader` has no access to `secrets` and no write verbs (amended, see spec 200 §4.3–4.4).
- [x] AC11 (E7): No CLI output, log line, audit record, or MCP response contains a Secret value or token (verified by injecting canary values and grepping all outputs).
- [x] AC12 (E6): Prompt-injection text from cluster objects appears only in fields marked `untrusted: true`.
- [x] AC13: Every `apply`, `uninstall`, and MCP tool call emits one audit record with actor, command, args hash, and result.

**MCP & knowledge**
- [x] AC14: An MCP client over stdio can list and call all tools in §4.5; no tool mutates cluster state.
- [x] AC15: `kaio_explain_finding` returns the knowledge doc for every rule ID in §4.4 (100% coverage).
- [x] AC16: Local runbooks in `--knowledge-dir` are searchable and never written to disk (in-memory index, ADR-0016; amended from "outside the local index directory").

**Release**
- [ ] AC17: Release artifacts include cosign signatures, SPDX SBOM, and SLSA provenance that verify with documented commands.
- [x] AC18: The quickstart doc runs end-to-end in CI on kind (`docs/quickstart.md`, run block by block by `test/e2e/quickstart_test.go`).

## 7. Alternatives considered
- Istio in MVP: high value but large surface (modes, CA, upgrades); deferred to keep depth.
- `gitops` in MVP: doubles the delivery surface; `direct` first, `gitops` in v0.2.
- Vector retrieval in MVP: needs an embedding model; BM25 is deterministic and air-gap friendly.

## 8. Decisions & open questions
- ~~Kyverno baseline~~ → **decided:** upstream `kyverno-policies` (Pod Security), Audit by default.
- ~~Doctor vs Kyverno~~ → **decided:** `doctor` reads PolicyReports; KAIO does not evaluate policies itself.
- ~~Enterprise adoption kit before v0.1~~ → **deferred:** focus on product; revisit after v0.1.
- ~~Open: minimum Helm/Kubernetes client library versions~~ → decided in ADR-0012: Helm v4 SDK (≥ v4.3), `k8s.io/*` v0.37 + controller-runtime v0.25, upgraded in lockstep.
