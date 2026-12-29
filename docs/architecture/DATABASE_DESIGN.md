# Database Design

Status: approved 2026-12-29. The tables for slices 2 and 3 are exact and live in [`schema/01_core.sql`](schema/01_core.sql), with roles in [`schema/00_roles.sql`](schema/00_roles.sql). Later tables are outlined in section 6 and finalised just before each slice.

These files are a reference. Slice work turns them into Goose migrations, which are the truth once written: `migrations/00002_identity_tenancy_projects.sql` implements slice 2.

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
| Valid requisition transitions | Trigger |

Go still validates first, to give useful error messages. The database is the backstop.

## 5. What was checked

The reference SQL was run in PGlite (PostgreSQL 19 compiled to WebAssembly), with 32 checks covering section 4, tenant isolation and grants. All passed.

**Not covered:** PGlite has a single connection, so locking under real concurrency is unproven. That is the first integration test in slice 3 (FR05–FR07), against real PostgreSQL. The PostgreSQL version is pinned in slice 1.

## 6. Later tables (outline)

**Slice 4**
- `suppliers`: code, normalised name, terms, status.
- `quotations`, `quotation_lines`: one line per requisition line, same quantity and unit; price, tax, delivery days, terms.
- `quotation_selections`: append-only record of each choice with its reason. Its ID is the ledger source for extra reservations.
- `purchase_orders`: requisition, selection, state, number. Unique on requisition where not `CANCELLED`.
- `purchase_order_lines`: fixed terms, plus three counters:
  - `accepted_qty`, `short_closed_qty`: `accepted_qty + short_closed_qty <= quantity`
  - `invoiced_qty`: `invoiced_qty <= accepted_qty`
  - `committed_minor`: remaining commitment, `>= 0`
- `workflow_instances` gains `purchase_order_id`; exactly one subject must be set. The unique rule becomes one *active* instance per PO, because a rejected PO can be resubmitted.

**Slice 5**
- `goods_receipts`, `goods_receipt_lines`: accepted and rejected quantity; `allocated_qty <= accepted_qty`.
- `invoices`: normalised supplier number, unique per tenant and supplier where not `VOIDED`; stated totals; `paid_minor <= gross_minor`.
- `invoice_lines`, `invoice_matches` (result and reasons per run), `invoice_receipt_allocations`.
- `payment_records`: external reference unique per tenant.

The quantity checks make FR10 and FR12 hold in the database, not only in Go.

**Slice 6**
- `notifications`: unique on event + recipient. `notification_deliveries`: email status and lease.
- `comments`, `attachments`: one nullable foreign key per parent type, exactly one set.

`departments` appears in the specification but no workflow uses it, so it is left out until one does.

## 7. Operations

- Migrations run as a separate job, never at API start-up.
- A daily job re-sums the ledger against cached totals and alerts on any difference.
- Idempotency keys are deleted after 7 days; processed outbox rows after 30.
