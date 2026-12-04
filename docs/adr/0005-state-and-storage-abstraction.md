# ADR-0005: State model and pluggable storage backends

- **Status:** accepted
- **Date:** 2026-12-04

## Context
KAIO starts as a CLI, but will grow a server (`kaio-server`: Web UI, MCP over
HTTP, controllers) that must be highly available and recoverable (HA/DR).
Future features (history, analytics, multi-cluster inventory, Web UI search)
may need a database such as SQL, NoSQL, or an external etcd. Running a
database by default would add operational burden and a new failure domain.

## Decision

### 1. Separate state by kind
| State | Where | Why |
|---|---|---|
| **Desired state** (`kaio.yaml`, addon config) | **Git** — never a DB | Reviewable, versioned, DR = re-apply |
| **Runtime state** (plans, approvals, addon status, locks) | `Store` interface | Pluggable backend |
| **Audit log** | `AuditSink` interface (append-only) | stdout/file, Loki, SIEM, SQL |
| **Secrets** | Never stored by KAIO | Referenced via Vault / External Secrets |

### 2. Storage behind interfaces
All persistence goes through Go interfaces in `pkg/store`; core code never
imports a database driver directly.

```go
type Store interface {
    Get(ctx context.Context, key Key) (*Object, error)
    List(ctx context.Context, prefix Key, opts ListOptions) ([]Object, error)
    // Create/Update use optimistic concurrency (Object.Version).
    Create(ctx context.Context, obj *Object) error
    Update(ctx context.Context, obj *Object) error
    Delete(ctx context.Context, key Key, version string) error
    Watch(ctx context.Context, prefix Key) (<-chan Event, error)
}

type AuditSink interface {
    Write(ctx context.Context, e AuditEvent) error // append-only
}
```

Backends register via a driver registry (like `database/sql`):

| Backend | Phase | Use |
|---|---|---|
| `memory` | MVP | tests, single-run CLI |
| `kubernetes` (CRDs → etcd of the cluster) | MVP, **default** | HA/DR follow the control plane; no extra DB |
| `postgres` | later | Web UI history/search, large fleets |
| `etcd` (external) | later | non-Kubernetes-hosted server |
| others (NoSQL, ...) | via plugin | must pass the shared conformance suite |

### 3. Rules for any backend
- Must pass `pkg/store/conformance` tests (CRUD, optimistic concurrency, watch).
- TLS required; credentials come from Vault/External Secrets, never config files.
- Versioned schema migrations, forward-only, run explicitly (`kaio-server migrate`).
- Backend choice is configuration (`store.backend: kubernetes|postgres|...`),
  not a build flag.

### 4. HA/DR consequences
- `kaio-server` is **stateless**; replicas use Kubernetes leader election.
- DR baseline: new cluster + Git + `kaio apply` reconstructs the platform.
  Addon data (PVs) is covered by Velero integration (future spec).
- External backends bring their own HA/DR; KAIO documents requirements but
  does not operate them.

### Note: databases as *addons*
KAIO may also *manage* databases for users (e.g. a Postgres operator) as
regular addons. That is unrelated to KAIO's own storage.

## Consequences
- MVP ships with zero extra infrastructure.
- Adding a database later is a new backend + conformance run, not a refactor.
- Slight upfront cost of an interface layer — kept minimal (YAGNI on
  transactions/queries until a spec needs them).
