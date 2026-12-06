# Verifying a KAIO release

Every release (ADR-0020) is built by `.github/workflows/release.yml` from
a `v*` tag and signed **keyless** with that workflow's identity. Check
any artifact before you use it. The release workflow runs these same
commands (`hack/release/verify.sh`) and fails if they fail.

You need cosign ≥ 2.4 and, for provenance, the `gh` CLI. Set:

```sh
TAG=v0.1.0-beta.1            # the release you downloaded
VERSION=${TAG#v}
IDENTITY="https://github.com/just-salad-2712/kaio/.github/workflows/release.yml@refs/tags/${TAG}"
ISSUER=https://token.actions.githubusercontent.com
```

## CLI archives

`checksums.txt` lists every archive and its SPDX SBOM
(`<archive>.spdx.json`); its Sigstore bundle signs it.

```sh
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER"
sha256sum --check --ignore-missing checksums.txt
# SLSA provenance of the archive you use:
gh attestation verify "kaio_${VERSION}_linux_amd64.tar.gz" --repo just-salad-2712/kaio \
  --signer-workflow just-salad-2712/kaio/.github/workflows/release.yml
```

`kaio version` prints the kaio-server image the CLI installs; it is the
image below, by digest.

## kaio-server image

```sh
IMAGE=ghcr.io/just-salad-2712/kaio:${TAG}
cosign verify "$IMAGE" --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER"
# SPDX SBOM, attached as a signed attestation:
cosign verify-attestation "$IMAGE" --type spdxjson \
  --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER"
# SLSA provenance:
gh attestation verify "oci://${IMAGE}" --repo just-salad-2712/kaio \
  --signer-workflow just-salad-2712/kaio/.github/workflows/release.yml
```

In a cluster, deploy the image by digest (`kaio apply` and the chart
refuse tags) and enforce the same identity with an admission policy, for
example a Kyverno `verifyImages` rule.

## kaio-server chart

```sh
CHART=ghcr.io/just-salad-2712/charts/kaio-server:${VERSION}
cosign verify "$CHART" --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER"
gh attestation verify "oci://${CHART}" --repo just-salad-2712/kaio \
  --signer-workflow just-salad-2712/kaio/.github/workflows/release.yml
helm install kaio-server oci://ghcr.io/just-salad-2712/charts/kaio-server \
  --version "$VERSION" --namespace kaio-system --create-namespace \
  --set-file config=kaio.yaml
```

The chart's default `image.ref` is the release's image by digest.

## Offline

`cosign verify-blob` with `--bundle` checks the archive signature against
the bundled transparency-log entry without network access beyond the
Sigstore trusted root (`cosign initialize` once, or `--trusted-root`).
