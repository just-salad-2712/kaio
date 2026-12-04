# Contributing to KAIO

## Workflow: spec → review → code

1. **Spec first.** Non-trivial changes start as a spec PR in `specs/` using
   [`specs/_template.md`](specs/_template.md). Spec PRs contain no code.
2. **Decisions → ADR.** Architectural choices get an ADR in `docs/adr/`.
3. **Implementation PR** links to the merged spec, and its tests map to the
   spec's *Acceptance Criteria*.
4. Bug fixes and docs can skip the spec step.

## Branching & releases

Trunk-based with release branches ([ADR-0003](docs/adr/0003-sdlc-and-branching-model.md)):

| Branch | Use |
|---|---|
| `main` | Trunk — always releasable |
| `spec/*`, `feat/*`, `fix/*`, `docs/*`, `chore/*`, `ci/*` | Short-lived work branches → PR to `main` |
| `release-X.Y` | Stabilization & patches; receives cherry-picks only |

- Fix in `main` first, then backport: `git cherry-pick -x <sha>` → PR to `release-X.Y`.
- Releases are signed tags `vX.Y.Z` (RCs: `vX.Y.0-rc.N`), created by maintainers.
- Squash merge only — make the PR title a good Conventional Commit.

## Commit requirements

- **DCO sign-off** on every commit: `git commit -s` ([developercertificate.org](https://developercertificate.org/)).
- [Conventional Commits](https://www.conventionalcommits.org/): `feat:`, `fix:`, `docs:`, `spec:`, `chore:`...
- No direct pushes to `main`; all changes go through PRs.

## Local setup

```bash
pip install pre-commit && pre-commit install
pre-commit run --all-files
```

The pre-commit hooks run secret scanning (gitleaks) and a local denylist
check — see [Leak prevention](#leak-prevention).

### Go

Requires Go ≥ 1.26; the exact toolchain is pinned in `go.mod` and fetched
automatically (`GOTOOLCHAIN=auto`). Never disable checksum verification.

```bash
make help     # list targets
make check    # tidy-check + vet + lint + test (what CI runs)
make vuln     # govulncheck
make build    # bin/kaio
```

## Leak prevention

KAIO is a public repo built by people who work on private infrastructure.
**Never commit anything from a real environment:**

- ❌ kubeconfigs, tokens, certs/keys, `.env`, Terraform state
- ❌ real cluster names, internal hostnames/domains, IPs, registry URLs, account IDs
- ❌ logs, `kubectl` output, or Helm values copied from a real cluster
- ✅ use `example.com`, `registry.example.com`, `10.0.0.0/8` docs ranges, `demo-cluster`

Put your own employer/internal identifiers in `.kaio-denylist` (git-ignored,
one regex per line). The pre-commit hook blocks any staged change matching it.

## Code of Conduct

See [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
