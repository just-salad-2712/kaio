# ADR-0020: Releases are built by one tag-triggered workflow: image first, then CLI and chart, then a verify job

- **Status:** accepted
- **Date:** 2026-12-06

## Context
Spec 001 AC17 needs cosign signatures, an SPDX SBOM and SLSA provenance
on every release artifact, each verifiable with documented commands.
Spec 210 §4.6 publishes the `kaio-server` chart as a signed OCI artifact.
ADR-0018 makes the order matter: the CLI is linked with the digest of the
kaio-server image, so the image must exist before the CLI is built.
Several questions are open:

1. **Builder.** The options are goreleaser alone, a Makefile alone, or
   goreleaser for the CLI with the image and chart built in plain steps.
   goreleaser (MIT) handles cross-builds, archives, checksums, SBOM hooks
   and changelogs well. It cannot express "link the CLI with the digest of
   an image built from the same commit" in one run.
2. **Signing and provenance.** cosign keyless signing uses the workflow's
   OIDC identity, so there are no long-lived keys. For SLSA provenance, the
   options are slsa-github-generator's reusable workflows or GitHub artifact
   attestations (`actions/attest-build-provenance`). Both are SLSA v1
   provenance signed through Sigstore. The attestations are a single
   first-party action, and both `gh attestation verify` and cosign can check
   them.
3. **Tool supply chain.** Third-party setup actions run with the release
   job's write token. `go install module@version` is checked against
   `sum.golang.org`, and the Makefile already installs golangci-lint that
   way.
4. **Testing.** Only maintainers create `v*` tags (ADR-0003), so the
   publishing path runs for the first time on the first release candidate.

## Decision
- **Trigger.** `.github/workflows/release.yml` runs on `v*` tags only.
  The workflow defaults to `permissions: contents: read`. Each job adds
  only what it needs: `packages: write`, `id-token: write`,
  `attestations: write`, and `contents: write` for the GitHub release alone.
- **Jobs, in order:**
  1. `image`: `make release-image` cross-builds `linux/amd64` and
     `linux/arm64` binaries with the release ldflags. `docker buildx`
     pushes the multi-arch image `ghcr.io/just-salad-2712/kaio:<tag>` on the
     digest-pinned distroless base. The job then:
     - signs the image with cosign (keyless);
     - attaches an SPDX SBOM from syft as a cosign attestation
       (`--type spdxjson`);
     - attests build provenance with the registry as the store.

     Output: `ghcr.io/just-salad-2712/kaio@sha256:<digest>`.
  2. `cli` (needs `image`): goreleaser builds the CLI for linux, darwin
     and windows on amd64 and arm64, with `-trimpath`, CGO off and
     `-X …/buildinfo.serverImage=<image@digest>`. It writes archives,
     `checksums.txt`, an SPDX SBOM per archive (syft) and a cosign bundle
     for `checksums.txt` (`checksums.txt.sigstore.json`). Build provenance
     is attested for every archive. The changelog is grouped by
     Conventional Commit type.
  3. `chart` (needs `image`): `charts/kaio-server` is packaged with
     version and appVersion set from the tag, and its default `image.ref`
     set to the released digest. It is pushed to
     `oci://ghcr.io/just-salad-2712/charts/kaio-server`, signed with cosign
     (keyless) and given a provenance attestation.
  4. `verify` (needs all three): runs the commands of
     `docs/user/verify.md` against the published artifacts. A release whose
     own documented verification fails is marked failed.
- **Identity.** Signatures are checked against the certificate identity
  `https://github.com/just-salad-2712/kaio/.github/workflows/release.yml@refs/tags/<tag>`
  and the issuer `https://token.actions.githubusercontent.com`.
- **Tools.** The Makefile installs goreleaser, cosign, syft and helm at
  pinned versions with `go install`, the same way as golangci-lint. The
  only actions used are first-party (`actions/checkout`, `actions/setup-go`,
  `actions/attest-build-provenance`), pinned by SHA. Docker buildx is the
  runner's own.
- **Pull requests.** CI job `release snapshot` runs `make release-snapshot`
  on every pull request. It runs:
  - goreleaser `--snapshot` with signing and publishing skipped;
  - the multi-arch image build without a push;
  - the chart package and `helm lint`;
  - the SBOM generation.

  This exercises everything except the registry, Sigstore and the GitHub
  release.

## Consequences
- An image, a CLI and a chart from the same tag always agree. The CLI
  installs exactly the image the chart defaults to.
- Release candidates (`vX.Y.Z-rc.N`) are the first full run, so publishing
  problems show up before a final tag. The release skill's hand-off
  checklist requires a green rc run.
- After the first push, a maintainer makes the GHCR packages `kaio` and
  `charts/kaio-server` public. This is a one-time step.
- Verification needs cosign ≥ 2.4 (bundle format) or the `gh` CLI. Both
  are documented.
- The release workflow cannot be tested end to end before a tag exists.
  The snapshot job and the verify job bound that risk.
