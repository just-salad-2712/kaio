# Post-beta roadmap (v0.2 – v0.4)

Accepted in principle, outside the frozen beta scope (ADR-0010). Each item
needs its own spec before implementation. Every integrated component must
pass ADR-0011/ADR-0014 at integration time (license re-verified then).
Themes agreed with the maintainer on 2026-12-04.

## v0.2 — Security & Ops
| Item | Integrate / build | Notes |
|---|---|---|
| External Secrets Operator | integrate (Apache-2.0) | OpenBao / Vault (API) / AWS Secrets Manager; refs only |
| Trivy Operator | integrate (Apache-2.0) | image CVEs + config audit → doctor findings, SARIF |
| Falco | integrate (Apache-2.0) | runtime detection; alerts into AIOps webhooks |
| Image signature verification | wiring (Kyverno `verifyImages`, cosign) | audit → enforce per profile |
| CIS benchmark + compliance report | integrate kube-bench (Apache-2.0) + **build** report | map findings to CIS / ISO 27001 / PCI DSS; PDF/CSV export |
| Guarded Inspect | **build** | see design notes below |
| AIOps / n8n incident response | **build** | see design notes below |
| Velero backup & restore | integrate (Apache-2.0, CNCF Sandbox) | schedules, BSL/VSL by reference, doctor |
| GitOps automation | **build** | PRs from render, sync status, drift |
| Adopt existing releases | **build** | today `E_FOREIGN_RELEASE` |

## v0.3 — Traffic & Observability
| Item | Integrate / build | Notes |
|---|---|---|
| Gateway API + Envoy Gateway | integrate (Apache-2.0) | default north-south entry; cert-manager wiring |
| ingress-nginx → Gateway API migration assistant | **build** | scan Ingress + annotations, generate HTTPRoute/Gateway, diff report (detection rule ships in beta) |
| external-dns | integrate (Apache-2.0) | IRSA on EKS |
| AWS Load Balancer Controller | integrate (Apache-2.0) | EKS Tier 1 |
| Logs | integrate | Fluent Bit / OTel Collector (Apache-2.0) + backend: VictoriaLogs (Apache-2.0) or Loki (AGPL-3.0, deny-able per ADR-0014) |
| Tracing | integrate | OTel Collector + Jaeger (Apache-2.0) |
| Golden-signals dashboards in KAIO UI | **build** | usable when Grafana is disabled (ADR-0014) |
| Kubernetes upgrade readiness | **build** | deprecated API scan, addon compat, pre-upgrade checklist |
| Istio | integrate (Apache-2.0) | mesh + cert-manager CA wiring |
| Addon Packs (OCI) + gRPC plugins | **build** | extension model |

## v0.4 — Cost & Scale
| Item | Integrate / build | Notes |
|---|---|---|
| OpenCost | integrate (Apache-2.0) | cost per namespace/team; joins storage rightsizing |
| VPA (recommendation mode) | integrate (Apache-2.0) | CPU/memory rightsizing findings |
| Karpenter | integrate (Apache-2.0) | EKS node autoscaling |
| Longhorn / Rook-Ceph | integrate (Apache-2.0) | self-hosted production storage |
| PVC shrink / migrate | integrate Velero or **build** | see design notes below |
| Agent harness write tiers | **build** | plan → approve → apply via MCP/UI/chat-ops |
| AKS / GKE → Tier 1 | **build** | platform-specific CSI/identity |

## Guarded Inspect — AI cluster debugger (design notes)

Goal: let AI assistants and automations debug **any** workload without a
kubeconfig, through curated tools with guardrails.

**Tools (read-only, MCP + REST):**
- `kaio_inspect_workload(ns, name)` — pods, restarts, last termination reason
  (OOMKilled, exit codes), conditions, events, probes, image, node, requests/limits.
- `kaio_diagnose_pod(ns, name)` — built-in rules for CrashLoopBackOff,
  ImagePullBackOff, Pending (resources, taints, PVC, affinity), OOM, probe
  failures; returns evidence + remediation + runbook.
- `kaio_list(kind, ns, selector)` — allowlisted kinds only, paginated.
- `kaio_events(ns, object)`, `kaio_top(ns)` (Prometheus).

**Guardrails:**
1. Never: exec, port-forward, Secrets, writes, arbitrary kubectl.
2. **Per-caller authorization:** every call is checked with
   `SubjectAccessReview` for the *caller's* identity (OIDC user or machine
   identity) — the AI sees only what that caller may see; the server's own
   broader read access is never lent out.
3. Policy: namespace/kind allow- and denylists (e.g. deny `kube-system`),
   per-identity rate limits, response caps, redaction, untrusted labelling,
   full audit (who, tool, target, result).
4. **Logs (opt-in, later step):** off by default; per-namespace enablement,
   tail ≤ 200 lines / ≤ 1 h window, secret-pattern redaction, separate
   namespaced `kaio-log-reader` Role, every access audited.

## AIOps / incident-response integration (design notes)

**Already possible with the beta (no new code):**
```
Alertmanager ──webhook──▶ n8n ──REST (bearer)──▶ kaio-server /api/v1alpha1/findings, /status
                            └──MCP client (HTTP /mcp)──▶ AI agent node uses kaio_doctor / knowledge
                            └──▶ Slack/Teams/Jira/PagerDuty with findings + runbook links
```
Machine identity for n8n: Kubernetes ServiceAccount token (TokenReview mode,
in-cluster n8n) or OIDC client-credentials access token (external n8n), in an
`allowedGroups` group dedicated to automation.

**v0.2 additions:**
- **Outbound events:** KAIO emits signed webhooks (CloudEvents JSON,
  HMAC-SHA256 with a referenced Secret, retry with backoff, idempotency key)
  on new/resolved findings and scan results → n8n/any workflow trigger.
- **Incident context API:** `POST /api/v1alpha1/incidents/context` with an
  alert payload (labels: namespace, pod, service) → one response bundling
  Guarded Inspect results, related findings, recent changes from the
  installation record, and runbooks. Designed as a single call for n8n.
- **Correlation:** a caller-supplied `incident_id` propagates into audit
  records and responses, so postmortems can trace what the automation saw.
- **Machine roles:** `automation-viewer` distinct from human `viewer`, with
  its own namespace policy and rate limits.
- **Remediation stays human-approved:** automations may *propose* (plan) but
  apply only through the agent-harness approval flow (e.g. approve button in
  chat → KAIO plan approval), never directly.
- Reference n8n workflow templates (JSON) in `examples/n8n/`, using only
  open nodes, no embedded credentials.
