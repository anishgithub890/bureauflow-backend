# Low-Level Design: States, Transactions, Rules

Status: approved 2026-12-29. Slices 2 and 3 are detailed; slices 4 and 5 fix the state machines and money movements, with exact schemas to follow.

## 1. Lock order

Every transaction takes the locks it needs in this order, skipping any it does not need:

1. idempotency key
2. organization (membership changes only)
3. requisition
4. purchase order, then its lines by ID
5. goods receipt lines by ID
6. invoice
7. approval instance, then task
8. budget adjustment
9. **budget**
10. document counter

The budget comes late because it is the most contended row, so it is held for the shortest time. Locks use `FOR NO KEY UPDATE`, which does not block foreign-key checks from other transactions.

If a request names a child (a task or an invoice), read it without a lock to find its parent, lock in order, then read it again. Creating a receipt or an invoice locks its PO first, so it cannot race with closing.

Isolation is `READ COMMITTED`. Deadlocks and serialization failures retry the whole transaction up to three times. `lock_timeout` is 5 s and returns 503.

## 2. State machines

### Requisition
```mermaid
stateDiagram-v2
  [*] --> DRAFT
  DRAFT --> IN_REVIEW: submit
  DRAFT --> CANCELLED
  IN_REVIEW --> APPROVED: last step approved
  IN_REVIEW --> REJECTED
  IN_REVIEW --> CANCELLED
  APPROVED --> ORDERED: PO issued
  APPROVED --> CANCELLED: only with no live PO
```

### Purchase order
```mermaid
stateDiagram-v2
  [*] --> DRAFT
  DRAFT --> PENDING_APPROVAL: submit
  PENDING_APPROVAL --> DRAFT: rejected
  PENDING_APPROVAL --> APPROVED
  APPROVED --> ISSUED: issue
  ISSUED --> PARTIALLY_RECEIVED
  ISSUED --> RECEIVED
  PARTIALLY_RECEIVED --> RECEIVED: rest received or short-closed
  RECEIVED --> CLOSED
  DRAFT --> CANCELLED
  PENDING_APPROVAL --> CANCELLED
  APPROVED --> CANCELLED
  ISSUED --> CANCELLED: no posted receipt
```
A receipt reversal may move `RECEIVED` or `PARTIALLY_RECEIVED` back, based on what remains accepted. `PENDING_APPROVAL` and `APPROVED` are additions ([ADR 0011](../adr/0011-document-lifecycles.md)).

### Invoice
```mermaid
stateDiagram-v2
  [*] --> DRAFT
  DRAFT --> MATCH_PENDING: submit for match
  MATCH_PENDING --> MATCHED
  MATCH_PENDING --> EXCEPTION
  MATCHED --> MATCH_PENDING: inputs changed
  EXCEPTION --> MATCH_PENDING: corrected
  MATCHED --> AUTHORIZED
  AUTHORIZED --> PARTIALLY_PAID
  AUTHORIZED --> PAID
  PARTIALLY_PAID --> PAID
  DRAFT --> VOIDED
  MATCH_PENDING --> VOIDED
  MATCHED --> VOIDED
  EXCEPTION --> VOIDED
```
Matching is synchronous. A stored `MATCH_PENDING` means an earlier result is out of date.

### Others
- Approval task: `PENDING → APPROVED | REJECTED | CANCELLED`
- Budget adjustment: `PENDING → APPROVED | REJECTED`
- Quotation: `DRAFT → RECORDED → SELECTED | NOT_SELECTED`; reselecting swaps the last two
- Receipt: `DRAFT → POSTED → REVERSED`

## 3. Money and quantity

- Line net = `round(quantity × unit price)`; line tax = `round(net × rate)`; gross = net + tax. Halves round up.
- Header totals are sums of rounded lines. The server always recalculates; client totals are never accepted.
- Every multiplication and sum is checked against the API's safe integer limit (2^53 − 1 fils).

## 4. Budget movements

Available = allocated − reserved − committed − spent.

| Event | Movement | Source | Effect |
|---|---|---|---|
| Adjustment approved | ALLOCATE | adjustment | allocated ± a |
| Requisition submitted | RESERVE | requisition | reserved + gross |
| Quote selected above reservation | RESERVE | quote selection | reserved + difference |
| Requisition rejected or cancelled | RELEASE_RESERVATION | requisition | reserved − all remaining |
| PO issued | COMMIT | PO | reserved − all remaining, committed + PO gross |
| Issued PO cancelled | RELEASE_COMMITMENT | PO | committed − all |
| PO short-closed | RELEASE_COMMITMENT | PO (`SHORT_CLOSE`) | committed − value of undelivered quantity |
| Invoice authorized | RECOGNIZE | invoice | committed − c, spent + invoice gross |
| Payment recorded | none | – | – |

