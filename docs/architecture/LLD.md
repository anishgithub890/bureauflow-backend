# Low-Level Design: States, Transactions, Rules

Status: all slices are approved and built. Endpoints are in [`openapi.yaml`](../../api/openapi.yaml).

## 1. Lock order

Every transaction takes the locks it needs in this order, skipping any it does not need:

1. idempotency key
2. organization (membership changes only)
3. requisition
4. quotation
5. purchase order, then its lines by ID
6. goods receipt or invoice
7. goods receipt lines
8. approval instance, then task
9. budget adjustment
10. **budget**: first a place in the line (an advisory lock), then the row
11. document counter

The budget comes late because it is the most contended row, so it is held for the shortest time. The line in front of the budget row is there because a row lock alone lets newcomers overtake, so that under load a few people waited until they got an error. Locks use `FOR NO KEY UPDATE`, which does not block foreign-key checks from other transactions.

Every change to a quotation, and creating or issuing a PO, holds the requisition. So a requisition cannot be cancelled, reselected or ordered twice at the same moment.

If a request names a child (a task, a quotation or an invoice), read it without a lock to find its parent, lock in order, then read it again. Every change to a receipt, an invoice or a payment locks its PO first, so none of them can race with each other or with closing.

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
  CLOSED --> RECEIVED: payment reversed
  DRAFT --> CANCELLED
  PENDING_APPROVAL --> CANCELLED
  APPROVED --> CANCELLED
  ISSUED --> CANCELLED: no open invoice
```
A receipt reversal may move `RECEIVED` or `PARTIALLY_RECEIVED` back, based on what remains accepted. In `ISSUED` nothing is accepted. `PENDING_APPROVAL` and `APPROVED` are additions ([ADR 0011](../adr/0011-document-lifecycles.md)).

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
  AUTHORIZED --> REVERSED: nothing paid
  PARTIALLY_PAID --> AUTHORIZED: payment reversed
  PAID --> PARTIALLY_PAID: payment reversed
  PAID --> AUTHORIZED: payment reversed
```
Matching is synchronous. A stored `MATCH_PENDING` means an earlier result is out of date: the invoice was edited, or a receipt or another invoice of the same order changed what is available.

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
| PO short-closed | RELEASE_COMMITMENT | short-close record | committed − all except the value of goods accepted but not invoiced |
| Invoice authorized | RECOGNIZE | invoice | committed − c, spent + invoice gross |
| Authorized invoice reversed | REVERSE_RECOGNITION | invoice | the exact opposite of its RECOGNIZE |
| Payment recorded | none | – | – |

- A cheaper quote keeps its full reservation until issue; `COMMIT` then frees the excess.
- `c` is added up per line. For each line it is the invoiced gross, limited to the line's remaining commitment. If the quantity still to be invoiced is worth 0 fils, including when none is left, `c` is all of the remaining commitment.
- `c` can be 0 when rounding of earlier partial invoices used up the commitment. The ledger must accept that, so `RECOGNIZE` allows `committed_delta <= 0`.
- Rounding can make partial invoices a few fils higher than the order. That difference needs available budget; without it, authorization returns `budget_exceeded` and finance adds a small adjustment.

These rules were simulated with 4.3 million random histories of receipts, invoices, reversals and short-closes. Every order ended with no commitment and could be closed; the largest rounding excess was 6 fils. `tests/purchaseorder` repeats this with 40,000 new histories on every run of the tests.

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

### Record a quotation
The requisition must be `APPROVED` and the supplier active. A recorded quote has a price for every requisition line, with the same quantity and unit, plus up to five charges ([ADR 0016](../adr/0016-delivery-charges.md)). Recording fixes it; a correction is a new quote. The supplier must also be active when a quote is selected and when its PO is created, submitted and issued.

### Select a quotation
1. Lock requisition, quotation, budget. The requisition must be `APPROVED` with no live PO.
2. The quote must be `RECORDED` or `NOT_SELECTED` and not past its validity date. A reason is always required, whether or not it is the cheapest.
3. Insert the selection and swap the states of the old and new quote.
4. If its gross exceeds what the requisition has reserved, reserve the difference (source: the selection) or fail with `budget_exceeded`. A cheaper quote changes nothing yet.
5. Record `quotation.selected`.

