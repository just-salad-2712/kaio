# CLAUDE.md — AI agent harness for KAIO

Rules for AI coding agents (Claude Code, etc.) working in this repo.
`AGENTS.md` points here. These rules override convenience.

## 1. Spec-driven — no vibe coding

- **No code without a merged spec.** If a task has no spec in `specs/`, write
  the spec (from `specs/_template.md`) and stop for review.
- Implementation must satisfy the spec's *Acceptance Criteria*; each AC maps
  to at least one test. If the spec is wrong or incomplete, propose a spec
  change — do not silently diverge.
- Architectural decisions → new ADR in `docs/adr/` (`NNNN-title.md`).
- Spec status flow: `draft → review → accepted → implemented` (or `rejected`).

## 2. Security guardrails (hard rules)

This is a **public** repo. Treat every byte you write as published.

- **Never** write real credentials, tokens, kubeconfigs, certs, or keys —
  not even "temporarily" or in tests. Use obviously fake values
  (`FAKE-TOKEN-DO-NOT-USE`) and test fixtures under `testdata/`.
- **Never** include real environment identifiers: company names, internal
  domains, cluster names, IPs, registry URLs, cloud account/subscription IDs.
  Use `example.com`, `registry.example.com`, `demo-cluster`, RFC 5737 IPs.
- **Never** paste output from a real cluster (logs, `kubectl get`, Helm values).
- **Never** disable, skip, or weaken security checks (`--no-verify`,
  gitleaks allowlists, `// nolint:gosec` without justification).
- If you discover a secret in the repo or history: stop, tell the maintainer,
  do not try to "clean it up" yourself.

### Product security invariants (enforced in code review)
- KAIO must never read or return `Secret` `.data` / `.stringData` via CLI
  output, logs, or MCP responses. Redact by default.
- MCP server: read-only by default; write tools require `--allow-write` +
  an approved `plan_id`. Every tool call is audit-logged.
- Least-privilege RBAC: ship separate ClusterRoles for read-only vs apply.
- Supply chain: pin images by digest, verify chart/addon-pack signatures (cosign).
- CI: GitHub Actions are pinned to full commit SHAs with a `# vX.Y.Z` comment;
  workflows default to `permissions: contents: read`. Never use tags or branches.

## 3. Workflow

Trunk-based with release branches — see `docs/adr/0003-sdlc-and-branching-model.md`.

- Branch from `main`: `spec/`, `feat/`, `fix/`, `docs/`, `chore/`, `ci/` + `<slug>`.
  Keep branches short-lived; one spec or concern per PR.
- Never push to `main` or `release-*`; never create, move, or delete `v*` tags
  (maintainers only).
- Fixes land in `main` first; backports are cherry-picks (`git cherry-pick -x`)
  in a PR against `release-X.Y`.
- Squash merge only; the PR title must be a Conventional Commit
  (it becomes the changelog entry). Breaking changes: `feat!:` / `BREAKING CHANGE:`.
- Commits: Conventional Commits + DCO sign-off (`git commit -s`).
- Run before every commit: `pre-commit run --all-files`.
- Once code exists: `make lint test` must pass.

## 4. Go conventions (once code lands)

- Go module: `github.com/<owner>/kaio`; layout: `cmd/`, `internal/`, `pkg/` (public API only), `api/v1alpha1/`.
- Libraries: cobra, Helm SDK, controller-runtime, `modelcontextprotocol/go-sdk`.
- Errors wrapped with context; no panics in library code.
- Table-driven unit tests; e2e on kind/k3d under `test/e2e/`.
- New dependencies need justification in the PR (license must be
  Apache-2.0-compatible; no GPL/AGPL).

## 5. Repo skills

Use the skills in `.claude/skills/`: `write-spec`, `write-adr`, `new-addon`, `release`.

## 6. When unsure

Ask in the PR/issue instead of guessing. A smaller correct change beats a
larger speculative one.
