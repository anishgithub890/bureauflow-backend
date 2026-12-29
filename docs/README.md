# BureauFlow Documentation

The architecture for all slices was approved on 2026-12-29. **Built so far: slices 1 (foundation), 2 (identity, tenancy, projects) and 3 (budgets, requisitions, approvals), including 3b (what the web app needs), 4 (suppliers, quotations, purchase orders), 5 (receipts, invoices, payments), 6 (notifications, comments, timelines, reports, search, attachments) and 7 (monitoring, backups, production setup, load test). Nothing has been deployed yet.**

| Read | For |
|---|---|
| [HLD](architecture/HLD.md) | The overall shape and module boundaries |
| [LLD](architecture/LLD.md) | States, transactions, permissions, errors |
| [Database design](architecture/DATABASE_DESIGN.md) | Tables, tenant isolation, enforced rules |
| [API contract](../api/openapi.yaml) | Endpoints that exist today |
| [ADRs](adr/README.md) | Why each choice was made |
| [Runbooks](runbooks/README.md) | What to do when an alert fires |
| [Load test](architecture/LOAD_TEST.md) | How fast it is, and what the test found |
| [Threat model](security/THREAT_MODEL.md) | What can go wrong and what stops it |
| [Test matrix](architecture/TEST_MATRIX.md) | How each requirement will be proven |
| [Open questions](product/OPEN_QUESTIONS.md) | Decisions still needed |

## Build slices

| Slice | Content | Done when | Specification milestone |
|---|---|---|---|
| 1 ✓ | Foundation | Clean start from documented commands | 1 |
| 2 ✓ | Identity, tenancy, projects | Cross-tenant and privilege tests pass | 2 |
| 3 ✓ | Budget, requisition, approval | Overspend and duplicate approval tests pass | 3 |
| 3b ✓ | What the web app needs: own permissions, project members, open invitations, editing | Backend done. The web app still has to adopt it, so that it no longer guesses permissions or overwrites members | 2 |
| 4 ✓ | Supplier, quotation, PO | No order can be issued twice or without final approval | 4 |
| 5 ✓ | Receiving, invoice, payment | The full path from request to closed order works; mismatches and simultaneous authorizations are blocked | 5 |
| 6a ✓ | Notifications, comments, timeline, reports, search | Each event notifies each person once, also after a crash | 6 (backend part) |
| 6b ✓ | Attachments with scanning | No unscanned file can be downloaded | 6 (backend part) |
| 7 ✓ | Hardening and deployment | Backup restored, load measured, security reviewed, runbooks written | 7 |

Each slice starts with its part of the API contract and ends with a review by the owner. Slices 3b, 4 and 5 depend on each other in that order. 6a and 6b can be swapped.

Milestone 0 (discovery) belongs to the owner and can run alongside.
