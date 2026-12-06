# v0.1.0-beta implementation plan

Living plan for reaching the beta defined in ADR-0007. Specs are the source of
truth; this file only orders the work. Update the status column in the same PR
that completes a milestone.

Rules: one concern per PR · every PR lists the ACs it satisfies · CI green
before merge · no code without an accepted spec (all beta specs are accepted).

| # | Milestone | Scope (PR-sized steps) | ACs | Status |
|---|---|---|---|---|
| M0 | Specs | 000, 001, 002, 100, 200, 210, 220, 230, 300, 400, 500; ADR-0001…0011 | — | ✅ done |
| M1 | Go foundation | `go.mod`, layout (`cmd/kaio`, `pkg/`, `internal/`, `api/v1alpha1`), cobra root + `version`, Makefile (`lint test build`), golangci-lint config, CI `go` job (build, vet, test -race, govulncheck), gomod Dependabot, CodeQL for Go | — | ✅ done |
| M2 | Config | `api/v1alpha1` types, strict YAML decoding with line/col, defaulting, secret detection, path confinement, `validate`, `init`, JSON Schema generation + drift check | 100-AC1…AC15 | ✅ done |
| M2b | Issuer config | spec 220 types (`cert-manager.issuers`, `defaultIssuer`), §4.3 validation codes, warning severity | 220-AC1 (validation), AC2, AC3 | ✅ done |
| M3 | Engine core | ADR-0012 (Helm v4, k8s libs v0.37 lockstep); addon interface, registry + DAG, `ReadClient` (Secret-refusing), compat matrix loader + digest verification + `license` allowlist (ADR-0011/0014), installation record, Lease lock, audit sink | 200-AC1…AC5, AC9, AC10, AC14 | ✅ done (AC4 with M4 Render; also AC17, AC20 engine check) |
| M4 | Walking skeleton | Helm SDK executor, `plan` (client + server diff), `apply`, `status`, `uninstall` with **cert-manager** + managed ClusterIssuers; kind e2e job in CI | 001-AC1(partial), AC2, AC6; 200-AC6, AC8, AC12, AC13, AC15, AC16; 220-AC1 (render), AC4, AC5, AC8 | ✅ done (kind e2e `test/e2e`; 001-AC1 completes with all 4 addons in M5; 220-AC5 needs KEDA/Kyverno webhook wiring → M5) |
| M5 | Remaining addons | monitoring, KEDA, Kyverno (+ upstream policies) and wiring; profiles; `mirror list` | 001-AC1, AC3–AC5; 200-AC7, AC11 | ✅ done (also 220-AC5; image digests in the matrix via `make pin-images`) |
| M5c | Storage | `storage` addon: aws-ebs (IRSA, encryption) / local-path / none, managed StorageClasses, pvc-autoresizer autoscale, rightsizing config (spec 230) | 230-AC1…AC5, AC7…AC9, AC11 | ✅ done except AC5 (csi-hostpath autoscale e2e, follow-up) and AC11 (EKS nightly: needs a maintainer IAM role) |
| M5b | GitOps render | `delivery.mode: gitops`, `kaio render --format argocd\|manifests`, `--verify-artifacts`, secret scan on output, `E_GITOPS_MODE` (spec 210, ADR-0009); issuers in last sync-wave | 210-AC1…AC8, AC10; 100-AC9 (amended); 220-AC9 | ✅ done except AC4 (+ AC1 schema check) — Argo CD on kind, follow-up; AC10 with M6 doctor |
| M6 | Doctor | finding model, ≥20 rules (incl. spec 220 `cert-manager.*` + renewal + control-plane cert expiry, spec 230 `storage.*` + rightsizing/cost), `--security`, SARIF, `--fail-on`; eval scenarios E1–E5, E8–E11 | 001-AC7…AC9; 220-AC6, AC7, AC10, AC11; 230-AC6, AC10, AC12…AC15 | ✅ done (follow-ups: 220-AC6/AC7, 230-AC10 audit-log half, 230-AC5, 210-AC4). M6a: finding model, rule registry, `kaio doctor` (table/json/yaml/sarif, `--fail-on`, `--security`, `--addon`), 24 cert-manager/keda/kyverno/platform/security rules; M6b: 11 object-based `storage.*` rules; M6c: Prometheus client (service proxy), 3 `monitoring.*`, 4 metric `storage.*`, 3 `cost.*` rules; M6d: `platform.control-plane-cert-expiring` (from the client's TLS handshakes), `gitops.argocd-app-health-disabled` + `kaio-reader-argocd` Role (210-AC10), SARIF validated against the OASIS schema (001-AC8), no volume deletes (230-AC10 static half), kind e2e with 5-day control-plane certs (220-AC11), eval scenarios E1–E5, E8–E11 on kind (001-AC7, 230-AC6); M6e: `platform.addon-drift` (the last §4.4 rule). Remaining (follow-ups): 220-AC6/AC7 (API audit log, HTTP-01 on kind), 230-AC10 audit-log half |
| M7 | Knowledge + MCP | embedded knowledge pack, BM25, local runbooks; MCP stdio tools, envelope, sanitization, audit; E6/E7 | 001-AC11…AC16; 300-AC1…AC10 | ✅ M7a: knowledge pack (a document per rule, merged with the rule registry; 9 runbooks), in-memory BM25 (ADR-0016), local runbooks (`--knowledge-dir`, `spec.knowledge.dirs`), `kaio knowledge search` (001-AC16). M7b: `kaio mcp serve` (stdio) — 8 read-only tools, 4 resources, 2 prompts, envelope with untrusted `clusterData`, sanitization + redaction (`internal/redact`), cursor pagination, per-call audit (300-AC1, AC2, AC5, AC7–AC10; 001-AC15). M7c: e2e MCP sweep as the reader — E6 injection, E7 canary Secrets (MCP, audit, CLI), API server audit log shows no write or dry-run request (300-AC3, AC4, AC6; 001-AC10–AC14) |
| M8 | kaio-server | server chart, hardening, leader-elected scans, REST API, MCP HTTP, OIDC/TokenReview auth, headers, rate limits | 500-AC1…AC5, AC8…AC13 (AC11 `kaio ui` moved to M9) | ✅ M8a+b: ADR-0017 (`kaio server` in the same binary, stdlib HTTP, client-go leader election), chunked scan storage with retention (500-AC17), leader-elected scan loop, `auth.allowedGroups` + `E_SERVER_AUTH` (500-AC4); `kaio server`: TokenReview auth with `allowedGroups` (AC3), REST API and `/mcp` over streamable HTTP, security headers, request limits, per-identity rate limits (AC12), TLS 1.2+ with reload, plain HTTP only on loopback (AC10), audit to stdout and a per-replica ring, Prometheus metrics. M8c (ADR-0018): `charts/kaio-server` embedded in the binary and installed as component `server`, digest-pinned distroless image (`spec.server.image` / release-stamped), generated RBAC, cert-manager `Certificate`, NetworkPolicy, PDB; kind e2e with a local registry: 2 Ready replicas under PSA `restricted`, leader failover < 30 s, 401/403/200, MCP over `/mcp`, no canary or token in responses, logs or metrics, SubjectAccessReview matrix (AC1, AC2, AC8, AC9, AC13, AC15). M8d (ADR-0019): `oidc` mode with go-oidc — Authorization Code + PKCE login, sealed-cookie sessions (8 h / 1 h), CSRF-protected logout, issuer JWTs as bearer tokens, Secrets mounted as files, IdP egress in the NetworkPolicy; mock-IdP tests (AC5) |
| M9 | Web UI | templates + htmx pages (incl. Savings view, spec 230 §4.5), CSP, browser tests (XSS/CSP), accessibility | 500-AC6, AC7, AC11, AC14 | ✅ server-rendered `html/template` pages with no JavaScript (Overview, Findings, Finding, Savings, Plan, Knowledge, Audit), embedded CSS with an AA-checked light/dark palette, UI on the oidc session or `kaio ui` (127.0.0.1, one-time token; AC11); chromedp browser tests in CI: CSP blocks inline script (AC6), untrusted text escaped and marked (AC7), contrast/landmarks/labels/keyboard (AC14) |
| M10 | Release | goreleaser, cosign keyless, SBOM, SLSA provenance, signed OCI chart `kaio-server` (spec 210 §4.6), quickstart doc tested in CI, threat-model checklist | 001-AC17, AC18; 210-AC9; 400-AC1…AC3 | 🚧 M10a (ADR-0020): tag-triggered release — multi-arch image, goreleaser CLI linked with the image digest, OCI chart, cosign keyless, SPDX SBOMs, GitHub provenance attestations, verify job running `docs/user/verify.md`; PR snapshot job. M10b: `docs/quickstart.md` run on kind (001-AC18); `internal/doclint` checks the threat model (400-AC1, AC2) and `make threat-check` gates a beta tag (AC3). M10c: kind e2e installs the chart from a local OCI registry with `helm install oci://` and an Argo CD Application, after `cosign verify` (210-AC9). Open: 001-AC17 needs the first rc tag |
| — | Beta tag | maintainer tags `v0.1.0-beta.1` on `release-0.1` (agents never tag) | ADR-0007 exit criteria | ⏳ |

## Spec changes after M1 (implementers: re-read before starting)
- 2026-12-04 — ADR-0009 / spec 210: `delivery.mode: gitops` is **valid** in v1alpha1;
  spec 100 AC9 amended (no longer `E_UNSUPPORTED`). Affects M2 config types/validation.
- 2026-12-04 — spec 100: supported Kubernetes is 1.35–1.37 (newest stable 1.37), so the
  §4.1 example uses `kubernetesVersion: "1.36"`; addon `version` is the chart version;
  typed-field → Helm-key table and kyverno `values.policies` routing added (§4.2).
- 2026-12-04 — #23: spec 220 §4.5 renewal + control-plane cert check; new spec 230 storage
  (M5c); spec 400 T18; ADR-0010 platform tiers (Tier 1: kubeadm/k3s/RKE2 + EKS) and scope freeze.
- 2026-12-04 — #25: ADR-0011 — compat-matrix entries need `license` (SPDX) + allowlist test (M3);
  spec 220 `vault` issuer documented for OpenBao (AC12).
- 2026-12-04 — spec 230 §4.5 rightsizing/cost recommendations (read-only) added by maintainer
  override; volume shrink/migration is v0.2 (`backlog-v0.2.md`).
- 2026-12-04 — spec 200 §4.2: documented MVP apply order and the `Dependencies(nil)`
  superset contract; new codes `E_DEPENDENCY_MISSING`, `E_INTERNAL` listed in spec 100 §4.7.
- 2026-12-04 — spec 100 §4.7: `E_LICENSE_DENIED` matching rules (ADR-0014, AC16);
  `monitoring.grafana.enabled` → `grafana.enabled` in the typed-field table; spec 200
  §4.6 lists `license`/`upstream`/`components` in the compat matrix.
- 2026-12-05 — spec 200 §4.4: the installation record (not the Lease) is the first `Store`
  Kubernetes-backend user; the Lease lock uses the API directly. §4.8: explicit CRD resources
  and `<service>:<port>` proxy resource name.
- 2026-12-05 — spec 200 §4.3: hash-based change detection (`baseRecord`, per-release input
  hashes); server-mode object diff is per object of the Helm server dry-run manifest vs the
  deployed manifest (contents hashed, never shown); Helm keeps release storage in Secrets
  of the release namespace (applier identity only).
- 2026-12-05 — spec 001 §4.3: `kaio uninstall` requires `--yes`. `plan --diff-mode auto`
  picks `server` when a SelfSubjectAccessReview allows creating the apply Lease in
  `kaio-system` (the applier identity), else `client`; the live cluster version is used for
  compatibility checks.
- 2026-12-05 — 200-AC6/AC15 "no writes / no dry-run" are verified on kind through
  resourceVersions, audit events and the reader's RBAC (no write verbs) rather than an API
  server audit log.
- 2026-12-05 — spec 200 §4.4: chart-rendered objects keep `managed-by: Helm` and carry
  `kaio.io/platform`; `managed-by: kaio` marks engine-applied objects and release records.
  §4.7: KEDA's default Prometheus address is a `kaio-prometheus` ConfigMap (KEDA has no chart
  value for it); KEDA and Kyverno webhook certificates use the charts' cert-manager mode with
  their own self-signed CA (independent of `defaultIssuer`, 220-AC5).
