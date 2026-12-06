---
spec: 100
title: "`kaio.yaml` configuration schema (v1alpha1)"
status: implemented
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [spec-001, ADR-0005, ADR-0006, ADR-0018, ADR-0019, spec-400]
personas: [P1, P2, P4]
use_cases: [UC1, UC2, UC3, UC5]
---

# `kaio.yaml` configuration schema (v1alpha1)

## 1. Problem
Platform engineers describe their addon platform in ad-hoc Helm values files,
scripts, and wiki pages. Mistakes (typos, unsupported versions, conflicting
overrides, secrets pasted into values) are discovered only when an install
fails — or worse, after it succeeds. AI clients cannot reliably read or
generate these files because there is no stable, documented structure.

## 2. Goals
- One declarative, versioned file describes the desired addon platform.
- Fully validatable **offline** (no cluster access) with precise error locations.
- Strict and unambiguous: unknown fields, conflicting settings, and secret
  material are rejected, not silently ignored.
- Deterministic defaulting: the effective configuration can be printed and diffed.
- A published JSON Schema so editors and AI clients can author it correctly.

## 3. Non-goals
- Templating, variables, environment-variable interpolation, or includes
  (use your own tooling to generate the file; KAIO consumes plain YAML).
- Multiple platforms per file / multi-cluster.
- ~~`gitops` delivery fields~~ — *amended by ADR-0009: `delivery.mode: gitops` and `delivery.argocd` are valid; see spec 210.*
- Storing secret values of any kind.
- Conversion webhooks / multiple served API versions (only `v1alpha1` exists).

## 4. Proposal

### 4.1 Shape
Kubernetes-style object so it is familiar and can later become a CRD
(runtime state per ADR-0005).

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/just-salad-2712/kaio/main/schemas/v1alpha1/platform.json
apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster            # DNS-1123 label, required
  labels: {}                    # optional, free-form
spec:
  profile: production           # dev | production   (default: dev)

  cluster:
    context: demo-cluster       # kubeconfig context; default: current context
    kubernetesVersion: "1.36"   # optional; enables offline compat checks in `validate`

  registry:                     # air-gap / mirror (optional)
    imageMirror: registry.example.com/kaio      # prefix for every image
    chartMirror: oci://registry.example.com/charts
    pullSecretRef: { name: registry-pull }      # reference only; never contents

  delivery:
    mode: direct                # direct | gitops (spec 210)

  addons:
    cert-manager:
      enabled: true
    monitoring:
      enabled: true
      retention: 15d
      storage: { size: 50Gi, storageClassName: standard }
    keda:
      enabled: true
    kyverno:
      enabled: true
      podSecurity:
        level: baseline         # baseline | restricted | none   (default: baseline)
        mode: Audit             # Audit | Enforce                (default: Audit)

  metrics:                      # Prometheus used by doctor (spec 200 §4.9)
    source: kaio                # kaio (monitoring addon) | external
    url: ""                     # external: https://prometheus.example.com
    serviceRef: {}              # or in-cluster: { namespace: monitoring, name: prometheus-operated, port: 9090 }
    bearerTokenSecretRef: {}    # optional, reference only

  policy:
    licenses:
      deny: []                  # SPDX ids, e.g. [AGPL-3.0-only, AGPL-3.0-or-later] (ADR-0014)

  knowledge:
    dirs: ["./runbooks"]        # local runbooks indexed for `knowledge search` / MCP

  audit:
    sink: stdout                # stdout | file
    path: ""                    # required when sink=file
