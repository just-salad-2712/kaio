# ADR-0016: Knowledge search is an in-memory BM25 index built by KAIO

- **Status:** accepted
- **Date:** 2026-12-05

## Context
Spec 001 §4.6 names a BM25 index "(`bleve`)" for the embedded knowledge pack
and local runbooks (`--knowledge-dir`, `spec.knowledge.dirs`). ADR-0011
lists "knowledge pack and search" under *always build*. The corpus is small:
about 60 KAIO documents plus a team's own runbooks (typically tens to a few
hundred Markdown files).

Options considered:

| Option | For | Against |
|---|---|---|
| bleve (Apache-2.0) | full-text features, persistent index | large dependency tree (analysers, storage engines) for a corpus of a few hundred documents; a persistent index means files written to disk and an index directory to secure (001-AC16) |
| SQLite FTS5 | mature BM25 | cgo or a pure-Go port; also persistent |
| In-memory BM25 in KAIO | ~200 lines, no dependency, nothing written to disk, deterministic | KAIO owns ranking quality and the tokenizer |

## Decision
- `internal/knowledge` builds an **in-memory** BM25 index (Okapi BM25,
  k1 = 1.2, b = 0.75) at startup from the embedded pack and the local
  runbook directories. Nothing is written to disk: there is no index
  directory, so local runbooks cannot leak through one (001-AC16 holds
  trivially).
- Documents are split into sections (one chunk per Markdown `##` heading);
  the title and heading are indexed with the body, and the title counts twice.
- Tokenizer: Unicode letters and digits, lower-cased, with a short
  English stop-word list; dots and dashes split tokens, so rule IDs such as
  `cert-manager.certificate-expiring` match their parts.
- Ranking is deterministic: equal scores are ordered by path, then section.
- Limits for local runbooks: `.md` files only, symlinks not followed,
  at most 1,000 files and 256 KiB per file; files beyond the limits are
  skipped with a warning.
- Results carry `source` (`kaio` or `local`), the document path, the
  section, a snippet, and the pack version (the KAIO version).

## Consequences
- Spec 001 §4.6 is amended: "BM25 index (in-memory, ADR-0016)" replaces
  "(`bleve`)"; AC16 reads "never written to disk".
- Start-up cost is building the index on every `kaio` / `mcp serve` start:
  well under 100 ms for the expected corpus, measured by a benchmark.
- If corpora grow by orders of magnitude (e.g. a server indexing many
  teams' runbooks), a persistent index is a new ADR.
