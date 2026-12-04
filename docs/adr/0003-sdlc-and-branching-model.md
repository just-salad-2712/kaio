# ADR-0003: SDLC and branching model — trunk-based with release branches

- **Status:** accepted
- **Date:** 2026-12-04

## Context
KAIO needs a predictable, contributor-friendly flow that keeps `main`
releasable, supports patching older releases, and fits the spec-driven
process (ADR-0001). Options considered: GitHub Flow (main only), GitFlow
(`develop` + `release` + `hotfix`), and trunk-based with release branches
(used by Kubernetes, Helm, Argo CD).

## Decision
**Trunk-based development with release branches.**

```
main ──●──●──●──●──●──●──●──▶      trunk, always releasable
        \      \       \
   spec/x  feat/y  fix/z            short-lived branches → PR → main
                 \
       release-0.1 ──●──●──▶        cut at feature freeze; cherry-picked fixes only
                     │   │
                v0.1.0  v0.1.1      signed tags → release pipeline
```

### Branches
| Branch | Purpose | Lifetime | Merges into |
|---|---|---|---|
| `main` | Trunk. Always builds, tests pass, releasable | permanent | — |
| `spec/<slug>` | Spec PRs (no code) | days | `main` |
| `feat/<slug>` | Features implementing an accepted spec | ≤ 1 week | `main` |
| `fix/<slug>` | Bug fixes | days | `main` |
| `docs/<slug>`, `chore/<slug>`, `ci/<slug>` | Docs, maintenance, CI | days | `main` |
| `release-X.Y` | Stabilization + patches for minor X.Y | until EOL | — (never merged back) |

No `develop` branch: long-lived integration branches drift and cause merge pain.
Unfinished work lands behind feature flags or stays in its PR.

### SDLC
1. **Propose** — Issue via *Spec proposal* template.
2. **Specify** — `spec/<slug>` PR adds `specs/NNN-*.md`; merged when status is `accepted`.
3. **Build** — `feat/<slug>` PR references the spec; tests map to Acceptance Criteria.
   CI: lint, unit tests, secret scan, dependency review (required).
4. **Release**
   - Cut `release-X.Y` from `main` at feature freeze.
   - Release candidates: `vX.Y.0-rc.N` on the release branch; e2e on kind.
   - Final: signed tag `vX.Y.Z` → pipeline builds binaries/images, cosign
     signatures, SBOM, and changelog (from Conventional Commits).
5. **Patch** — fix lands in `main` first, then is cherry-picked
   (`git cherry-pick -x`) to `release-X.Y` via PR; tag `vX.Y.(Z+1)`.
   Exception: a fix only relevant to the release branch goes there directly via PR.
6. **Support** — latest minor gets fixes; security fixes for the previous
   minor once 1.0 ships. Pre-1.0: latest release only.

### Versioning
- SemVer. During `0.x`, minor bumps may break; breaking changes are flagged
  `feat!:` / `BREAKING CHANGE:` and called out in the changelog.
- Config API follows Kubernetes conventions: `v1alpha1 → v1beta1 → v1`.

### Merge policy
- Squash merge only; PR title must be a Conventional Commit.
- Head branches auto-deleted after merge.
- Required checks must pass; conversations resolved before merge.

### Protection (GitHub rulesets, see `.github/rulesets/`)
- `main`, `release-*`: PR required, required status checks, no force-push, no deletion.
- Tags `v*`: only maintainers create; no update or deletion.

## Consequences
- `main` must stay green; broken builds are fixed or reverted immediately.
- Cherry-picks add small overhead per patch but keep history clear.
- Release branches let users stay on a stable minor while `main` moves fast.