```

### 4.2 Common addon fields
Every entry under `spec.addons.<name>` accepts:

| Field | Type | Default | Notes |
|---|---|---|---|
| `enabled` | bool | `false` | Only enabled addons are planned |
| `version` | string | compat-matrix default | **Chart** version; must exist in the compat matrix |
| `namespace` | string | per addon (`cert-manager`, `monitoring`, `keda`, `kyverno`; `kaio-storage` for `storage`) | DNS-1123; no two addons may share one |
| `values` | object | `{}` | Helm values **escape hatch** (see §4.4) |
| `valuesFiles` | []string | `[]` | Local YAML files, merged in order before `values` |

Addon-specific typed fields (v1alpha1):

| Addon | Field | Type / enum |
|---|---|---|
| `monitoring` | `retention` | duration string (`15d`, `48h`) |
| `monitoring` | `storage.size`, `storage.storageClassName` | quantity, string |
| `monitoring` | `grafana.enabled` | bool (default `true`; ADR-0014) |
| `monitoring` | `grafana.adminSecretRef.name` | existing Secret (keys `admin-user`, `admin-password`); required for `kaio render` with Grafana (spec 210 §4.5) |
| `kyverno` | `podSecurity.level` | `baseline` \| `restricted` \| `none` |
| `kyverno` | `podSecurity.mode` | `Audit` \| `Enforce` |
| `storage` | `provider`, `awsEBS`, `classes`, `autoscale`, `rightsizing` | spec 230 §4.1, §4.2, §4.5; formats `awsRoleARN`, `awsKMSKey`, `csiName`, `percent`, `decimal`, `currency` |

Unknown addon names are errors. New typed fields are added by the addon's
own spec (2xx) and extend this schema.

Helm keys controlled by typed fields (the §4.4 conflict rule applies to them):

| Typed field | Helm key (chart) |
|---|---|
| `monitoring.retention` | `prometheus.prometheusSpec.retention` (kube-prometheus-stack) |
| `monitoring.storage.size` | `prometheus.prometheusSpec.storageSpec.volumeClaimTemplate.spec.resources.requests.storage` |
| `monitoring.storage.storageClassName` | `prometheus.prometheusSpec.storageSpec.volumeClaimTemplate.spec.storageClassName` |
| `monitoring.grafana.enabled` | `grafana.enabled` (always set, default `true`) |
| `monitoring.grafana.adminSecretRef.name` | `grafana.admin.existingSecret` |
| `kyverno.podSecurity.level` | `policies.podSecurityStandard` (kyverno-policies) — not set when `none` |
| `kyverno.podSecurity.mode` | `policies.validationFailureAction` (kyverno-policies) — not set when level is `none` |

The `kyverno` addon installs two upstream charts; its `values` go to the
`kyverno` chart except the reserved top-level key `policies`, whose contents
go to the `kyverno-policies` chart. Likewise `storage` (a bundle of up to three
charts) takes values only under the reserved keys `ebsCSI`, `localPath` and
`autoresizer` (spec 230 §8); its controlled keys are listed in spec 230.

### 4.3 Defaulting and precedence
Effective config is computed in this order (later wins):

1. Compat-matrix defaults (version, images by digest)
2. Profile defaults (`dev` vs `production`: replicas, PDBs, persistence, resources)
3. Wiring defaults (e.g. KEDA's Prometheus address when `monitoring` is enabled)
4. Typed fields (§4.2)
5. `valuesFiles`, then `values`

`kaio validate --effective -o yaml` prints the fully defaulted config. Output
is deterministic (sorted keys) so it can be diffed and reviewed.

### 4.4 Escape hatch rules (`values` / `valuesFiles`)
- Allowed so users are never blocked by a missing typed field.
- **Conflict rule:** setting, through `values`, a Helm key that a typed field or
  wiring default controls is a validation error (`E_VALUES_CONFLICT`) naming
  both paths. Use the typed field instead. The mapping of typed field → Helm
  keys is owned by each addon.
- Escape-hatch use is reported as an `info` finding by `doctor`
  (`platform.values-override`) so reviewers see it.

### 4.5 Secret material is rejected
KAIO configuration never contains secrets (CLAUDE.md, ADR-0002).
Validation fails with `E_SECRET_IN_CONFIG` when, anywhere in the file or in
`valuesFiles`:
- a key matches a sensitive-name pattern (`password`, `passwd`, `secret`,
  `token`, `apiKey`, `privateKey`, `clientSecret`, `credentials`, case-insensitive)
  **and** has a non-empty string value, unless the key ends in `Ref`/`SecretRef`
  or the value is an object reference (`{name: ...}`), or the key is a typed
  field documented as holding a Secret *name* (e.g. `spec.server.tls.secretName`,
  spec 500) — value patterns below still apply to those; or
- a value matches the gitleaks rule set shipped with KAIO (tokens, keys, JWTs,
  kubeconfig blobs).

The error message shows the path and line, **never the value**.

### 4.6 Validation layers
| Layer | Needs cluster | Checks | Command |
|---|---|---|---|
| 1. Syntax | no | YAML parses, single document | `validate` |
| 2. Schema | no | types, enums, required, unknown fields (strict) | `validate` |
| 3. Semantic | no | addon names, namespace collisions, versions in compat matrix, `kubernetesVersion` compat (if set), conflict rule, secret rule, `delivery.mode: gitops` requires `delivery.argocd` when rendering for Argo CD (spec 210) | `validate` |
| 4. Cluster | yes | reachability, actual k8s version, existing installs, RBAC | `plan` |

### 4.7 Errors
Every error has: `code`, `path` (JSONPath, e.g. `spec.addons.kyverno.podSecurity.mode`),
`line`, `column`, `message`, `hint`. All errors are reported in one run (not
first-fail). `-o json` emits them as an array with a stable schema.

Initial codes: `E_YAML`, `E_SCHEMA_TYPE`, `E_SCHEMA_ENUM`, `E_SCHEMA_REQUIRED`,
`E_UNKNOWN_FIELD`, `E_UNKNOWN_ADDON`, `E_NAMESPACE_CONFLICT`,
`E_VERSION_UNSUPPORTED`, `E_K8S_INCOMPATIBLE`, `E_VALUES_CONFLICT`,
`E_SECRET_IN_CONFIG`, `E_UNSUPPORTED`, `E_FILE_NOT_FOUND`, `E_PATH_EXTERNAL`
(a referenced path escapes the config directory, §5), `E_METRICS_SOURCE`.
Spec 200 adds `E_DEPENDENCY_MISSING` (a `Hard` dependency is not enabled) and
`E_INTERNAL` (a KAIO bug, never a problem in the file). Spec 500 adds
`E_SERVER_AUTH`: `server.enabled` with an empty `server.auth.allowedGroups`. ADR-0018 adds
`spec.server.image` (a reference by `@sha256:` digest), `E_SERVER_IMAGE` (the
server is enabled, the build carries no image and `server.image` is unset, or
the reference has no digest) and `E_SERVER_TLS` (`server.tls` sets both or
neither of `secretName` and `certManager`, or `certManager` without an enabled
cert-manager addon and `defaultIssuer`). ADR-0019 adds `server.auth.oidc.sessionKeyRef`
(required in `oidc` mode), `redirectURL` (https; defaults to the ingress host,
else `E_SERVER_AUTH`), `groupsClaim` and `scopes`. ADR-0014 adds
`E_LICENSE_DENIED`: an enabled addon, or a deployed component of it, has a
license matched by `spec.policy.licenses.deny`. Matching is case-insensitive;
a deprecated SPDX id such as `AGPL-3.0` matches its `-only` and `-or-later`
forms. A component switched off by its typed toggle (e.g.
`monitoring.grafana.enabled: false`) is not checked.
Spec 220 adds `E_ISSUER_*` codes. Codes starting with `W_` are **warnings**
(`severity: warning` in `-o json`): they are reported but never fail validation.

### 4.8 Source of truth & schema publishing
- Go types in `api/v1alpha1/` are the source of truth.
- JSON Schema is **generated** into `schemas/v1alpha1/platform.json`; CI fails
  if the committed schema drifts from the Go types.
- `kaio init [--profile dev|production]` writes a commented, valid file with
  the `$schema` header.

## 5. Security considerations
- **Secrets:** rejected by §4.5; error output redacts values. Credentials are
  only ever referenced (`pullSecretRef`), resolved inside the cluster.
- **RBAC:** layers 1–3 need no cluster access at all; layer 4 runs with `kaio-reader`.
- **MCP:** a read-only `kaio_validate` tool may validate a config supplied by
  the client; the same secret rule applies, and the submitted content is not
  logged — only its hash in the audit record.
- **Path handling:** `valuesFiles` and `knowledge.dirs` are resolved relative
  to the config file; symlinks escaping that directory and absolute paths
  outside it are rejected unless `--allow-external-paths`.
- **Air-gap:** `registry.*` mirrors rewrite every image and chart reference;
  no layer of validation performs network calls. `imageMirror` is a registry host
  with an optional path and no scheme; `chartMirror` is an `oci://` repository
  (spec 200 §4.6). Other forms fail with `E_SCHEMA_TYPE`.
