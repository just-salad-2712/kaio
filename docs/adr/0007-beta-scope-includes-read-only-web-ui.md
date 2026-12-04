# ADR-0007: Beta scope includes `kaio-server` and a read-only Web UI

- **Status:** accepted (extended by ADR-0009; "read-only" clarified by ADR-0013)
- **Date:** 2026-12-04

## Context
Spec 000 placed `kaio-server` at v0.4+ and the Web UI "later". The maintainer
set the first public milestone as a **beta with a Web UI**. A Web UI requires
a long-running server, which brings authentication, TLS, HA, and a network
attack surface — earlier than planned.

## Decision
1. First public milestone: **`v0.1.0-beta.N`**, containing:
   - everything in spec 001 (CLI, 4 addons, doctor, MCP stdio, knowledge, evals);
   - `kaio-server` (spec 500): read-only REST API, MCP over streamable HTTP,
     periodic doctor scans, Web UI — all **read-only**;
   - HA basics: 2+ stateless replicas, leader election for scheduled work, PDB.
2. **Nothing in the server can change the cluster during beta.** Plan
   approval / apply through UI or MCP stays in the agent-harness spec after beta.
3. The server runs with the `kaio-reader` identity only.
4. `v0.1.0` (GA of the first minor) follows the beta once all spec 001, 500
   acceptance criteria pass and no high/critical security findings remain open.
5. Roadmap in spec 000 §5 is read with this ADR taking precedence for v0.1.

## Consequences
- Security work (authn, TLS, headers, rate limits) moves into the first release.
- Keeping the server read-only bounds the blast radius of any server compromise
  to information disclosure, which redaction and RBAC further limit.
- Beta exit criteria are explicit and testable.
