# Database Design

Status: slices 1 to 5 and 6a are built, and the files in [`migrations`](../../migrations) are the truth for them. The later migrations in section 6 were approved on 2026-12-29 and are not built yet.

## 1. Conventions

- UUIDv7 primary keys generated in Go; `timestamptz` in UTC.
- Money: `bigint` fils. Quantity: `numeric(14,3)`. Tax rate: integer basis points (500 = 5%).
- States: `text` with a `CHECK`, which is easier to change than a PostgreSQL enum.
- Every tenant table has `organization_id`, and foreign keys include it, so a row cannot reference another tenant.
- Lists use keyset pagination on `(created_at, id)`.

## 2. Roles

| Role | Used by | Notes |
|---|---|---|
| `bf_owner` | Migration job | Owns tables; never used by a running service |
| `bf_app` | API | Subject to RLS; column-level write access |
| `bf_worker` | Worker | Claims outbox rows across tenants; everything else needs a tenant |
| `bf_definer` | Nobody logs in | Bypasses RLS; owns three small functions |

The three privileged functions are `apply_budget_movement` (trigger), `sync_user` (login) and `invitation_org` (finds the tenant for a token). Changes to them need a security review.

## 3. Tenant isolation

Each transaction sets `app.org_id` and `app.user_id` locally. Policies compare them with the row. RLS is enabled and forced on every table except `permissions`, which is a fixed global list.

If the tenant is not set, reads return nothing and writes fail. After a pooled connection is reused the setting is an empty string, not null, so the helper functions convert it; without that, a missing tenant would raise a confusing cast error.

`GET /me` must list a user's organizations before one is chosen. A separate policy allows that, and only while no tenant is set.

## 4. Rules the database enforces itself

| Rule | Mechanism |
|---|---|
| Budget never overspent | `budget_not_overspent` check |
| Totals always equal the ledger | Trigger is the only writer; `bf_app` has no privilege on totals |
| Ledger, audit and approval decisions are append-only | No update or delete privilege |
| No duplicate movement | Unique source + movement type |
| A requisition cannot release another's reservation | `requisitions.reserved_minor` check |
| No reservation left behind on a closed requisition | `requisition_no_stranded_reservation` check |
| Line and header arithmetic is correct | Checks repeat the rounding rule |
| One active approval step; one decision per task | Unique indexes |
| Submitted lines and published policies are fixed | Triggers |
| Recorded quotations, order lines and issued orders are fixed | Triggers, and no update privilege on the terms of order lines |
| One selected quotation and one live order per requisition | Unique indexes |
| Valid requisition, quotation and order transitions | Triggers |

Go still validates first, to give useful error messages. The database is the backstop.

## 5. What was checked

The tests run against the pinned PostgreSQL version and connect with the same roles as the services. They cover sections 3 and 4, simultaneous submissions, decisions, orders and issues (FR05–FR09), and upgrading a database that already holds organizations.

## 6. Tables by slice

Every table also has `id`, `organization_id`, `created_at`, tenant foreign keys, forced RLS and explicit grants, as today. Documents that can be edited have `version`.

### Migration 5 (slice 4, built)

| Table | Main columns and rules |
|---|---|
| organizations (new columns) | `legal_name`, `address`, `tax_number` (text only; no VAT validity is claimed), `version` |
| suppliers | `code`, `name`, `name_key` (lower case, single spaces), contact fields, `tax_number`, `payment_terms`, `is_active`. Unique `code`; unique `name_key` |
| quotations | requisition, supplier, `reference`, `state`, `valid_until`, `delivery_date`, `terms`, totals, `created_by`. At most one `SELECTED` per requisition |
| quotation_lines | `kind` (`GOODS`, `CHARGE`), `requisition_line_id`, description, unit, quantity, price, tax, totals with the same rounding checks. Goods need a requisition line, used once per quote; charges have none, with quantity 1 and unit `lot`. A trigger checks that goods copy the requisition line's quantity and unit. Fixed once recorded |
| quotation_selections | append-only: quotation, `reason`, `selected_by`. Its ID is the ledger source for extra reservations |
| purchase_orders | requisition, selection, supplier, budget, `number`, `state`, `delivery_date`, `delivery_address`, `notes`, totals, `created_by`, `issued_by`, `issued_at`, `issued_details` (the printed copy). Unique per requisition while not `CANCELLED` |
| purchase_order_lines | copied terms, never updated, plus the counters below |

