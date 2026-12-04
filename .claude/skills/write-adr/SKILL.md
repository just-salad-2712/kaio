---
name: write-adr
description: Record an architecture or process decision as an ADR in docs/adr/. Use when a choice affects structure, dependencies, languages, storage, security model, or workflow, or when asked to "decide" or "record a decision".
---

# Write a KAIO ADR

1. List `docs/adr/` and use the next number: `NNNN-kebab-title.md`.
2. Format:
   ```
   # ADR-NNNN: <Decision as a statement>
   - **Status:** proposed | accepted | superseded by ADR-XXXX
   - **Date:** YYYY-MM-DD
   ## Context      — forces and constraints, options considered
   ## Decision     — what we do, concretely (rules, interfaces, tables)
   ## Consequences — trade-offs accepted, follow-ups
   ```
3. Accepted ADRs are immutable. To change one, write a new ADR and mark the old one `superseded by ADR-XXXX` (the only allowed edit).
4. Reference the ADR from affected specs (`related:`), `CLAUDE.md`, or `CONTRIBUTING.md` if it changes rules.
5. Ship it in the same PR as the spec it supports, or alone as `docs: ADR-NNNN <title>`.
