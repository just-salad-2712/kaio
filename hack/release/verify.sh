#!/usr/bin/env bash
# Verify a published release with the commands of docs/user/verify.md
# (ADR-0020; spec 001 AC17). Needs cosign, gh (GH_TOKEN), helm, sha256sum.
# Usage: verify.sh <tag>
set -euo pipefail

tag=$1
version=${tag#v}
repo=just-salad-2712/kaio
identity="https://github.com/${repo}/.github/workflows/release.yml@refs/tags/${tag}"
issuer=https://token.actions.githubusercontent.com
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

echo "== image"
image=ghcr.io/just-salad-2712/kaio:${tag}
cosign verify "$image" --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" >/dev/null
cosign verify-attestation "$image" --type spdxjson --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" >/dev/null
gh attestation verify "oci://${image}" --repo "$repo" --signer-workflow "${repo}/.github/workflows/release.yml"

echo "== CLI archives"
gh release download "$tag" --repo "$repo" --dir "$work" --pattern 'checksums.txt*' --pattern '*_linux_amd64.tar.gz*'
cosign verify-blob "$work/checksums.txt" --bundle "$work/checksums.txt.sigstore.json" \
  --certificate-identity "$identity" --certificate-oidc-issuer "$issuer"
(cd "$work" && sha256sum --check --ignore-missing checksums.txt)
gh attestation verify "$work/kaio_${version}_linux_amd64.tar.gz" --repo "$repo" --signer-workflow "${repo}/.github/workflows/release.yml"
test -s "$work/kaio_${version}_linux_amd64.tar.gz.spdx.json"
# The CLI installs the image of its own release.
tar -xzf "$work/kaio_${version}_linux_amd64.tar.gz" -C "$work" kaio
"$work/kaio" version

echo "== chart"
chart=oci://ghcr.io/just-salad-2712/charts/kaio-server
cosign verify "ghcr.io/just-salad-2712/charts/kaio-server:${version}" --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" >/dev/null
gh attestation verify "oci://ghcr.io/just-salad-2712/charts/kaio-server:${version}" --repo "$repo" --signer-workflow "${repo}/.github/workflows/release.yml"
helm pull "$chart" --version "$version" --destination "$work"
echo "release ${tag} verified"
