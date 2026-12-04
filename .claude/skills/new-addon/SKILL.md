---
name: new-addon
description: Add or extend a built-in KAIO addon (e.g. cert-manager, istio, keda, monitoring). Use when implementing an addon from an accepted spec in the 2xx range.
---

# Add a KAIO addon

Precondition: an accepted `specs/2xx-<addon>.md` exists. If not, use the `write-spec` skill and stop.

Checklist — every item maps to code + tests:

1. **Interface** — implement the `Addon` interface in `internal/addons/<name>/`: `Name`, `DependsOn`, `Render`, `Install`/`Upgrade`, `Status`, `Doctor`.
2. **Dependencies** — declare `DependsOn` precisely (CRDs/webhooks needed before install). Add a DAG test.
3. **Wiring** — cross-addon integration (CA, ServiceMonitors, scalers, telemetry) only when the peer addon is enabled; table-driven tests for enabled/disabled combinations.
4. **Compatibility** — add supported versions to the compat matrix (addon × Kubernetes × peers); test that an unsupported combo fails `plan`.
5. **Doctor rules** — each finding has: id (`<addon>.<check>`), severity, message, remediation. Unit test with fixtures under `testdata/` (fake data only).
6. **Security** — minimum RBAC added to the read-only/apply ClusterRoles separately; never read Secret `.data`; images pinned by digest; air-gap: all image/chart refs overridable via registry mirror.
7. **Profiles** — values for `dev` and `production` profiles.
8. **e2e** — kind test under `test/e2e/<name>/`: apply → status healthy → apply again (no changes) → doctor clean.
9. **Docs** — `docs/addons/<name>.md` with config reference and doctor rule list.
10. Update the spec status to `implemented` in the same PR.
