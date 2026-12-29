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
  API & Worker --> OTel[Telemetry]
```

Object storage and the malware scanner join in slice 6 ([ADR 0012](../adr/0012-attachments-after-scanning.md)).

## 2. Request path

1. Middleware: request ID, recovery, timeout, body limit, rate limit.
2. Token check: signature, issuer, audience, expiry, token type.
3. Handler decodes and validates the generated DTO. It holds no business logic.
4. The use case opens one tenant transaction, which sets the tenant and user for row-level security.
5. Inside it: load membership and permissions, lock rows in the fixed order, apply domain rules, write state, ledger, audit and outbox.
6. Commit, then map the result or typed error to a response.

Authorization runs inside the transaction, so a membership revoked a moment earlier takes effect immediately.

## 3. Modules

Code lives in `internal/<module>`. A module may use only the public interface of the modules listed for it. Only the owner of a table writes it. Any module may join `users` and `roles` in its reads, because names and role keys appear almost everywhere.

| Module | Owns | May call |
|---|---|---|
| identity | users, token verification | – |
| organization | organizations, memberships, invitations | identity, authorization |
| authorization | roles, permissions, scopes, separation of duties | – |
| project | projects, sites, members, cost categories | – |
| budget | budgets, adjustments, ledger | project |
| workflow | policies, instances, tasks, decisions | authorization, project |
| requisition | requisitions, lines | project, budget, workflow |
| supplier | suppliers | – |
| quotation | quotations, selections | requisition, supplier, budget |
| purchaseorder | POs, lines | requisition, quotation, budget, workflow |
| receiving | goods receipts | purchaseorder |
| invoice | invoices, matches, allocations | purchaseorder, receiving, supplier, budget |
| payment | payment records | invoice |
| notification | notifications, deliveries | consumes events only |
| attachment | attachments, comments | authorization |
| audit | audit log | – |
| reporting | nothing | read-only SQL across modules (the one exception) |

All modules may use `authorization`, `audit` and `platform/*`.

Some calls would point backwards and create cycles. In each, the lower module declares a small interface, and `internal/app` wires in the implementation:

| Interface, declared in | Implemented by | Purpose |
|---|---|---|
| `authorization.MembershipReader` | organization | Find the caller's active membership |
| `project.MemberChecker` | organization | Confirm that IDs are active members |
| `organization.RevocationHook` | project | Remove project assignments when a member leaves |
| `organization.TenantSeeder` (slice 3) | workflow | Create default approval policies for a new tenant |
| `workflow.SubjectHandler` | requisition, purchaseorder | React to an approved or rejected subject |
| `purchaseorder.SettlementChecker` | invoice | Confirm nothing is unpaid before closing |
| `quotation.OrderGuard` | purchaseorder | Block reselection while an order exists |

Import rules are enforced in CI by a `depguard` configuration.

## 4. Inside a module

```
internal/requisition/
  domain.go        entities, state machine, rules; no database or HTTP imports
  service.go       use cases; owns transactions
  store.go         thin wrapper over sqlc queries, takes a transaction
  handler.go       HTTP mapping
  errors.go        typed errors
```

Tests live separately in `tests/requisition/`. Split files as they grow. Domain functions return new values rather than changing their inputs. No generic repository layer: sqlc already provides one.

## 5. Platform packages

| Package | Responsibility |
|---|---|
| config | Load and validate environment; refuse to start if anything required is missing |
| database | Pools, tenant transaction, retry on deadlock |
| http | Router, middleware, problem-details errors, keyset pagination |
| idempotency | Store and replay responses ([ADR 0009](../adr/0009-idempotency.md)) |
| outbox | Append, claim, retry, dead-letter |
| money | Fils and quantity types, rounding |
| cache, telemetry, storage | Rate limits; logs, metrics, traces; object storage (slice 6) |

`idempotency` and `money` are additions to the specification's package list.

## 6. Failure behaviour

| Failure | Behaviour |
|---|---|
| PostgreSQL down | 503; readiness fails |
| Redis down | Sensitive endpoints return 503; others use an in-process limiter ([ADR 0013](../adr/0013-rate-limits-without-redis.md)) |
| Keycloak down | Cached signing keys keep existing tokens working until they expire; no new logins |
| SMTP down | Business actions unaffected; email retries |
| Worker down | Business actions unaffected; outbox backlog alert fires |
| Process killed mid-request | Transaction rolls back; client retries with the same idempotency key |

## 7. Sizing

Targets from the specification (p95 reads under 200 ms, writes under 500 ms) are goals, not measurements. The expected bottleneck is the budget row lock: writes to one budget run one at a time. Different budgets do not affect each other. Slice 7 measures this with k6.
