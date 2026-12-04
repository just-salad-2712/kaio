# Specs

Every non-trivial KAIO feature is specified here **before** it is built.

| # | Spec | Status |
|---|------|--------|
| 000 | [Vision & scope](000-vision.md) | accepted |
| 001 | [MVP scope & acceptance criteria](001-mvp-scope.md) | accepted |
| 002 | [Personas & use cases](002-personas-and-use-cases.md) | accepted |
| 010 | `kaio.yaml` config schema | planned |
| 020 | Addon interface & plugin model | planned |
| 030 | MCP server (read-only) | planned |

## Rules
- Copy [`_template.md`](_template.md) → `NNN-short-title.md`.
- Numbering: `0xx` product/scope, `1xx` config & API, `2xx` addons & plugins, `3xx` MCP, `4xx` security & supply chain.
- Status: `draft → review → accepted → implemented` (or `rejected`).
- Acceptance Criteria must be testable — they become test cases.
