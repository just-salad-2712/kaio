---
spec: 400
title: Threat model (STRIDE) for v0.1 beta
status: accepted
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [spec-100, spec-200, spec-300, spec-500, ADR-0002, ADR-0006, ADR-0007]
personas: [P2, P5]
use_cases: [UC4, UC6, UC13]
---

# Threat model (STRIDE) for v0.1 beta

## 1. Problem
KAIO sits between people, AI agents, artifact registries, and the Kubernetes
API. Without an explicit threat model, mitigations are uneven and reviewers
in regulated organizations cannot judge residual risk.

## 2. Goals
- Enumerate assets, trust boundaries, and threats for the beta scope.
- Map every threat to a mitigation **and** the acceptance criterion that tests it.
- List accepted residual risks explicitly.

## 3. Non-goals
- Threats to the addons themselves (cert-manager, KEDA, …) beyond how KAIO configures them.
- Post-beta write tiers (agent harness apply) — modelled in their own spec.

## 4. Model

### 4.1 Assets
A1 cluster integrity (applier credentials) · A2 Secrets in the cluster ·
A3 non-secret cluster state (topology, versions, findings) · A4 KAIO release
artifacts and compat matrix · A5 server sessions / OIDC tokens · A6 audit log
integrity · A7 users' local runbooks.

### 4.2 Trust boundaries
```
 [User / CI] ──CLI──▶ [kaio binary] ──kube API (applier|reader)──▶ [Kubernetes API]
 [MCP client + LLM] ──stdio / HTTPS──▶ [kaio mcp | kaio-server] ──reader──▶ [Kubernetes API]
 [Browser] ──HTTPS + OIDC──▶ [kaio-server]
 [kaio binary] ──HTTPS/OCI──▶ [chart & image registries / mirrors]
 [Cluster objects (events, annotations)] ──data──▶ [KAIO outputs] ──▶ [LLM]
```

### 4.3 Threats → mitigations → verification
| ID | STRIDE | Threat | Mitigation | Verified by |
|---|---|---|---|---|
| T1 | Tampering | Malicious/compromised chart or image pulled during apply | Digest-pinned compat matrix; verify before render; images by digest | 200-AC10, 200-AC11 |
| T2 | Tampering | Tampered KAIO release binary/image | cosign keyless signatures, SBOM, SLSA provenance; verify docs | 001-AC17 |
| T3 | Tampering | Compromised GitHub Action in KAIO CI | Actions pinned by SHA, least-privilege tokens, Scorecard | CI policy (ADR-0002) |
| T4 | Info disclosure | Secret values leak via CLI/MCP/UI/logs | No Secret reads (ReadClient), redaction pipeline, canary tests | 001-AC11, 300-AC3, 500-AC8 |
| T5 | Info disclosure | Secrets pasted into `kaio.yaml` and committed | `E_SECRET_IN_CONFIG`; values never echoed | 100-AC4 |
| T6 | Elevation | Read paths run with write-capable identity | Reader role for status/doctor/plan/MCP/server; addons get ReadClient only | 001-AC10, 200-AC5, 500-AC2 |
| T7 | Elevation / Tampering | Prompt injection via cluster text makes an agent act | Untrusted `clusterData` isolation + sanitization; read-only tools; static tool metadata | 300-AC4, 300-AC10 |
| T8 | Spoofing | Unauthenticated access to server/API/MCP | OIDC PKCE or TokenReview; no allow-all; 401/403 | 500-AC3–AC5 |
| T9 | Spoofing / Tampering | CSRF, XSS, clickjacking in Web UI | `html/template`, strict CSP, CSRF tokens, `frame-ancestors 'none'` | 500-AC6, 500-AC7 |
| T10 | Info disclosure | Session/token theft from logs or cookies | Encrypted HttpOnly/Secure cookies; never log tokens; TLS only | 500-AC8, 500-AC10 |
| T11 | DoS | Expensive scans or large responses exhaust server/API server | Rate limits, pagination, response caps, timeouts, leader-only scans | 300-AC5, 500-AC12 |
| T12 | Tampering | Concurrent applies corrupt state | Lease lock, plan hash, stale-plan refusal | 200-AC9, 200-AC13 |
| T13 | Repudiation | Actions cannot be attributed | Audit records with identity, args hash, result | 001-AC13, 300-AC7 |
| T14 | Info disclosure | Path traversal via `valuesFiles` / knowledge dirs reads host files | Paths confined to config dir unless explicitly allowed | 100-AC13 |
| T15 | Tampering | KAIO takes over / clobbers foreign releases | `E_FOREIGN_RELEASE`, no adoption | 200-AC8 |
| T16 | Info disclosure | Contributor leaks employer data into public repo | `.kaio-denylist`, gitleaks, push protection, CONTRIBUTING rules | pre-commit + CI |
| T17 | Elevation | Container escape from compromised server pod | Non-root, RO rootfs, no caps, seccomp, NetworkPolicy, distroless | 500-AC13 |
| T18 | DoS / cost | PVC autoscaler abused (or buggy) to grow volumes until quota/budget exhaustion | Opt-in per PVC limit, global `maxSize`, autoscale only on listed classes, ResourceQuota guidance, doctor `autoscale-at-limit` | 230-AC3, 230-AC5 |
| T19 | Tampering / Info disclosure | Over-broad read role (cluster-wide configmaps, logs, `services/proxy` to any Service) leaks credentials or pivots to internal services | Explicit reader inventory, no logs, `services/proxy` limited by `resourceNames`, configmaps only in `kaio-system` | 200-AC17 |
| T20 | Tampering | Compromised kaio-server alters KAIO's own reports/audit buffer to hide findings | Server writes only in `kaio-system`; primary audit sink is stdout/SIEM (append-only off-cluster); reports re-generated each scan | 500-AC15, 300-AC7 |

### 4.4 Residual risks (accepted for beta)
- R1: Read access to non-Secret cluster state (A3) by any `viewer`; mitigated
  only by group allowlisting. Fine-grained authz is post-beta.
- R2: The MCP client/LLM decides what leaves the user's environment; KAIO
  documents this but cannot control it.
- R3: Audit log integrity depends on the sink (stdout/file); tamper-evident
  sinks are post-beta.
- R4: Client-mode plans can miss admission-time mutations (spec 200 §4.3).

### 4.5 Process
- Threat model is reviewed for every spec that adds a trust boundary,
  credential, or network listener (the spec template's Security section links here).
  Every feature spec (100 and up) lists `spec-400` in `related` unless its
  front matter says `security_surface: none` (amended 2026-12-06, M10b:
  the doc lint needs a rule it can check).
- `internal/doclint` checks this table: every cited `NNN-ACk` exists and
  every cited CI control exists in the repo (Actions pinned by SHA with
  read-only default tokens; gitleaks in pre-commit and CI). `make
  threat-check` additionally requires every cited AC to be ticked.
- Security findings from reviews or reports are tracked as GitHub Security
  Advisories; beta exit requires zero open high/critical (ADR-0007).

## 5. Security considerations
This spec *is* the security consideration; it introduces no new surface.

## 6. Acceptance Criteria
- [x] AC1: Every threat T1–T20 references at least one acceptance criterion or CI control that exists in the repo (doc lint check).
- [x] AC2: Each spec that adds a network listener, credential, or trust boundary links to this spec in `related` (doc lint check).
- [x] AC3: Before tagging any beta, a checklist run confirms all "Verified by" items pass in CI (release skill step: `make threat-check`).

## 7. Alternatives considered
- LINDDUN/PASTA: heavier; STRIDE is sufficient for this scope and familiar to reviewers.

## 8. Open questions
- None.