- 2026-12-05 — spec 200 §4.6: compat-matrix `images` (`ref` + `digest`) generated by
  `hack/pin-images`; post-renderer rewrite incl. flag values and hooks; `E_IMAGE_UNPINNED`;
  `chartMirror` is an `oci://` repository (`<chartMirror>/<chart>:<version>`); `imageMirror`
  replaces the registry host and keeps the path; `mirror list [-f | --all]`; plan JSON lists
  images. Spec 001: §4.2 example uses `imageMirror`/`chartMirror`; AC3 names
  `E_K8S_INCOMPATIBLE` / `E_VERSION_UNSUPPORTED`.
- 2026-12-05 — M5c: spec 230 §8 amendments — `autoscale.threshold`/`increase` removed
  (pvc-autoresizer only has per-PVC settings), `maxSize` enforced by a ValidatingAdmissionPolicy,
  `classes[].provisioner` for provider `none`, reserved values keys `ebsCSI`/`localPath`/
  `autoresizer`, namespace `kaio-storage`, provisioner `kaio.io/local-path`, kyverno audit
  policy deferred. Spec 200 §4.2: MVP order `cert-manager, keda, kyverno, storage,
  monitoring` and early wiring (`EarlyWirer`); §4.6: embedded charts (ADR-0015) and no
  `helm test` hooks. Spec 100 §4.2: storage typed fields and formats.
