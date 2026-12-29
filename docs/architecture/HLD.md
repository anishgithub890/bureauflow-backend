# High-Level Design: Backend

Status: approved 2026-12-29. Source of requirements: [master specification](../../BureauFlow_v2_Master_Specification.md).
Details: [LLD](LLD.md) · [Database](DATABASE_DESIGN.md) · [API](../../api/openapi.yaml) · [Threats](../security/THREAT_MODEL.md) · [Decisions](../adr/README.md)

## 1. Shape

One Go module builds two programs, `api` and `worker`. PostgreSQL is the only source of truth.

```mermaid
flowchart LR
  Client[BFF / API client] -->|access token| API[api: Chi]
  Client --> KC[Keycloak]
  API -->|signing keys| KC
  API -->|role bf_app| PG[(PostgreSQL)]
  API -.rate limits only.-> Redis[(Redis)]
  Worker[worker] -->|role bf_worker| PG
  Worker --> SMTP[SMTP / Mailpit]
  Client -->|signed URLs| Files[(File storage)]
  Worker --> Files
  Worker --> Scanner[ClamAV]
  API & Worker --> OTel[Telemetry]
```

Files go directly between the browser and object storage, with short-lived URLs that the API signs. The worker checks each file with ClamAV before it can be downloaded ([ADR 0017](../adr/0017-file-storage-and-scanning.md)).

## 2. Request path

1. Middleware: request ID, recovery, timeout, body limit, rate limit.
2. Token check: signature, issuer, audience, expiry, token type.
3. Handler decodes and validates the generated DTO. It holds no business logic.
4. The use case opens one tenant transaction, which sets the tenant and user for row-level security.
5. Inside it: load membership and permissions, lock rows in the fixed order, apply domain rules, write state, ledger, audit and outbox.
6. Commit, then map the result or typed error to a response.

Authorization runs inside the transaction, so a membership revoked a moment earlier takes effect immediately.

## 3. Modules

Code lives in `internal/<module>`. A module may use only the public interface of the modules listed for it. Only the owner of a table writes it. Reads may join a few tables of other modules where a separate call would be slower or could race: `users`, `roles`, `memberships` and project assignments anywhere, the requisition and order header in the approval inbox, and, for quotations and orders, the requisition, quotation, supplier and organization rows they are built from. Receipts, invoices and payments join the order, requisition and supplier they belong to. Notifications read the names, numbers and people of the document an event is about.

| Module | Owns | May call |
|---|---|---|
| identity | users, token verification | – |
| organization | organizations, memberships, invitations | identity, authorization |
| authorization | roles, permissions, scopes, separation of duties | – |
| project | projects, sites, members, cost categories | – |
| budget | budgets, adjustments, ledger | project |
| workflow | policies, instances, tasks, decisions | project |
| requisition | requisitions, lines | project, budget, workflow |
| supplier | suppliers | – |
| quotation | quotations, selections | requisition, supplier, budget |
| purchaseorder | POs, lines and their counters | requisition, quotation, supplier, budget, workflow |
| receiving | goods receipts, allocated quantities | purchaseorder |
| invoice | invoices, matches, allocations | purchaseorder, receiving, supplier, budget |
| payment | payment records | invoice, purchaseorder |
| notification | notifications, email deliveries | consumes events only |
| activity | comments; reads the timeline from the audit log | requisition, purchaseorder, invoice |
| attachment | attachments and the queue of files to check | requisition, purchaseorder, receiving, invoice |
| audit | audit log | – |
| operations | nothing; measures queues, checks totals, replays events | audit; read-only SQL across modules |
| reporting | nothing | read-only SQL across modules |

All modules may use `authorization`, `audit` and `platform/*`.

Some calls would point backwards and create cycles. In each, the lower module declares a small interface, and `internal/app` wires in the implementation:

