---
spec: 230
title: Storage — CSI drivers, StorageClasses, PVC autoscaling and storage doctor
status: accepted
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [spec-100, spec-200, spec-210, spec-300, spec-400, ADR-0007, ADR-0010]
personas: [P1, P3]
use_cases: [UC1, UC7]
---

# Storage — CSI drivers, StorageClasses, PVC autoscaling and storage doctor

## 1. Problem
Persistent storage is a top source of Kubernetes incidents: PVCs stuck
Pending, pods unschedulable because a volume lives in another zone, volumes
filling up overnight, orphaned volumes that keep costing money, and
StorageClasses with unsafe defaults (`Delete` reclaim in production, no
encryption, no expansion). Diagnosis needs knowledge spread across CSI
drivers, the scheduler, and cloud providers.

## 2. Goals
- Install and configure the right CSI driver for Tier 1 platforms (ADR-0010).
- Manage StorageClasses with safe defaults.
- Automatically grow PVCs before they fill up, within explicit limits.
- Diagnose common storage failures with evidence and remediation.

## 3. Non-goals (beta)
- Distributed storage for self-hosted production (Longhorn, Rook-Ceph) → v0.2.
- Backups/snapshots (Velero, VolumeSnapshot classes) → v0.2.
- Shrinking volumes (not supported by Kubernetes).
- EFS/NFS/file storage; AKS/GKE CSI specifics (Tier 2).
- Deleting orphaned cloud volumes (KAIO reports, never deletes).

## 4. Proposal

### 4.1 Addon `storage`
```yaml
spec:
  addons:
    storage:
      enabled: true
      provider: aws-ebs            # aws-ebs | local-path | none (classes/doctor only)
      awsEBS:
        serviceAccountRoleARN: arn:aws:iam::111122223333:role/ebs-csi   # IRSA (placeholder account)
        kmsKeyID: ""               # optional CMK; empty = AWS-managed key, encryption always on
      classes:
        - name: gp3
          default: true
          parameters: { type: gp3 }      # provider-specific, validated per provider
          reclaimPolicy: Retain           # default: Retain in production, Delete in dev
          allowVolumeExpansion: true      # default true when the provider supports it
          volumeBindingMode: WaitForFirstConsumer   # default; Immediate allowed with warning
      autoscale:
        enabled: true
        threshold: 20%             # resize when free space < threshold
        increase: 20%              # step (percent or quantity)
        maxSize: 500Gi             # global cap; per-PVC limit may be lower
        classes: [gp3]             # StorageClasses where autoscale is allowed
```
- **`aws-ebs` (EKS, Tier 1):** installs `aws-ebs-csi-driver` via Helm (digest-pinned),
  IRSA only (no static keys), encryption enforced on every class.
  If the EKS managed add-on for the driver is already present, KAIO does not
  install a second copy (`E_FOREIGN_RELEASE` semantics, spec 200 §4.4) and
  manages classes only.
- **`local-path` (self-hosted dev):** installs `local-path-provisioner`. It does
  not support expansion → `autoscale` on its classes is a validation error.
  In `profile: production` it yields warning `W_STORAGE_LOCAL_PATH_PROD`.
- **`none`:** for clusters whose CSI is managed elsewhere (e.g. RKE2/k3s bundled,
  existing Longhorn): KAIO manages only classes it owns, autoscale, and doctor.
- Default StorageClass: exactly one class may set `default: true`; KAIO
  sets/unsets the default annotation only on classes it manages and reports
  conflicts with foreign defaults via doctor.

### 4.2 PVC autoscaling
- Implemented by installing **topolvm/pvc-autoresizer** (Apache-2.0) as part of
  the `storage` addon — a separate controller with its own narrowly scoped
  RBAC (patch PVCs). **kaio-server remains read-only** (ADR-0007).
- Requires: `monitoring` enabled (kubelet volume metrics via Prometheus) —
  a `Hard` dependency when `autoscale.enabled: true`; the provisioner must
  support expansion; PVCs in `Filesystem` volume mode.
- KAIO renders the autoresizer's opt-in annotations on the listed StorageClasses.
  Workloads opt in per PVC by setting a size limit annotation (documented,
  exact keys per autoresizer version recorded in the compat matrix); PVCs without
  a limit are never resized. The effective limit is `min(PVC limit, maxSize)`.
