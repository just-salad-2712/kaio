# ADR-0018: The kaio-server chart ships in the binary; the image digest is stamped at release

- **Status:** accepted
- **Date:** 2026-12-05

## Context
Spec 500 §4.1 installs kaio-server "like an addon, from a signed chart in
this repo", with a digest-pinned, signed image. Spec 210 §4.6 also publishes
the chart to an OCI registry for Helm and Argo CD users. Three questions are
open:

1. **Where `kaio apply` gets the chart.** Fetching the published OCI chart
   needs network access and signature verification in the CLI. It also
   cannot work for an unreleased build.
2. **How the image is pinned.** Every addon image is pinned by digest from
   the compatibility matrix (spec 200 §4.6). The server image contains the
   `kaio` binary, so the binary cannot embed its own image's digest.
3. **Where RBAC rules live.** The reader rules are Go code (`internal/rbac`,
   `kaio rbac`). The published chart must carry RBAC for users without the
   CLI.

## Decision
- **Chart.** `charts/kaio-server` is first-party (Apache-2.0) and is
  embedded in the binary.
  - The engine installs it as the built-in component `server`: release
    `kaio-server` in `kaio-system`, enabled by `spec.server.enabled`. It is
    rendered, planned, applied, recorded and uninstalled like an addon.
  - Its repository is `embedded://kaio-server-<chart version>`. The digest
    is computed from the embedded files, so the binary's signature covers
    the chart.
  - At release the same directory is packaged, pushed to
    `oci://ghcr.io/just-salad-2712/charts/kaio-server` and signed (M10,
    spec 210 §4.6).
- **Image.** `ghcr.io/just-salad-2712/kaio` is distroless static, runs as
  non-root and runs `kaio server`.
  - The release workflow builds the image first. It then links the CLI
    archives with `-X …/buildinfo.serverImage=<repo>@sha256:<digest>`. The
    binary inside the image does not need that value.
  - `spec.server.image` (a reference with `@sha256:`) overrides the stamped
    value, for development builds, tests and custom builds. `imageMirror`
    applies to either.
  - With neither, validation fails with `E_SERVER_IMAGE`; KAIO never deploys
    a tag.
- **RBAC.** `internal/rbac` generates the server's RBAC. The chart's
  `templates/rbac.yaml` is written by `make generate` and checked for drift
  in CI, like the JSON schemas. The server identity gets:
  - ClusterRole `kaio-server`: the reader rules plus `create` on
    `tokenreviews`, bound to ServiceAccount `kaio-server`;
  - Role `kaio-server` in `kaio-system`: `leases` (get, create, update) and
    `configmaps` (get, list, watch, create, update, delete);
  - when metrics come from the monitoring addon, the `services/proxy` Role
    for that one Service.

  The server never uses the user-applied `kaio-reader` ClusterRole, so
  uninstalling the server cannot remove it.
- **Configuration.** The engine passes the server a sanitized `kaio.yaml`
  in a ConfigMap:
  - `valuesFiles` are dropped, because the server never installs, and the
    file goes through the same secret checks as the input;
  - TLS comes from `tls.secretName`. With `tls.certManager`, the chart
    renders a cert-manager `Certificate` issued by `defaultIssuer`. It is
    part of the release, not wiring, because the pods need the Secret
    before they can become Ready.

## Consequences
- The CLI needs no network access or cosign code to install the server, and
  air-gapped installs only mirror the image.
- Development builds need `spec.server.image`. The kind e2e builds the image,
  pushes it to a local registry and pins it by digest.
- The chart's RBAC cannot drift from the CLI's reader rules.
- Spec 100 gains `spec.server.image` and `E_SERVER_IMAGE`; spec 500 §4.1 and
  spec 210 §4.6 point here.