- A cheaper quote keeps its full reservation until issue; `COMMIT` then frees the excess.
- `c` is the invoice gross, limited to the line's remaining commitment. When a line becomes fully invoiced, all its remaining commitment is released. This absorbs the few fils that rounding partial invoices can produce.

### Worked example (matches the specification)
AED 100,000 allocated, 65,000 spent, 20,000 committed leaves 15,000. An AED 18,000 request is refused, with a shortfall of AED 3,000 in the error.

## 5. Transactions, step by step

Each runs in one tenant transaction. "Record" means one audit row and one outbox event.

### Approve a budget adjustment
1. Check `budget.approve`. Lock adjustment, then budget.
2. It must be `PENDING`, and the approver must not be the proposer.
3. A decrease cannot exceed the available amount.
4. Mark approved, insert `ALLOCATE`, record.

A budget starts at zero. Its first allocation is an adjustment too, so there is one path to test.

### Submit a requisition
1. Claim the idempotency key. If it exists, replay the stored response.
2. Lock the requisition. Check ownership, `DRAFT` and version.
3. Check that the project is active, the requester is still assigned, there is at least one line, and an active budget exists for the project and category. Recalculate totals.
4. Load the published policy. **Every** step must have at least one eligible approver other than the requester; otherwise return `no_eligible_approver` naming the step.
5. Create the instance, first task and its candidate list.
6. Lock the budget and compare. If short, return `budget_exceeded` with the shortfall. The available amount is included only if the actor has `budget.read`.
7. Assign the number and budget; set `IN_REVIEW`; insert `RESERVE`.
8. Record `requisition.submitted`; store the response.

### Decide an approval task
1. Claim the idempotency key. Find the subject; lock subject, instance, task.
2. The task must be `PENDING`, or the result is `task_already_decided`.
3. The actor must be in the candidate list **and** still hold the step's role with access to the project **and** not be the requester (or, for a PO, its creator).
4. Insert the decision and update the task.
5. If approved with steps left, create the next task. If nobody can decide that step any more, the approval fails with `no_eligible_approver` and the current task stays open, so nothing gets stuck. If approved on the last step, complete the instance and call `OnApproved`.
6. If rejected, a reason is required; complete the instance and call `OnRejected`. For a requisition this releases the reservation first, then sets `REJECTED`.
7. Record `approval.decided`.

If staff changes leave a task without a usable approver, a tenant admin rebuilds its candidate list with `refresh-candidates`. This is audited and never decides anything.

### Cancel a requisition
Lock requisition, instance, task, budget. Refuse if a live PO exists. Cancel the task and instance, release the remaining reservation, set `CANCELLED`, record.

### Select a quotation (slice 4)
Requires an `APPROVED` requisition, no live PO, a quote covering every line, and a reason. Insert the selection. If its gross exceeds the reservation, reserve the difference or fail. The PO's final approval is the finance review of a higher price.

### Issue a PO (slice 4)
Requires `APPROVED`. Lock requisition, PO, budget. Assign the number, insert `COMMIT`, set the PO to `ISSUED` and the requisition to `ORDERED`, record `po.issued`.

### Post or reverse a receipt (slice 5)
Lock the PO and lines. Accepted plus short-closed quantity cannot exceed the order. Update counters and PO state. A reversal is refused if any of the receipt's quantity is allocated to an invoice.

### Authorize an invoice (slice 5)
1. Lock PO, lines, receipt lines, invoice, budget.
2. The actor must not have entered the invoice.
3. **Run the match again** under these locks. If it fails, commit the `EXCEPTION` result and return `match_failed`.
4. Allocate receipt lines, oldest first; raise `invoiced_qty`; insert `RECOGNIZE`; set `AUTHORIZED`; record.

### Record a payment (slice 5)
Lock the invoice. The recorder must not be its authorizer. Paid total cannot exceed the invoice gross. No budget movement.

### Close a PO (slice 5)
Requires `RECEIVED`, all accepted quantity invoiced, every invoice `PAID` or `VOIDED`, and no remaining commitment.

## 6. Three-way match

Tolerance is zero. Per invoice line, against its PO line:

