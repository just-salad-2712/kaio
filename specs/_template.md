---
spec: NNN
title: <Title>
status: draft            # draft | review | accepted | implemented | rejected
authors: ["@handle"]
created: YYYY-MM-DD
related: []              # other specs / ADRs
personas: []             # P1..P5 (spec 002)
use_cases: []            # UC IDs (spec 002)
---

# <Title>

## 1. Problem
What hurts today, and for whom?

## 2. Goals
-

## 3. Non-goals
-

## 4. Proposal
User-facing behavior first (CLI, config, MCP tools), then design.

## 5. Security considerations
<!-- Adds a network listener, credential or trust boundary? Add spec-400 to
     `related` and a row to its threat table. Otherwise add
     `security_surface: none` to the front matter (internal/doclint). -->
- What data does this touch? Can it expose Secrets or environment details?
- RBAC permissions required (minimum)?
- MCP exposure: read-only or write? Audit log fields?

## 6. Acceptance Criteria
Testable statements. Each maps to ≥1 test.
- [ ] AC1: Given …, when …, then …
- [ ] AC2:

## 7. Alternatives considered

## 8. Open questions
