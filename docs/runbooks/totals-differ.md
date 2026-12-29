# Totals differ

Alerts: `TotalsDiffer`, `TotalsNotChecked`

A stored total does not equal the records behind it. That must never happen: it means a bug or a change by hand. Nothing is repaired automatically, because the wrong side could be either one.

1. **Take a backup now**, before anything changes.
2. **Check again:** `docker compose exec worker /app/worker reconcile`. Each difference is logged with `check`, `organization_id` and `record_id`.
3. **What the check means:**

| Check | Record | Compared |
|---|---|---|
| `budget_ledger` | budget | its four totals with its ledger |
| `budget_reserved` | budget | reserved with its requisitions |
| `budget_committed` | budget | committed with its order lines |
| `budget_spent` | budget | spent with its authorized invoices |
| `order_accepted` | order line | accepted with posted receipts |
| `order_invoiced` | order line | invoiced with allocations of authorized invoices |
| `receipt_allocated` | receipt line | the same, by receipt |
| `invoice_paid` | invoice | paid with recorded payments |

4. **Find the cause.** The audit log of the record shows who did what. Ask who has had access to the database.
5. **While it is open**, tell the customer which budget or document is affected and ask them not to rely on its numbers.
6. **Repair** with a migration that has been tested on a restored backup, never by typing into the live database.

`TotalsNotChecked` means the check itself fails: see the worker's log for `reconcile totals`.
