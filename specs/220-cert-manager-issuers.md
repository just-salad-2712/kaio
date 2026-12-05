---
spec: 220
title: cert-manager managed ClusterIssuers
status: accepted
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [spec-100, spec-200, spec-210, spec-400, spec-500]
personas: [P1, P2]
use_cases: [UC1, UC5]
---

# cert-manager managed ClusterIssuers

## 1. Problem
Installing cert-manager is only half the job: teams then hand-write
ClusterIssuers (ACME, internal CA, Vault), often with credentials pasted into
manifests, staging ACME endpoints left in production, or no issuer at all —
so certificates silently stay pending.

## 2. Goals
- Declare common ClusterIssuers as typed fields in `kaio.yaml`.
- Credentials only ever by reference; validation catches unsafe or broken setups.
- One `defaultIssuer` that KAIO wiring uses for user-facing TLS (e.g. kaio-server ingress).
- Doctor rules that explain why an issuer or certificate is not working.

## 3. Non-goals (beta)
- Namespaced `Issuer` objects, Venafi/other external issuers, trust-manager.
- Creating or rotating the referenced Secrets (users/ESO/Vault own them).
- Per-domain solver routing beyond what is listed in §4.2.

## 4. Proposal

### 4.1 Configuration (extends spec 100 §4.2 for `cert-manager`)
```yaml
spec:
  addons:
    cert-manager:
      enabled: true
      defaultIssuer: letsencrypt
      issuers:
        - name: selfsigned-dev
          selfSigned: {}
        - name: internal-ca
          ca:
            secretRef: { name: internal-ca-keypair }        # tls.crt/tls.key, in cert-manager namespace
        - name: letsencrypt
          acme:
            server: production                              # production | staging | <https URL>
            email: platform@example.com
            privateKeySecretRef: { name: letsencrypt-account }   # created by cert-manager
            solvers:
              - http01: { ingressClassName: nginx }
              - dns01:
                  route53: { region: ap-southeast-1, role: "" }  # IRSA preferred, no static keys
                selector: { dnsZones: ["example.com"] }       # per solver, as in cert-manager
        - name: vault
          vault:
            server: https://vault.example.com
            path: pki_int/sign/kaio
            caBundleSecretRef: { name: vault-ca }
            auth:
              kubernetes: { role: cert-manager, mountPath: /v1/auth/kubernetes }
```
- Exactly one of `selfSigned`, `ca`, `acme`, `vault` per issuer.
- DNS-01 providers in beta: `route53`, `cloudflare` (`apiTokenSecretRef`),
  `azureDNS` (workload identity), `cloudDNS` (workload identity), `rfc2136`
  (`tsigSecretSecretRef`). Static cloud keys are not offered where workload
  identity exists.
- Vault auth in beta: `kubernetes` (preferred) or `appRole` (`secretRef`).
  Token auth is not offered.
- The `vault` issuer type targets the Vault HTTP API and is used with either
  **OpenBao** (MPL-2.0, the open option per ADR-0011) or a user-provided Vault.
  KAIO never installs either. AC12: a `vault` issuer against OpenBao on kind becomes Ready.

### 4.2 Rendering & ordering
- Issuers are **wiring objects** of cert-manager (spec 200 §4.7): rendered as
  `ClusterIssuer` resources, applied in the wiring phase (direct) or last
  sync-wave (gitops, spec 210), labelled `app.kubernetes.io/managed-by: kaio`.
- Internal webhook certificates for KEDA/Kyverno keep using a KAIO-managed
  internal CA chain (`kaio-selfsigned` → `kaio-internal-ca`) regardless of
  user issuers, so webhooks never depend on external ACME/Vault reachability.
- `defaultIssuer` is used for user-facing TLS created by KAIO (kaio-server
  ingress/Service certificates, spec 500).

### 4.3 Validation (spec 100 layer 3)
| Code | Condition |
|---|---|
| `E_ISSUER_DUPLICATE` | two issuers with the same name |
| `E_ISSUER_TYPE` | zero or multiple issuer types set |
| `E_ISSUER_DEFAULT_UNKNOWN` | `defaultIssuer` not in `issuers` |
| `E_ISSUER_ACME_EMAIL` | ACME without a syntactically valid email |
| `E_ISSUER_ACME_STAGING_PROD` | `server: staging` used as `defaultIssuer` with `profile: production` |
| `E_ISSUER_URL` | non-HTTPS ACME/Vault server URL |
| `E_SECRET_IN_CONFIG` | any inline credential (spec 100 §4.5 applies to all issuer fields) |
| `W_ISSUER_ACME_AIRGAP` | ACME issuer while `registry.imageMirror` is set (likely air-gapped) — warning |

