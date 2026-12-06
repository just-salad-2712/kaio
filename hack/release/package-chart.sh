#!/usr/bin/env bash
# Package charts/kaio-server for release (ADR-0020): version and appVersion
# from the tag, default image.ref set to the released image digest.
# Usage: package-chart.sh <version without v> <image@sha256:...> <out dir>
set -euo pipefail

version=$1 image=$2 out=$3
helm=${HELM:-helm}

if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "package-chart: version $version is not semver" >&2
  exit 1
fi
if [[ ! $image =~ ^[a-z0-9./-]+(:[0-9]+)?/[a-z0-9./_-]+@sha256:[0-9a-f]{64}$ ]]; then
  echo "package-chart: image $image is not a reference by digest" >&2
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp -R charts/kaio-server "$work/kaio-server"

# The values file has exactly one top-level image: block with one ref: "".
awk -v ref="$image" '
  /^image:/ { in_image = 1; print; next }
  /^[^ #]/  { in_image = 0 }
  in_image && /^  ref: ""$/ { print "  ref: \"" ref "\""; done++; next }
  { print }
  END { if (done != 1) exit 1 }
' charts/kaio-server/values.yaml > "$work/kaio-server/values.yaml"

# Lint with a minimal config: the chart refuses to render without one.
"$helm" lint --strict "$work/kaio-server" --set-string config='apiVersion: kaio.io/v1alpha1'
mkdir -p "$out"
"$helm" package "$work/kaio-server" --version "$version" --app-version "$version" --destination "$out"