The PO's final approval is the finance review of a higher price.

### Create and submit a PO
Creating locks the requisition, requires a selected quote and no live PO, and copies the quote's lines. Lines can never be edited; to change them, cancel the draft and select another quote. The delivery date comes from the quote and the address from the site; both can be edited in the draft. Submitting needs a delivery date and starts the `PURCHASE_ORDER` policy. The requester, the person who selected the quote and the PO's creator are all excluded as approvers. A rejection returns the PO to `DRAFT`, and submitting again starts a new approval.

### Issue a PO
Requires `APPROVED`. Lock requisition, PO, budget. Assign the number (`PO-2027-000042`), copy the supplier's and the organization's printed details onto the PO, insert `COMMIT` (which releases the whole reservation and commits the PO's gross), set the PO to `ISSUED` and the requisition to `ORDERED`, record `po.issued`. The web app prints the PO from this fixed copy, so later changes to the supplier never alter an issued order.

### Cancel a PO
Before issue: cancel any running approval; the requisition keeps its reservation. After issue: only while nothing is accepted and no invoice is open (void it first); release everything still committed, which is less than the PO total if it was short-closed before. This also needs `po.issue`. The requisition stays `ORDERED`; to buy again, raise a new one. A requisition cannot be cancelled while it has a live PO.

### Post or reverse a receipt
Lock the PO and its lines by ID. Accepted plus short-closed quantity cannot exceed the order; rejected quantity needs a reason and does not count. Update counters and PO state, and mark finished matches of this order as out of date. A reversal is refused if any of the receipt's quantity is allocated to an invoice, or once the PO is closed.

### Short-close a PO
Allowed in `PARTIALLY_RECEIVED`. If nothing was accepted, cancel instead. It ends delivery of everything outstanding on all lines. For each line, keep the value of goods accepted but not yet invoiced, limited to the remaining commitment, and release the rest. The PO becomes `RECEIVED`.

### Enter an invoice
The PO must be issued and not cancelled. The supplier comes from the PO. The supplier's invoice number is compared after removing spaces and ignoring case, and is unique per supplier unless the invoice was voided or reversed. Two softer signs only produce a warning, `possible_duplicate`: a number that differs only in punctuation, or the same supplier, date and total. Only the person who entered an invoice may edit it, so there is always one clear answer for SOD3.

### Authorize an invoice
1. Lock PO, lines, invoice. It must be `MATCHED`, or `MATCH_PENDING` because something changed since.
2. The actor must not have entered the invoice.
3. **Run the match again** under these locks. If it fails, commit the `EXCEPTION` result and return `match_failed`.
4. Lock and allocate receipt lines, oldest first; raise `invoiced_qty`; insert `RECOGNIZE`; set `AUTHORIZED`; mark other matches of this order as out of date; record `invoice.authorized`.

### Reverse an authorized invoice
Same locks. Nothing may be paid. Remove its allocations from the receipt lines, lower `invoiced_qty`, insert `REVERSE_RECOGNITION`, restore each line's commitment, set `REVERSED`, record.

### Record or reverse a payment
Lock PO, then invoice. The recorder must not be its authorizer. The paid total cannot exceed the invoice gross, and the date cannot be in the future. No budget movement. A reversal lowers the paid total, corrects the invoice state and reopens a closed PO.

### Close a PO
Requires `RECEIVED`, no accepted quantity left to invoice (a remainder worth 0 fils is ignored), every invoice `PAID`, `VOIDED` or `REVERSED`, and no remaining commitment.

## 6. Three-way match

Tolerance is zero. Per invoice line, against its PO line:

| Check | Failure code |
|---|---|
| Same unit | `unit_mismatch` |
| Same unit price | `price_mismatch` |
| Same tax rate | `tax_mismatch` |
| Quantity ≤ accepted − already invoiced | `quantity_exceeds_receipt` |
| Stated totals equal calculated totals | `total_mismatch` |

The supplier and the currency need no check: an invoice always takes them from its PO. Spaces around a unit and its case do not matter. All failures are reported, not only the first. A failed match can be solved by a corrected invoice or a further receipt; there is no override in the pilot. Example: 100 ordered at AED 50, 80 accepted, 100 invoiced gives `quantity_exceeds_receipt` with an excess of 20 units, AED 1,000 before tax.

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
| supplier.read | | | ORG | | ORG | ORG | ORG | |
| quotation.read | | PROJECT | ORG | | ORG | | ORG | |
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

Open invitations can be listed and withdrawn. Withdrawing takes the organization lock, as accepting does, so only one of them can succeed.

### Editing projects, sites and categories
Nothing is deleted, because old documents refer to it. A project is archived, and a site or category is switched off. New requisitions and submissions then refuse it, while approvals already running continue. A project change needs the `version` it is based on, since replacing the member list could otherwise undo another admin's work.

### Own permissions
`GET /permissions` needs only an active membership. It helps the web app hide what a person cannot do and is never a security control.

### Separation of duties
Checked on each document, whatever roles a person holds:

| Rule | People who must differ |
|---|---|
| SOD1 | Requester and any approver of that requisition or its PO |
| SOD2 | PO creator, or the person who selected its quote, and PO approver |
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
| 422 | `validation_failed`, `budget_exceeded`, `budget_not_found`, `no_eligible_approver`, `match_failed`, `quotation_incomplete`, `quotation_expired`, `over_receipt`, `overpayment`, `open_obligations`, `report_too_large`, `too_many_files` |
| 429 / 503 | `rate_limited` / `temporarily_unavailable` |

403 is used only when the actor can already see the resource. Database errors are logged with the trace ID and never returned.

## 9. Outbox worker

1. Claim: in a short transaction, pick due `PENDING` rows with `SKIP LOCKED`; set a lease token, raise `attempts`, and move `available_at` to the lease expiry.
2. Process in the event's tenant context. Notifications are unique per event and recipient, so a repeat does nothing.
3. Finish: mark `PROCESSED` only if the lease token still matches.
4. On error: exponential backoff with jitter; after 10 attempts, `DEAD` and an alert. Replay is manual and audited.

Email runs as a separate leased step, and no transaction stays open while sending. A crash after sending but before recording can send one duplicate email. This is a known limit.

## 10. Notifications

One transaction turns an event into notifications and queues their emails. Recipients are decided when the event is processed. Only active members who may read the document at that moment are included, and nobody is told about their own action.

| Event | Recipients |
|---|---|
| requisition.submitted, po.submitted | Candidates of the open approval task |
| approval.decided, more steps | Candidates of the next task |
| approval.decided, final | Requester or PO creator; for an approved requisition also procurement |
| budget_adjustment.proposed | Members with `budget.approve` |
| budget_adjustment.decided | Proposer |
| po.issued | Requester; receivers assigned to the project |
| receipt.posted | Requester; PO creator |
| invoice.exception | The person who entered it |
| invoice.authorized | Members with `payment.record` |

- **Requesters** cannot open orders, so they are told about their requisition instead: it was ordered, or goods arrived.
- **Nobody is told twice.** A unique key per recipient names the cause: the approval task for "needs your approval", otherwise the event. If a decision is made before its event is processed, nobody is asked for it any more.
- **Emails** contain the document number, what happened and a link, never an amount, because access may change after sending. The worker's database role cannot read amounts or prices at all. If the recipient has left by the time of sending, the email is skipped.

**Reminders** start at 08:00 in the organization's time zone. The worker checks every 15 minutes, so a restart does not lose a day. What counts as late is defined once, in the view `overdue_items`, which the dashboard and the report use too:

| Late | From | Reminded |
|---|---|---|
| Approval | Two days after the task was opened | Those who can decide it |
| Request | The day after the required date, while no order is issued | Members with `po.manage` |
| Delivery | The day after the delivery date, while goods are missing | Members with `po.manage` |

Each document produces at most one reminder per rule and seven days of being late, enforced by the same unique key.

## 11. Attachments

`PENDING_UPLOAD → QUARANTINED → CLEAN | REJECTED`. The reasons for this design are in [ADR 0017](../adr/0017-file-storage-and-scanning.md).

1. `initiate` checks name, size and access, and returns an upload URL that is valid for 10 minutes and only for that size.
2. The browser uploads, then calls `complete`. The file is now visible to others, but cannot be downloaded.
3. The worker reads the file once, at most 10 MB. It rejects it as `MISSING`, `TOO_LARGE`, `WRONG_TYPE` (the content does not match the ending of the name), `MALWARE` or `UNSCANNABLE`. Otherwise it writes the same bytes to `clean`, under a path that includes their SHA-256.
4. `download` returns a URL valid for one minute. Files are always saved, never shown inside the app's origin.

**Who may add files:** the requester to a request, and those who may manage orders, post receipts or enter invoices to those documents. Whoever may read a document may download its files. The state of the document does not matter. Files cannot be deleted, like comments. A document holds 50 files; simultaneous uploads can exceed that slightly.

**The job of a file** follows from its state: forget an upload that was not completed after a day, check it, or remove it from quarantine. The removal waits until the upload URL has expired; otherwise the file could be uploaded again. A failure of storage or the scanner does not count as an attempt. Each job has a lease of 5 minutes; a worker that lost its lease cannot record a result.

## 12. Comments, timelines, reports, search

**Comments** are plain text, up to 2,000 characters, by anyone who may read the document. They cannot be changed or deleted.

**Timelines** are read from the audit log: the document's own entries plus its approvals, an order's receipts and an invoice's payments. Only the action, person, time, approval step, decision and reason are shown, never an amount.

**Dashboard:** budget totals; requisitions in review, approved requests not ordered in time, and the time to approve over the last 90 days (average, median and 90th percentile); open orders, their commitment and late deliveries; and invoices in `EXCEPTION`. A section is left out if the caller has no permission for it.

`reporting` only reads. It runs in the caller's tenant transaction, applies the same project reach as the lists, and has a 5-second statement limit, after which the answer is 503. More than 10,000 rows give `report_too_large`; the caller can narrow the report to one project. The overdue report shows the 100 oldest documents of each kind and the total; its CSV file has all of them.

**CSV files:** text starting with `=`, `+`, `-`, `@`, a tab or a line break gets a leading apostrophe, so a spreadsheet does not run it as a formula. Amounts are plain numbers in AED. Every download is written to the audit log.

**Search** (`q`) finds text anywhere in a document's number, texts or supplier name, ignoring case. It has no index: with row-level security on, PostgreSQL does not use a trigram index for it, and reading the 50,000 requests of one large company takes about 60 ms ([load test](LOAD_TEST.md)).

## 13. Operations

- **Metrics** are served at `/metrics` on a port of their own (`METRICS_ADDR`), which is never published. Requests are measured by method, route pattern and status. The worker reports the length, age and given-up items of each queue, the last success of each task, and reconciliation differences. No labels hold tenants, people or IDs.
- **Traces** are recorded for requests only, and only if `OTEL_EXPORTER_OTLP_ENDPOINT` is set. A trace has the ID that the response header, the logs and the audit log show. SQL is recorded without its values.
- **Alerts** are in `infrastructure/monitoring/rules`; each names its [runbook](../runbooks/README.md). `make alerts-check` proves that they fire, and that they stay quiet when all is well.
- **Reconciliation** runs nightly and after each start, in one statement, so changes made meanwhile cannot look like differences. It checks the ledger, reservations, commitments and spend of budgets, the accepted and invoiced quantities of order lines, the allocated quantities of receipts, and paid totals. It reports differences and never repairs them.
- **Dead events:** `worker replay <event-id> "<reason>"` puts one back in the queue and writes the reason to the tenant's audit log.
- **Backups:** nightly and before each deployment; one day of work at most is lost. See [ADR 0019](../adr/0019-production-and-backups.md) and the [runbook](../runbooks/backup-and-restore.md).
