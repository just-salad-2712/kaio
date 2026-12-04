# ADR-0004: Go first; Rust only with profiling evidence

- **Status:** accepted
- **Date:** 2026-12-04

## Context
KAIO is mostly I/O-bound: Kubernetes API calls, chart/OCI pulls, waiting for
rollouts. Rust was proposed for future performance hot spots. Mixing
languages raises build, cross-compilation, audit, and supply-chain cost —
significant for a tool targeting regulated environments.

## Decision
1. KAIO is written in **Go**.
2. Rust (or any second language) may be introduced only when:
   - a benchmark/profile in the PR shows a **CPU- or memory-bound** hot path
     (e.g. rendering/diffing very large manifest sets), and
   - an optimized Go implementation has been tried and is insufficient.
3. When introduced, non-Go components run as a **separate process** behind a
   gRPC contract (same mechanism as external plugins) — **no cgo/FFI**.
   The Go implementation stays as fallback.
4. Every new language requires its own SBOM, signing, and CI scanning before merge.

## Consequences
- One toolchain, simple static binaries, easy cross-compilation.
- Performance work is evidence-driven; the gRPC boundary keeps Rust optional.