| Check | Failure code |
|---|---|
| Same supplier and currency | `supplier_mismatch`, `currency_mismatch` |
| Same unit | `unit_mismatch` |
| Same unit price | `price_mismatch` |
| Same tax rate | `tax_mismatch` |
| Quantity ≤ accepted − already invoiced | `quantity_exceeds_receipt` |
| Stated totals equal calculated totals | `total_mismatch` |

All failures are reported, not only the first. Example: 100 ordered at AED 50, 80 accepted, 100 invoiced gives `quantity_exceeds_receipt` with an excess of 20 units, AED 1,000 before tax.

## 7. Permissions

A permission is granted with a scope: `ORG`, `PROJECT` (assigned projects) or `OWN`. If roles overlap, the widest scope applies. The role list is fixed in the pilot; tenant admins assign roles but cannot edit them.

| Permission | Requester | Project manager | Procurement | Receiver | Finance approver | Payment recorder | Auditor | Tenant admin |
|---|---|---|---|---|---|---|---|---|
| member.manage, workflow.manage | | | | | | | | ORG |
| project.manage | | | | | | | | ORG |
| project.read | PROJECT | PROJECT | ORG | PROJECT | ORG | ORG | ORG | ORG |
| budget.read | | PROJECT | | | ORG | | ORG | |
| budget.adjust | | PROJECT | | | ORG | | | |
| budget.create, budget.approve | | | | | ORG | | | |
| requisition.create, .submit, .cancel | OWN | OWN | | | | | | |
| requisition.read | OWN | PROJECT | ORG | | ORG | | ORG | |
| approval.decide | | PROJECT | | | ORG | | | |
| supplier.manage, quotation.manage, po.manage, po.issue | | | ORG | | | | | |
| po.read | | PROJECT | ORG | PROJECT | ORG | ORG | ORG | |
| receipt.post | | | | PROJECT | | | | |
| invoice.enter | | | | | ORG | ORG | | |
| invoice.read | | | ORG | | ORG | ORG | ORG | |
| invoice.authorize | | | | | ORG | | | |
| payment.record | | | | | | ORG | | |
| audit.read | | | | | | | ORG | ORG |

A requester must also be assigned to the project. Creating a requisition on an unassigned project returns 404.

### Changing members
Nobody can change or revoke their own membership. Role changes, revocations and invitations take the organization lock and then read the caller's permissions again. The caller is therefore still an admin when the change commits, so an organization always keeps at least one admin, even if two admins remove each other at the same moment.

An invitation works only while its sender is still an admin. Revoking a member also removes their roles and project assignments, so someone who returns starts from nothing.

### Separation of duties
Checked on each document, whatever roles a person holds:

| Rule | People who must differ |
|---|---|
| SOD1 | Requester and any approver of that requisition or its PO |
| SOD2 | PO creator and PO approver |
| SOD3 | Invoice enterer and authorizer |
| SOD4 | Payment recorder and invoice authorizer |
| SOD5 | Budget adjustment proposer and approver |

Role assignment also blocks finance approver + payment recorder, and auditor + any role that can write. Nobody can change their own roles, and the last active tenant admin cannot be removed or demoted.

With these rules a tenant needs **at least two people**, each holding several roles. No bypass exists in Pilot A.

## 8. Errors

RFC 9457 problem details with a stable `code`, `trace_id` and optional `errors[]` per field.

| Status | Codes |
|---|---|
| 400 | `malformed_request`, `idempotency_key_required` |
| 401 / 403 | `unauthenticated` / `forbidden`, `email_not_verified`, `self_approval_forbidden`, `separation_of_duties` |
| 404 | `not_found` (also when the resource exists but is not visible) |
| 409 | `invalid_state`, `stale_version`, `task_already_decided`, `idempotency_key_reused`, `duplicate` |
| 413 | `payload_too_large` |
| 422 | `validation_failed`, `budget_exceeded`, `budget_not_found`, `no_eligible_approver`, `match_failed` |
| 429 / 503 | `rate_limited` / `temporarily_unavailable` |

403 is used only when the actor can already see the resource. Database errors are logged with the trace ID and never returned.

## 9. Outbox worker

1. Claim: in a short transaction, pick due `PENDING` rows with `SKIP LOCKED`; set a lease token, raise `attempts`, and move `available_at` to the lease expiry.
2. Process in the event's tenant context. Notifications are unique per event and recipient, so a repeat does nothing.
3. Finish: mark `PROCESSED` only if the lease token still matches.
4. On error: exponential backoff with jitter; after 10 attempts, `DEAD` and an alert. Replay is manual and audited.

Email runs as a separate leased step, and no transaction stays open while sending. A crash after sending but before recording can send one duplicate email. This is a known limit.
