# v0.2 backlog

Ideas accepted in principle but outside the frozen beta scope (ADR-0010).
Each item needs its own spec before implementation; ordering is indicative.

| Item | Notes | Origin |
|---|---|---|
| GitOps automation | Open PRs from `kaio render`, Argo CD sync status, drift reporting | spec 210 §3 |
| Adopt existing releases | Take over Helm releases not installed by KAIO (today `E_FOREIGN_RELEASE`) | spec 200 §3 |
| Backup & restore (Velero) | Integrate Velero (Apache-2.0, CNCF Sandbox) per ADR-0011: install, schedules, BSL/VSL config by reference, doctor rules for failed/expired backups | ADR-0011 |
| **PVC shrink / migrate to smaller volume** | See below | spec 230 §4.5 |
| Longhorn / Rook-Ceph | Self-hosted production storage | spec 230 §3 |
| Istio | Mesh addon incl. cert-manager CA wiring | spec 001 §7 |
| Addon Packs (OCI) + gRPC plugins | Extension model | spec 000 |
| AKS/GKE → Tier 1 | Platform-specific CSI/identity | ADR-0010 |
| Agent harness write tiers | plan → approve → apply via MCP/UI | ADR-0006, ADR-0007 |
| **Guarded Inspect (AI cluster debugger)** | Curated read-only debugging tools for any workload, per-user authorization; see below | maintainer, 2026-12-04 |
| **AIOps / incident-response integration** | n8n, Alertmanager, chat-ops; see below | maintainer, 2026-12-04 |

## PVC shrink / migrate (design notes for the future spec)

Rare operation, high risk → **manual trigger only, never automatic**, always
through the agent-harness approval flow.

**Integration first (ADR-0011):** evaluate Velero file-system backup
(Kopia) + restore with resource modifiers to restore a PVC's data into a
smaller PVC. If that cannot guarantee consistency or the target size, KAIO
builds its own migration job.

**Required procedure (either implementation):**
1. **Plan** — `kaio storage shrink plan <ns>/<pvc> --size 20Gi`: checks used
   bytes + headroom fit, workload kind (Deployment/StatefulSet), access mode,
   storage class, available snapshot support; outputs a hashed plan.
2. **Approve** — human approval (CLI/UI), plan hash bound.
3. **Snapshot** — VolumeSnapshot (or Velero backup) of the source; abort if it fails.
4. **Quiesce** — scale workload to 0 (or app-specific hook for databases;
   databases default to logical dump/restore, never raw file copy while running).
5. **Copy** — new PVC at target size; copy job (`rsync -aHAX --numeric-ids`,
   non-root where possible) or Velero restore; verify file count + checksums.
6. **Swap** — point workload at the new PVC (StatefulSets need volumeClaimTemplate
   handling: orphan-delete and recreate, documented), scale back up, readiness check.
7. **Retain** — old PVC/PV kept with `Retain` and a label for N days (default 7) for rollback.
8. **Rollback** — one command reverting step 6 while the old PVC exists.
9. **Audit** — every step recorded; doctor shows in-progress/failed migrations.

Out of scope even then: in-place shrink (impossible), block-mode volumes,
ReadWriteMany volumes without a quiesce story.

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