`purchase_order_lines` counters: `accepted_qty`, `short_closed_qty`, `invoiced_qty`, `committed_minor`, all at least 0, with `accepted_qty + short_closed_qty <= quantity` and `invoiced_qty <= accepted_qty`. The API role may update only these four columns.

`workflow_instances` gains `purchase_order_id`; exactly one subject must be set. A requisition still has one instance ever; a PO has at most one **active** one, because a rejected PO can be resubmitted.

`supplier.read` and `quotation.read` are added to the roles of every organization.

### Migration 6 (slice 5, built)

| Table | Main columns and rules |
|---|---|
| goods_receipts | PO, `number` (`GR-…`), `state`, `received_on`, `delivery_note`, `remarks`, `received_by`, reversal reason, person and time |
| goods_receipt_lines | PO line, `accepted_qty`, `rejected_qty`, `rejection_reason`, `allocated_qty <= accepted_qty`. One line per PO line and receipt |
| po_short_closes | append-only: PO, `reason`, `actor_id`. Its ID is the ledger source |
| invoices | PO, supplier, `supplier_number`, `number_key`, `invoice_date`, `due_date`, `state`, stated and calculated totals, `paid_minor <= gross_minor`, `entered_by`, `authorized_by <> entered_by`. Unique supplier and `number_key` while not `VOIDED` or `REVERSED` |
| invoice_lines | PO line, quantity, unit, price, tax, totals, `committed_released_minor` (what a reversal restores). One line per PO line and invoice |
| invoice_matches | append-only: result and all reasons of each run, `run_by` |
| invoice_receipt_allocations | invoice line, receipt line, `quantity > 0`, `released_at` when reversed |
| payment_records | invoice, `amount_minor > 0`, `paid_on`, `reference`, `recorded_by`, reversal reason, person and time. Unique reference per invoice while not reversed; one transfer may pay several invoices |

`budget_movements` gains the type `REVERSE_RECOGNITION` (committed at least 0, spent below 0), and `RECOGNIZE` accepts a commitment change of 0. The unique source rule still allows each once per invoice.

### Migration 7 (slice 6a, built)

| Object | Main columns and rules |
|---|---|
| notifications | recipient, `kind`, subject type and ID, `title`, `dedupe_key`, `read_at`. Unique `dedupe_key` and recipient. RLS also limits rows to the recipient; the API can only set `read_at` |
| email_deliveries | notification, `state`, attempts and lease, as in `outbox_events`. Closed to `bf_app` |
| comments | one nullable foreign key per document type, exactly one set; `body`, `author_id`. Append-only |
| `overdue_items` (view) | every late approval, request and delivery; runs with the caller's rights, so RLS applies |
| `app.member_can` | whether a member may read a document, for the worker. A test compares it with the API |

`outbox_events` gains `actor_id`, filled in by the database. The worker gets read access to single columns only, never to amounts, prices or free text.

### Migration 8 (slice 6b, built)

| Table | Main columns and rules |
|---|---|
| attachments | parent as for comments, also receipts; `file_name`, `state`, random `object_key`, `size_bytes`, `sha256`, `content_type`, `rejection_reason`, `upload_expires_at`, `uploaded_by`. Row-level security lets the API only announce a file and mark it as uploaded. Only the worker can decide, once |
| attachment_jobs | the next thing the worker must do with a file: `available_at`, `lease_token`, `attempts`, `last_error`. Deleted when nothing is left to do |

### Migration 9 (slice 7, built)

Two functions for the worker, owned by `bf_definer`: `app.reconciliation_differences()` lists every stored total that does not equal the records behind it, and `app.files_waiting()` counts files not yet checked. They return record IDs and times, never amounts, so the worker still cannot read any. The earlier plan was to give the worker read rights on the amounts; this is stricter.

### Migration 10 (slice 7, built)

An index for the approval inbox, and `overdue_items` with `CASE` instead of `COALESCE` in one join. **Rule for new queries:** with row-level security, a join or filter on an expression can use an index only if PostgreSQL knows the expression to be harmless. `CASE` is, `COALESCE` is not. Check plans as `bf_app`, never as an administrator ([load test](LOAD_TEST.md)).

`departments` appears in the specification but no workflow uses it, so it is left out until one does.

## 7. Operations

- Migrations run as a separate job, never at API start-up.
- The worker re-sums all totals each night and after each start, and an alert fires on any difference ([runbook](../runbooks/totals-differ.md)).
- The worker deletes idempotency keys after 7 days and processed outbox rows after 30. Dead events stay until someone looks at them.
