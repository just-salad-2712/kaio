---
name: release
description: Prepare a KAIO release — cut a release-X.Y branch, release candidates, patch backports, changelog. Use when asked to release, cut a branch, backport, or prepare a tag. Maintainers create tags; this skill prepares everything up to that point.
---

# Release KAIO (ADR-0003)

Agents never create, move, or delete `v*` tags — prepare and hand off to a maintainer.

## Minor release (vX.Y.0)
1. Confirm `main` is green and all specs targeted for X.Y are `implemented`.
2. Draft release notes from Conventional Commits since the last tag; flag every `feat!` / `BREAKING CHANGE`.
3. Ask the maintainer to create `release-X.Y` from `main` and tag `vX.Y.0-rc.1` on it.
4. Verify the RC pipeline (ADR-0020): the `release` workflow's `verify` job is green (it runs `docs/user/verify.md`: cosign signatures, SBOMs, provenance for archives, image and chart); e2e on kind is green on the tagged commit. After the first release, ask the maintainer to make the GHCR packages `kaio` and `charts/kaio-server` public.
5. Fixes found during RC: PR to `main` first, then backport (below); next `rc.N`.
6. Hand off: maintainer tags `vX.Y.0` (signed).

## Patch release (vX.Y.Z+1)
1. Fix merged in `main`.
2. Branch `fix/<slug>-X.Y` from `release-X.Y`, `git cherry-pick -x <sha>`, resolve conflicts, PR to `release-X.Y`.
3. After merge, draft patch notes; maintainer tags `vX.Y.(Z+1)`.

## Checks before hand-off
- Threat model (spec 400 AC3): `make threat-check` passes (every acceptance criterion the threat table cites is ticked, and CI is green on the commit); zero open high/critical advisories.
- No unreleased spec marked `implemented` without code on the release branch.
- CHANGELOG entry present; upgrade notes for breaking changes.
- Security fixes: coordinate disclosure via GitHub Security Advisory before tagging.
