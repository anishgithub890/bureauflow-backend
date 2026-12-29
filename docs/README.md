# BureauFlow Documentation

The architecture was approved on 2026-12-29. **Built so far: slices 1 (foundation), 2 (identity, tenancy, projects) and 3 (budgets, requisitions, approvals).**

| Read | For |
|---|---|
| [HLD](architecture/HLD.md) | The overall shape and module boundaries |
| [LLD](architecture/LLD.md) | States, transactions, permissions, errors |
| [Database design](architecture/DATABASE_DESIGN.md) | Tables, tenant isolation, enforced rules |
| [API contract](../api/openapi.yaml) | Endpoints for slices 2 and 3 |
| [ADRs](adr/README.md) | Why each choice was made |
| [Threat model](security/THREAT_MODEL.md) | What can go wrong and what stops it |
| [Test matrix](architecture/TEST_MATRIX.md) | How each requirement will be proven |
| [Open questions](product/OPEN_QUESTIONS.md) | Decisions still needed |

## Build slices

| Slice | Content | Specification milestone |
|---|---|---|
| 1 | Foundation | 1 |
| 2 | Identity, tenancy, projects | 2 |
| 3 | Budget, requisition, approval | 3 |
| 4 | Supplier, quotation, PO | 4 |
| 5 | Receiving, invoice, payment | 5 |
| 6 | Notifications, reports, attachments | 6 (backend part) |
| 7 | Hardening | 7 |

Milestone 0 (discovery) belongs to the owner and can run alongside.
