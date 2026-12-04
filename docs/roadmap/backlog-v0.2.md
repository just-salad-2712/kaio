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
