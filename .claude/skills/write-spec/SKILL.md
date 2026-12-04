---
name: write-spec
description: Write or revise a KAIO feature spec in specs/. Use before any non-trivial feature, when asked to "spec", "propose", or "define" something, or when code is requested but no accepted spec exists.
---

# Write a KAIO spec

1. Check `specs/README.md` for an existing spec on the topic. If one exists, revise it instead of creating a new one.
2. Pick the number by range: `0xx` product/scope, `1xx` config & API, `2xx` addons & plugins, `3xx` MCP, `4xx` security & supply chain, `5xx` server & UI. Use the next free number in that range.
3. Copy `specs/_template.md` → `specs/NNN-short-title.md`. Set `status: draft`, today's date, and `related` ADRs/specs.
4. Fill every section. Requirements:
   - **Problem** states who is hurt and how, without naming a solution.
   - **Non-goals** are explicit; push scope creep there.
   - **Security considerations** answer: Secret exposure? minimum RBAC? MCP read vs write? audit fields? air-gap impact?
   - **Acceptance Criteria** are Given/When/Then, each testable by one automated test. No "should be fast/easy".
   - Examples use only `example.com`, `registry.example.com`, `demo-cluster`, RFC 5737 IPs.
5. Add the row to `specs/README.md`.
6. Branch `spec/<slug>`, commit `spec: <summary>` with `git commit -s`, open a PR. **No code in spec PRs.**
7. Stop and ask for review. Do not implement until status is `accepted` and merged.
