# Repository rulesets

Source of truth for branch/tag protection (see ADR-0003).
GitHub does not apply these automatically — a maintainer imports them:

**Settings → Rules → Rulesets → New ruleset ▾ → Import a ruleset** → pick the JSON file.

| File | Protects |
|---|---|
| `branches-main-and-release.json` | `main` + `release-*`: PR required, squash only, threads resolved, required checks, no force-push/delete |
| `tags-release.json` | `v*` tags: cannot be updated or deleted |

When changing protection, update the JSON here in the same PR as the
settings change so the repo stays the source of truth.
