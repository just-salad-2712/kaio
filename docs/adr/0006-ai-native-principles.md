# ADR-0006: AI-native principles — no embedded LLM, AI through MCP

- **Status:** accepted
- **Date:** 2026-12-04

## Context
KAIO targets DevOps/DevSecOps teams who increasingly operate clusters through
AI assistants and agents. Embedding an LLM in KAIO would require API keys,
send cluster data to third parties, lock users to a vendor, and be blocked in
regulated or air-gapped environments. At the same time, agents acting on
clusters need context they lack today and guardrails that do not exist.

## Decision
1. **No embedded LLM.** KAIO never calls an LLM and never stores model API keys.
   Generation happens in the user's MCP client (Claude, Copilot, internal agents).
2. **KAIO provides retrieval and tools, not answers.** It is the "R" in RAG:
   deterministic, versioned knowledge (doctor rule docs, runbooks, compat
   matrix, live cluster context) exposed via MCP tools/resources.
   - MVP: keyword/BM25 search over a knowledge pack embedded in the binary,
     plus user-supplied local runbooks. Works air-gapped.
   - Later: optional vector search behind `Embedder` and `VectorStore`
     interfaces (pluggable, same pattern as ADR-0005). Off by default.
3. **Machine-readable first.** Every command supports `-o json` with a
   versioned schema. Findings carry `id`, `severity`, `evidence`, `remediation`.
4. **Cluster data is untrusted.** Content originating from the cluster
   (annotations, events, logs, CR fields) returned to an agent is labelled
   untrusted and redacted (Secrets, tokens). Tool descriptions never
   interpolate cluster data.
5. **KAIO is the agent harness.** Agent access is tiered (`read` → `plan` →
   `apply`), each tier a separate ServiceAccount/RBAC. Writes follow
   plan → approve → apply with plan hashes, policy gate (dry-run + admission
   policy), blast-radius limits, and a kill switch. Every call is audit-logged
   with agent identity. MVP ships the `read` tier only.
6. **Evaluated, not assumed.** An eval harness of broken-cluster scenarios on
   kind verifies that `doctor` + MCP give enough evidence for a correct
   diagnosis. It runs in CI as e2e tests.

## Consequences
- Works with any model, including on-prem; nothing leaves the cluster unless
  the user's client sends it.
- KAIO's quality bar is evidence and knowledge quality — measurable via evals.
- Some features (natural-language summaries) are left to clients by design.