| Interface, declared in | Implemented by | Purpose |
|---|---|---|
| `authorization.MembershipReader` | organization | Find the caller's active membership |
| `project.MemberChecker` | organization | Confirm that IDs are active members |
| `organization.RevocationHook` | project | Remove project assignments when a member leaves |
| `organization.TenantSeeder` | workflow | Create default approval policies for a new tenant |
| `workflow.SubjectHandler` | requisition, purchaseorder | React to an approved or rejected subject |
| `purchaseorder.SettlementChecker` | invoice | Confirm that no invoice is open before closing or cancelling |
| `receiving.MatchInvalidator` | invoice | Mark matches as out of date when accepted goods change |
| `requisition.OrderGuard`, `quotation.OrderGuard` | purchaseorder | Block cancelling or reselecting while an order exists |

Import rules are enforced in CI by a `depguard` configuration.

## 4. Inside a module

```
internal/requisition/
  handler.go       HTTP mapping
  service.go       drafts and reads; owns transactions
  lifecycle.go     submit, cancel, and the reaction to approval decisions
  lines.go         checks and calculates lines; no database
  store/           generated by sqlc from queries/requisition.sql
```

Tests live separately in `tests/`. No generic repository layer: sqlc already provides one.

From slice 3 on, services return the generated API types. A replayed request must return exactly what the client saw the first time, so the stored value and the response have to be the same thing.

## 5. Platform packages

| Package | Responsibility |
|---|---|
| config | Load and validate environment; refuse to start if anything required is missing |
| database | Pools, tenant transaction, retry on deadlock |
| http | Router, middleware, problem-details errors, keyset pagination |
| idempotency | Store and replay responses ([ADR 0009](../adr/0009-idempotency.md)) |
| outbox | Append, claim, retry, dead-letter |
| money | Fils and quantity types, rounding |
| ratelimit, telemetry | Rate limits; metrics and traces |
| storage, scanner | Object storage; ClamAV |

`idempotency` and `money` are additions to the specification's package list.

## 6. Failure behaviour

| Failure | Behaviour |
|---|---|
| PostgreSQL down | 503; readiness fails |
| Redis down | Sensitive endpoints return 503; others use an in-process limiter ([ADR 0013](../adr/0013-rate-limits-without-redis.md)) |
| Keycloak down | Cached signing keys keep existing tokens working until they expire; no new logins |
| SMTP down | Business actions unaffected; email retries |
| Worker down | Business actions unaffected; outbox backlog alert fires |
| File storage down | Uploads and downloads fail in the browser; files wait to be checked; the API is unaffected |
| Scanner down | Uploads wait in quarantine; nothing is released unscanned |
| Process killed mid-request | Transaction rolls back; client retries with the same idempotency key |

## 7. Sizing

Targets from the specification (p95 reads under 200 ms, writes under 500 ms) are the goals. The expected bottleneck is the budget row lock: writes to one budget run one at a time. Different budgets do not affect each other. The [load test](LOAD_TEST.md) confirms both: the goals were met with 500 people, and one budget handled 300 requests a second.

## 8. Deployment

One Linux server runs everything with Docker Compose. Only the proxy is reachable from outside.

```mermaid
flowchart LR
  Internet --> Caddy[Caddy: TLS, limits per address]
  Caddy --> Web[Next.js]
  Caddy --> Keycloak
  Caddy --> Files[SeaweedFS: signed URLs only]
  Web --> API
  API --> PG[(PostgreSQL)]
  API --> Redis
  Worker --> PG
  Worker --> Files
  Worker --> ClamAV
  Worker --> SMTP
  PG --> Backup[Encrypted backup, off the server]
  Files --> Backup
```

- The Go API is not published; the web app calls it on the internal network.
- Keycloak runs in production mode with its own database and its own realm, without demo users or the token command.
- CI builds and scans images. A person approves each deployment. Migrations run as a separate job after a backup.
- One server is not highly available. That is acceptable for a pilot and must be said to customers.
- Reasons and limits: [ADR 0019](../adr/0019-production-and-backups.md). Steps: [deployment runbook](../runbooks/deployment.md).