- 2026-12-05 — M5b: spec 210 §4.3 — Argo CD Applications use directory sources of the
  rendered, pinned manifests (one directory per release, wave = layer × 10 + release index,
  early wiring next, wiring 90); config hash in `kaio-render.txt`; offline by default;
  `uninstall` also refuses `E_GITOPS_MODE`; generated Secrets detected by double render,
  `monitoring.grafana.adminSecretRef` (spec 100 §4.2) for Grafana. 210-AC4 (Argo CD on kind)
  follows separately; AC9 is M10; AC10 is M6.
- 2026-12-05 — spec 200 §4.1: cluster facts (`RenderInput.Facts`, read before render with the
  read-only client) and `Noter` plan notes. Spec 230 §4.1/AC8: a foreign `ebs.csi.aws.com`
  CSIDriver makes KAIO skip the driver (plan note) instead of `E_FOREIGN_RELEASE`.
- 2026-12-05 — M6a: spec 001 §4.3 usage errors exit 64 (2 is reserved for `--fail-on`
  findings); §4.4 finding `message` and evidence `{source, text, untrusted}`. Spec 200 §4.1:
  doctor rules live in a rule registry (`internal/doctor`), not on the `Addon` interface;
  §4.8: reader gains `autoscaling` HPAs, `networking.k8s.io` ingresses/ingressclasses,
  `apiregistration.k8s.io` apiservices and `policies.kyverno.io` policies.