- **Audit:** `validate` is not audited (read-only, offline); `apply` records the
  hash of the effective config.

## 6. Acceptance Criteria
- [x] AC1: Given the example in §4.1, when `kaio validate` runs without any kubeconfig, then it exits 0.
- [x] AC2: Given an unknown field `spec.addons.keda.replicaz`, when validating, then it exits 1 with `E_UNKNOWN_FIELD`, the JSONPath, and the correct line/column.
- [x] AC3: Given a file with three independent errors, when validating, then all three are reported in one run.
- [x] AC4: Given `values: {adminPassword: "hunter2"}` (or a token matching the gitleaks rules), when validating, then it exits 1 with `E_SECRET_IN_CONFIG` and the output (all formats) does not contain the value.
- [x] AC5: Given `pullSecretRef: {name: registry-pull}` or a key ending in `SecretRef`, when validating, then no secret error is raised.
- [x] AC6: Given `kyverno.podSecurity.mode: Enforce` and `values` setting the Helm key controlled by it, when validating, then it exits 1 with `E_VALUES_CONFLICT` naming both paths.
- [x] AC7: Given two addons with the same `namespace`, when validating, then `E_NAMESPACE_CONFLICT`.
- [x] AC8: Given a `version` not in the compat matrix, or `kubernetesVersion` outside the supported range, when validating, then `E_VERSION_UNSUPPORTED` / `E_K8S_INCOMPATIBLE`.
- [x] AC9 *(amended by ADR-0009)*: Given `delivery.mode: gitops` with a valid `delivery.argocd` block, validation passes; given an unknown mode, `E_SCHEMA_ENUM`.
- [x] AC10: Given the same input, `kaio validate --effective -o yaml` produces byte-identical output across runs and platforms, applying the §4.3 precedence (table-driven tests per layer).
- [x] AC11: `kaio init --profile dev` and `--profile production` each produce a file that passes AC1.
- [x] AC12: CI fails when `schemas/v1alpha1/platform.json` differs from the schema generated from `api/v1alpha1`.
- [x] AC13: Given `valuesFiles: ["../../etc/passwd"]`, when validating without `--allow-external-paths`, then it exits 1 and the file is not read.
- [x] AC14: `kaio validate -o json` output validates against a published error schema.
- [x] AC15: `metrics.source: external` requires exactly one of `url` (HTTPS) or `serviceRef`; `metrics.source: kaio` requires the `monitoring` addon enabled; violations yield `E_METRICS_SOURCE` (added by #28, spec 200 §4.9).
- [x] AC16: With `policy.licenses.deny: [AGPL-3.0-only, AGPL-3.0-or-later]` and `monitoring.grafana.enabled: true`, validation fails with `E_LICENSE_DENIED` naming Grafana and hinting `grafana.enabled: false`; with Grafana disabled it passes (ADR-0014).

## 7. Alternatives considered
- **Plain Helmfile-like YAML without `apiVersion/kind`:** simpler, but no
  versioning path and no clean route to a CRD later.
- **CUE / Jsonnet:** powerful, but adds a language to learn and audit;
  templating is a non-goal.
- **Lenient parsing (ignore unknown fields):** friendlier, but silent typos are
  exactly the failure we are preventing.

## 8. Decisions
- `kubernetesVersion` is **optional**; when absent, the Kubernetes compat check runs in `plan`.
- No typed fields for `cert-manager` and `keda` in v1alpha1; they are added via their 2xx specs when needed.