- **EBS constraint:** AWS allows a further modification of an EBS volume only
  after a cooldown period (6 h at the time of writing); autoscale `increase`
  must therefore be large enough to cover growth during that window. Doctor
  flags PVCs whose growth rate would exhaust space within the cooldown
  (`storage.autoscale-cooldown-risk`).

### 4.3 Doctor rules (`storage.*`)
| Rule | Detects | Evidence source |
|---|---|---|
| `pvc-pending` | PVC Pending > 5 min (no provisioner, class missing, quota, zone) | PVC events/conditions |
| `volume-node-affinity-conflict` | Pod unschedulable because its PV is in another zone | Pod events, PV nodeAffinity, node zone labels |
| `pvc-near-full` | Used > 80% (warn) / > 90% (high) | Prometheus kubelet volume stats |
| `pvc-full-no-autoscale` | > 90% used and not eligible for autoscale | Prometheus + class/annotations |
| `autoscale-cooldown-risk` | Growth rate exceeds `increase` within cooldown | Prometheus rate |
| `autoscale-at-limit` | PVC reached its limit / `maxSize` | PVC spec + annotations |
| `pv-released-orphan` | PV `Released` > 24 h (data kept, still billed) | PV status |
| `pvc-stuck-terminating` | PVC terminating > 10 min (pvc-protection finalizer, still mounted) | PVC metadata, pods using it |
| `volumeattachment-stuck` | VolumeAttachment not attached/detached > 10 min | VolumeAttachment status |
| `default-class-missing` / `default-class-multiple` | 0 or >1 default StorageClass | StorageClass annotations |
| `reclaim-delete-production` | `reclaimPolicy: Delete` on classes used by production profile | StorageClass |
| `expansion-disabled` | Class without `allowVolumeExpansion` while PVCs on it are > 80% | StorageClass + metrics |
| `ebs-unencrypted` | EBS class without encryption (aws-ebs provider) | StorageClass parameters |
| `csi-driver-unhealthy` | CSI controller/node pods not Ready on some nodes | Pods/DaemonSet status |

`kaio doctor --addon storage` works even when `storage` is not enabled
(read-only diagnosis of any cluster).

### 4.4 Wiring
- `monitoring` → `PrometheusRule` with PVC usage alerts (same thresholds as doctor).
- `kyverno` (optional) → audit policy flagging PVCs on classes without encryption.
- gitops mode: driver, classes, and autoresizer render like other addons (spec 210).

### 4.5 Rightsizing & cost recommendations (read-only)
*Added 2026-12-04 under explicit maintainer override of the ADR-0010 scope freeze.*

Kubernetes and EBS cannot shrink volumes in place, so beta only **recommends**;
moving data to a smaller volume is a separate, approval-gated workflow (v0.2
backlog, `docs/roadmap/backlog-v0.2.md`).

```yaml
spec:
  addons:
    storage:
      rightsizing:
        enabled: true
        window: 14d               # observation window (Prometheus)
        lowUsage: 30%             # flag PVCs whose max usage stays below this
        headroom: 50%             # recommended size = max used × (1 + headroom), rounded up
        minSavings: 5             # only report if estimated monthly savings ≥ this
        pricing:                  # user-supplied; no network lookups (air-gap safe)
          currency: USD
          perGiBMonth: { gp3: 0.08, gp2: 0.10 }
          gp3IOPSPerMonth: 0.005          # per provisioned IOPS above baseline
          gp3ThroughputMiBpsPerMonth: 0.04 # per MiB/s above baseline
```
Defaults ship **without prices** (prices change and vary by region); without
`pricing`, findings show sizes only, no amounts.

| Rule | Detects | Recommendation |
|---|---|---|
| `pvc-oversized` | Max usage < `lowUsage` over `window` (needs ≥ 80% metric coverage of the window) | target size, estimated savings, link to migration runbook |
| `ebs-gp2-to-gp3` | `aws-ebs` volumes on gp2 | switch class to gp3 (online modification, no data move), savings |
| `ebs-gp3-overprovisioned` | Provisioned IOPS/throughput above gp3 baseline while p99 usage stays below baseline over `window` | lower IOPS/throughput (online), savings |
| `pv-released-orphan` | (existing) now also shows its monthly cost when pricing is set | reclaim after verifying data |

- Recommendations never fire for PVCs younger than `window`, for PVCs with
  `kaio.io/rightsizing: ignore`, or when metrics are incomplete (no guessing).
