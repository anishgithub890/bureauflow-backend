# Architecture Decision Records

All were accepted by the owner on 2026-12-29.

| ADR | Decision |
|---|---|
| [0001](0001-modular-monolith.md) | Modular monolith with two programs |
| [0002](0002-backend-first.md) | Build the backend first |
| [0003](0003-transactions-and-locking.md) | Explicit transactions and a fixed lock order |
| [0004](0004-budget-ledger.md) | Append-only ledger with database-maintained totals |
| [0005](0005-money-and-rounding.md) | Whole fils, exact quantities, per-line rounding |
| [0006](0006-tenant-isolation.md) | Three layers of tenant isolation |
| [0007](0007-identity-and-authorization.md) | Keycloak for identity, our database for authority |
| [0008](0008-approval-engine.md) | One small sequential approval engine |
| [0009](0009-idempotency.md) | Idempotency keys inside the business transaction |
| [0010](0010-outbox.md) | PostgreSQL outbox for events |
| [0011](0011-document-lifecycles.md) | Filling gaps in document lifecycles |
| [0012](0012-attachments-after-scanning.md) | No file uploads until scanning works |
| [0013](0013-rate-limits-without-redis.md) | Rate limiting when Redis is down |
| [0014](0014-separate-repositories.md) | Separate repositories for backend and frontend |
| [0015](0015-correcting-invoices-and-payments.md) | Correct invoices and payments by reversing them |
| [0016](0016-delivery-charges.md) | Delivery charges are extra order lines |
| [0017](0017-file-storage-and-scanning.md) | SeaweedFS and ClamAV for attachments |
| [0018](0018-monitoring.md) | Metrics with Prometheus, optional traces |
| [0019](0019-production-and-backups.md) | One server, encrypted backups elsewhere |
