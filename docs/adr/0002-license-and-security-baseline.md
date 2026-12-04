# ADR-0002: Apache-2.0 license and security baseline

- **Status:** accepted
- **Date:** 2026-12-04

## Context
KAIO is a public open-source project in the Kubernetes ecosystem, built by
engineers who work on private, regulated infrastructure. Accidental leakage of
employer/environment data is a primary risk.

## Decision
1. **License:** Apache-2.0 (patent grant; standard across CNCF projects).
   Contributions via DCO sign-off, no CLA.
2. **Leak prevention, layered:**
   - `.gitignore` for credentials, kubeconfigs, state files, local values.
   - pre-commit: gitleaks + private-key detection + local `.kaio-denylist`.
   - CI: gitleaks over full history on every PR/push.
   - GitHub: secret scanning + push protection, branch protection on `main`.
   - Human/AI rules in `CONTRIBUTING.md` and `CLAUDE.md`.
3. **Supply chain:** least-privilege workflow tokens, OpenSSF Scorecard,
   dependency review with license denylist, signed releases + SBOM (later).

## Consequences
Some friction for contributors (hooks, sign-off). Accepted: one leaked
credential costs far more.