- Web UI: "Savings" view (sum, per namespace, per class); MCP: findings via
  `kaio_doctor` with `area: cost`.
- Knowledge pack: migration runbooks for stateless volumes, PostgreSQL, MySQL
  (dump/restore or replica-based), and "change EBS type/IOPS online".

## 5. Security considerations
- **Least privilege:** autoresizer gets only `get/list/watch/patch` on PVCs and
  read on StorageClasses; KAIO reader role gains read on PV/PVC/StorageClass/
  VolumeAttachment/CSIDriver/CSINode — no Secrets.
- **Cloud credentials:** EBS CSI via IRSA only; `serviceAccountRoleARN` is an
  identifier, not a secret. No static AWS keys accepted (`E_SECRET_IN_CONFIG`
  catches them anyway).
- **Encryption:** enforced for every `aws-ebs` class; unencrypted classes are
  a validation error, not a warning.
- **Cost/DoS guard:** autoscale requires `maxSize`; PVCs without an explicit
  limit are never resized.
- **Data safety:** KAIO never deletes PVs, PVCs, or cloud volumes; orphan
  findings are reports only. Default reclaim `Retain` in production.
- **Threat model:** new controller (autoresizer) with write access to PVCs —
  added to spec 400 as T18 (abuse of resize to exhaust quota/cost; mitigated by
  per-PVC limits, `maxSize`, ResourceQuota recommendations).

## 6. Acceptance Criteria
- [ ] AC1: `provider: local-path` on kind installs the provisioner; a PVC binds and a pod writes data.
- [ ] AC2: `autoscale.enabled: true` with a `local-path` class in `autoscale.classes` fails validation (`E_STORAGE_EXPANSION_UNSUPPORTED`).
- [ ] AC3: `autoscale.enabled: true` without `monitoring` enabled fails with `E_DEPENDENCY_MISSING`; without `maxSize` fails with `E_SCHEMA_REQUIRED`.
- [ ] AC4: An `aws-ebs` class with encryption disabled, or static AWS keys anywhere in config, fails validation.
- [ ] AC5: On a cluster with an expandable CSI (kind + csi-hostpath driver in CI), filling a limited PVC beyond the threshold results in a resize to the next step, never beyond the limit; a PVC without a limit is not resized.
- [ ] AC6: Each doctor rule in §4.3 is covered by a fixture-based unit test; `pvc-pending`, `volume-node-affinity-conflict` (simulated zones on kind), `pv-released-orphan`, and `pvc-stuck-terminating` are covered by e2e eval scenarios (E8–E11).
- [ ] AC7: KAIO manages the default-class annotation only on its own classes; a foreign default class produces `default-class-multiple` and is not modified.
- [ ] AC8: With an existing non-KAIO aws-ebs-csi installation, KAIO skips the driver install and still manages its classes (unit + EKS nightly).
- [ ] AC9: The autoresizer ServiceAccount cannot patch anything but PVCs and cannot read Secrets (RBAC test).
- [ ] AC10: No KAIO code path deletes PV/PVC objects (static analysis test on the applier client usage + e2e audit log).
- [ ] AC11 (Tier 1, nightly): on EKS, an encrypted gp3 PVC is provisioned via IRSA and autoscaled once.
- [ ] AC12: With metrics showing max usage 10% over 14 days on a 100Gi PVC and `headroom: 50%`, `pvc-oversized` recommends 15Gi (rounded per provider minimum) and, with pricing set, the correct monthly savings (table-driven).
- [ ] AC13: Incomplete metrics (< 80% coverage), PVCs younger than `window`, or `kaio.io/rightsizing: ignore` produce no rightsizing finding.
- [ ] AC14: Without `pricing`, findings contain sizes and no currency amounts; no network request is made to any pricing source.
- [ ] AC15: `ebs-gp2-to-gp3` and `ebs-gp3-overprovisioned` fire on fixtures and recommend only online-modifiable changes.

## 7. Alternatives considered
- **Autoscaling inside kaio-server:** violates the read-only server (ADR-0007).
- **Custom resizer in KAIO:** reinvents a maintained Apache-2.0 controller.
- **Longhorn in beta:** large surface (replication, backups, upgrades); v0.2.

## 8. Open questions
- None blocking. Exact autoresizer annotation keys and supported Kubernetes
  versions are pinned per version in the compat matrix during implementation.
