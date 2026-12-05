# ADR-0015: Vendor and embed upstream charts that are not published in a Helm repository

- **Status:** accepted
- **Date:** 2026-12-05

## Context
Spec 230 installs `local-path-provisioner` for self-hosted dev clusters. Upstream
(rancher/local-path-provisioner, Apache-2.0) keeps its Helm chart only in Git
(`deploy/chart/local-path-provisioner`). It does not publish the chart to any
Helm repository or OCI registry. The engine fetches charts over `https://`
index repositories or `oci://` registries and verifies them against a
compat-matrix digest (spec 200 §4.6).

Options considered:
1. **A third-party repository that republishes the chart.** One exists, but it
   has no license file, and KAIO would depend on an unaffiliated maintainer.
   Rejected (ADR-0011: integrate maintained upstream projects; ADR-0014: known
   licenses only).
2. **Fetch the chart from Git at install time.** This adds a Git client and a
   new artifact type to the engine. It breaks the air-gap story: a chart mirror
   is OCI only. Rejected.
3. **KAIO publishes its own OCI copy.** That needs release infrastructure (M10)
   and a registry KAIO must keep alive. It also hides the vendored source from
   code review. Deferred: possible later, not needed for beta.
4. **Vendor the chart source and embed it in the binary.** Reviewable in pull
   requests, air-gap safe, no network fetch.

## Decision
- Upstream charts that are not published in a Helm repository are vendored
  unmodified under `third_party/charts/<name>-<version>/`.
  - Each directory keeps the upstream `LICENSE` and a `PROVENANCE` file with the
    source repository, tag and commit.
  - Only Apache-2.0-compatible licenses are allowed (ADR-0014 §2 applies to the
    deployed component as usual).
- The binary embeds them (`go:embed`). The compat matrix references one as
  `repo: embedded://<name>-<version>`. Its `digest` is the sha256 of a
  deterministic `.tgz`: entries sorted by path, zero modification times,
  fixed modes, no owner names.
  - The fetcher packs the embedded directory the same way and verifies the
    digest before use (`E_ARTIFACT_DIGEST` on mismatch), like any other chart.
- `hack/vendor-chart` downloads a chart directory at a tag, writes `PROVENANCE`,
  and prints the digest for the matrix. Updating a vendored chart is a normal
  dependency PR: the diff is the upstream change.
- Embedded charts need no chart mirror. `registry.chartMirror` does not apply to
  them, and `kaio mirror list` shows them with target `embedded`. Their images
  are pinned and mirrored like all others.
- KAIO never patches a vendored chart. Configuration goes through values. If
  upstream behaviour must change, the fix goes upstream or the integration
  waits.

## Consequences
- Binary size grows by the vendored chart (tens of KiB for local-path).
- KAIO maintainers must watch vendored charts for upstream releases and
  security fixes. They are listed in the compat matrix like any other chart.
  `verify-matrix` re-packs them, so drift between the source and the digest
  fails CI.
- If upstream starts publishing a Helm repository, the matrix entry switches to
  it in a normal PR and the vendored copy is deleted.