- 2026-12-05 — M6c: spec 230 §8 — rightsizing IDs are `cost.*`; `ebs-gp3-overprovisioned`
  uses the EBS CSI driver's NVMe node metrics; metric rules without Prometheus become one
  `platform.metrics-unavailable` finding (also spec 001 §4.4).
- 2026-12-05 — M6d: spec 210 §4.3 / spec 200 §4.8 — in gitops mode the reader gains a
  Role `kaio-reader-argocd` (get, `resourceNames: [argocd-cm]`, Argo CD namespace) so
  doctor can see the Application health check; the rule is silent when it cannot.
  Spec 230 §8: AC10 is enforced by refusing charts that would make Helm own volumes.
  Spec 001 §4.7: eval scenarios run inside the all-addons e2e (`test/e2e/eval_test.go`)
  instead of `test/eval/`; doctor gains the hidden `--assume-time` flag for time-based rules.
- 2026-12-05 — M6e: spec 001 §4.4 defines `addon-drift` from what the reader can see
  (missing recorded wiring; workloads whose `helm.sh/chart` differs from the record).
- 2026-12-05 — M7a: spec 001 §4.6 / AC16 — knowledge search is an in-memory BM25 index
  built by KAIO (ADR-0016) instead of bleve; nothing is written to disk.
- 2026-12-05 — M7b: spec 300 §4.1–4.3 — `kaio://knowledge/{+path}`, `kaio://findings/{id}`
  is a rule ID; `nextCursor` omitted on the last page, cursors bound to their arguments
  and to one cached doctor run; untrusted text normalized before redaction; 64 KiB covers
  the structured content and its text rendering.
- 2026-12-05 — M7c: spec 001 AC12 — doctor and MCP share one cleaning pipeline
  (`redact.Clean`): escapes and invisible characters are removed (not replaced) and
  secrets are redacted in CLI output too; `kaio mcp serve` has the hidden `--assume-time`.