### 4.4 Doctor rules (`cert-manager.*`)
- `issuer-not-ready` (exists in spec 001) — evidence: issuer conditions.
- `issuer-secret-missing` — derived **only from the issuer's status
  conditions** (cert-manager reports a missing/invalid referenced Secret in
  the `Ready` condition reason/message). KAIO never queries Secrets.
- `acme-challenge-failing` — pending `Challenge` older than 10 min, with reason.
- `ca-issuer-expiring` — CA certificate of a `ca` issuer expires in < 30 days
  (read from the issuer status / `Certificate` resource, not from the Secret).
- `default-issuer-unused` — info: no Certificate references `defaultIssuer`.

### 4.5 Renewal (added 2026-12-04)
cert-manager renews every `Certificate` automatically; KAIO makes renewal safe and visible:
- Profile defaults for KAIO-created certificates: `duration` 90d, `renewBefore` 30d
  (`dev`: 30d / 10d). Validation warns (`W_RENEW_BEFORE_TOO_SHORT`) when
  `renewBefore` < 1/3 of `duration` on certificates KAIO renders.
- Doctor `certificate-renewal-failing`: certificate past its renewal time but
  not renewed, with the cert-manager reason as untrusted evidence.
- Doctor `platform.control-plane-cert-expiring` (self-hosted, Tier 1): reads
  the Kubernetes API server's serving certificate expiry from the TLS
  handshake KAIO already performs (no extra permissions) and warns < 30 days,
  high < 7 days; links the `kubeadm certs renew` runbook. KAIO does not renew
  control-plane certificates (requires node access). The rule is skipped on
  managed control planes (EKS/AKS/GKE detected from node/provider labels),
  where the provider rotates these certificates.
- `monitoring` wiring: `PrometheusRule` for certificates not renewed 7 days
  before expiry (in addition to the expiry alert).
- AC10: a Certificate whose issuer is broken past `renewBefore` yields
  `certificate-renewal-failing`; AC11: an API server cert expiring in 5 days
  (kind with a short-lived test cert) yields `control-plane-cert-expiring` high.

## 5. Security considerations
- **Secrets:** only `*SecretRef` names are accepted; the secret rule rejects
  inline keys, tokens, TSIG secrets, AppRole secret IDs. KAIO grants itself
  **no** access to Secrets for this feature: Kubernetes RBAC cannot restrict
  `get`/`list` on secrets to metadata (a `PartialObjectMetadata` request is
  authorized with the same verb that returns full data), so existence checks
  rely solely on cert-manager's issuer status.
- **Least privilege for cloud DNS:** workload identity (IRSA, Azure/GCP
  workload identity) preferred and documented; static keys only for providers
  without an identity option.
- **Production safety:** staging ACME as default in production is a hard error.
- **Webhook resilience:** internal CA chain isolates webhook TLS from external issuers.
- **Threat model:** extends T4/T5 (secret leakage) — no new trust boundary.

## 6. Acceptance Criteria
- [x] AC1: The §4.1 example validates; each issuer renders to a `ClusterIssuer` matching cert-manager's CRD schema (golden + schema tests).
- [ ] AC2: Each validation code in §4.3 is produced by a dedicated table-driven test case.
- [ ] AC3: An inline `apiToken: abc…` under a cloudflare solver fails with `E_SECRET_IN_CONFIG` without echoing the value.
- [x] AC4: On kind, a `selfSigned` and a `ca` issuer become Ready; a Certificate using `defaultIssuer` is issued.
- [x] AC5: KEDA and Kyverno webhooks use the internal CA chain even when `defaultIssuer` points to an unreachable ACME server (webhooks stay Ready).
- [ ] AC6: Deleting the Secret referenced by a `ca` issuer produces `issuer-secret-missing` from the issuer condition; KAIO issues no request of any verb on `secrets` (API audit log check).
- [ ] AC7: A failing HTTP-01 challenge (unroutable ingress) produces `acme-challenge-failing` with the challenge reason as untrusted evidence.
- [x] AC8: Removing an issuer from `kaio.yaml` removes its `ClusterIssuer` on the next apply/render; issuers not labelled `managed-by: kaio` are never touched.
- [x] AC9: In gitops mode, issuers appear in the last sync-wave of `kaio render` output.

## 7. Alternatives considered
- **Leave issuers to `values`/manual YAML:** keeps today's failure modes.
- **Namespaced Issuers:** more flexible, more surface; ClusterIssuers cover the common case for beta.

## 8. Decisions
- Secret existence is never checked directly (RBAC cannot grant metadata-only
  access); `issuer-secret-missing` uses issuer status conditions only.