- 2026-12-05 — M8a (ADR-0017): spec 500 — `allowedGroups` moves from `auth.oidc` to
  `auth` (both modes), empty is `E_SERVER_AUTH` (spec 100 §4.7, AC4 amended); auth mode
  defaults to `kubernetes`; the server may `create` `tokenreviews` (a review, not a write);
  the image runs `kaio server`.
- 2026-12-05 — M8b: spec 500 §4.3 — REST responses use the MCP envelope; finding IDs
  are stable hashes of rule and resource; query parameters and error statuses defined;
  the metrics/probe port is plain HTTP behind the NetworkPolicy. Store ConfigMaps carry
  `kaio.io/store-group` so a prefix List is selected on the API server (ADR-0017).
- 2026-12-05 — M8c (ADR-0018): the kaio-server chart is embedded in the binary and installed
  last as component `server`, after the wiring phase (gitops: sync-wave 95), because its
  Certificate needs the ClusterIssuers; its metrics Role exists only with a Prometheus source; its ClusterRole `kaio-server` is generated from the reader
  rules (not bound to `kaio-reader`), and in `kubernetes` mode it gets no Secret access
  (TLS is mounted); the chart renders the cert-manager `Certificate`. Spec 100 gains
  `server.image`, `E_SERVER_IMAGE` and `E_SERVER_TLS`; 500-AC13 is checked on kind with the
  `restricted` Pod Security Standard instead of Kyverno.
- 2026-12-05 — M8d (ADR-0019): spec 500 §4.4/§5 — the OIDC client secret and session key
  are mounted as files and the server has no `secrets` permission (AC2/AC15 lose the
  exception); bearer tokens in `oidc` mode are issuer JWTs for the client ID; sessions are
  for UI paths only; `/login`, `/oauth2/callback`, `POST /logout`. Spec 100 gains
  `auth.oidc.sessionKeyRef`, `redirectURL`, `groupsClaim`, `scopes`.
- **2026-12-06 (M9):** spec 500 — the Web UI has no JavaScript, so no htmx
  is vendored (filters are GET forms, pagination is links); the Savings view
  is listed among the pages; `kaio ui` details (single-use token for 5 min at
  `GET /ui/login`, `SameSite=Strict` non-`Secure` cookie on loopback, no
  bearer tokens); AC14 is checked by an in-repo script in headless Chrome
  (chromedp) instead of axe-core.
- **2026-12-06 (M10a, ADR-0020):** releases come from one `v*`-tag workflow:
  multi-arch image first (signed, SBOM attestation, provenance), then the
  CLI via goreleaser linked with that digest (checksums signed with a
  Sigstore bundle, SPDX SBOM per archive, provenance) and the OCI chart
  with `image.ref` defaulting to the digest (signed, provenance); a verify
  job runs `docs/user/verify.md`. Provenance uses GitHub artifact
  attestations (SLSA v1) rather than slsa-github-generator. The chart's
  `license` field moved to the `artifacthub.io/license` annotation
  (`helm lint --strict`).
- **2026-12-06 (M10b):** spec 400 — AC2's "spec that adds a listener,
  credential or trust boundary" is checked as: every feature spec (100+)
  relates `spec-400` unless it declares `security_surface: none`; specs 100,
  200, 210, 300 and 500 now relate it. AC3's checklist is `make threat-check`.
- **2026-12-06 (M10c):** spec 210 AC9 is split by where it can run: install
  via `helm install oci://` and an Argo CD Application, and `cosign verify`
  with a per-run key, on kind in CI; the keyless signature of the published
  chart in the release `verify` job.

Post-beta items live in [`backlog-v0.2.md`](backlog-v0.2.md).

## Environment notes for contributors / agents
- Go ≥ 1.26 (Go 1.24/1.25 are out of upstream support); the toolchain is
  pinned via the `toolchain` directive in `go.mod`. Module downloads require
  access to `proxy.golang.org` and `sum.golang.org`; never disable checksum verification (`GOSUMDB=off`,
  `GOFLAGS=-insecure`) to work around network limits.
- Kubernetes e2e runs on kind in GitHub Actions; local runs need Docker with cgroup v2
  (kind node images for Kubernetes 1.37 do not boot on cgroup v1 hosts).
