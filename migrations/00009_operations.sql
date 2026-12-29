-- Migration 9: what monitoring needs to know across all tenants.
-- +goose Up

-- Every stored total that does not equal the sum of the records behind it. The worker calls
-- this each night. It learns which record differs, but no amounts: like the other functions
-- owned by bf_definer it bypasses row-level security, so it must reveal as little as possible.
-- One statement sees one moment, so changes made meanwhile cannot look like differences.
-- +goose StatementBegin
CREATE FUNCTION app.reconciliation_differences()
RETURNS TABLE (check_name text, organization_id uuid, record_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
  -- the ledger against the totals of each budget
  SELECT 'budget_ledger', b.organization_id, b.id FROM budgets b
  LEFT JOIN (SELECT m.budget_id, sum(m.allocated_delta) AS allocated, sum(m.reserved_delta) AS reserved,
               sum(m.committed_delta) AS committed, sum(m.spent_delta) AS spent
             FROM budget_movements m GROUP BY m.budget_id) m ON m.budget_id = b.id
  WHERE (b.allocated_minor, b.reserved_minor, b.committed_minor, b.spent_minor)
    <> (COALESCE(m.allocated, 0), COALESCE(m.reserved, 0), COALESCE(m.committed, 0), COALESCE(m.spent, 0))
  UNION ALL
  -- the documents against the totals of each budget
  SELECT 'budget_reserved', b.organization_id, b.id FROM budgets b
  LEFT JOIN (SELECT r.budget_id, sum(r.reserved_minor) AS total FROM requisitions r GROUP BY r.budget_id) r ON r.budget_id = b.id
  WHERE b.reserved_minor <> COALESCE(r.total, 0)
  UNION ALL
  SELECT 'budget_committed', b.organization_id, b.id FROM budgets b
  LEFT JOIN (SELECT po.budget_id, sum(l.committed_minor) AS total FROM purchase_orders po
             JOIN purchase_order_lines l ON l.purchase_order_id = po.id GROUP BY po.budget_id) c ON c.budget_id = b.id
  WHERE b.committed_minor <> COALESCE(c.total, 0)
  UNION ALL
  SELECT 'budget_spent', b.organization_id, b.id FROM budgets b
  LEFT JOIN (SELECT po.budget_id, sum(i.gross_minor) AS total FROM purchase_orders po
             JOIN invoices i ON i.purchase_order_id = po.id AND i.state IN ('AUTHORIZED','PARTIALLY_PAID','PAID')
             GROUP BY po.budget_id) s ON s.budget_id = b.id
  WHERE b.spent_minor <> COALESCE(s.total, 0)
  UNION ALL
  -- the counters of each order line
  SELECT 'order_accepted', l.organization_id, l.id FROM purchase_order_lines l
  LEFT JOIN (SELECT gl.purchase_order_line_id, sum(gl.accepted_qty) AS total FROM goods_receipt_lines gl
             JOIN goods_receipts g ON g.id = gl.goods_receipt_id AND g.state = 'POSTED'
             GROUP BY gl.purchase_order_line_id) g ON g.purchase_order_line_id = l.id
  WHERE l.accepted_qty <> COALESCE(g.total, 0)
  UNION ALL
  SELECT 'order_invoiced', l.organization_id, l.id FROM purchase_order_lines l
  LEFT JOIN (SELECT a.purchase_order_line_id, sum(a.quantity) AS total FROM invoice_receipt_allocations a
             WHERE a.released_at IS NULL GROUP BY a.purchase_order_line_id) a ON a.purchase_order_line_id = l.id
  WHERE l.invoiced_qty <> COALESCE(a.total, 0)
  UNION ALL
  SELECT 'receipt_allocated', l.organization_id, l.id FROM goods_receipt_lines l
  LEFT JOIN (SELECT a.goods_receipt_line_id, sum(a.quantity) AS total FROM invoice_receipt_allocations a
             WHERE a.released_at IS NULL GROUP BY a.goods_receipt_line_id) a ON a.goods_receipt_line_id = l.id
  WHERE l.allocated_qty <> COALESCE(a.total, 0)
  UNION ALL
  SELECT 'invoice_paid', i.organization_id, i.id FROM invoices i
  LEFT JOIN (SELECT p.invoice_id, sum(p.amount_minor) AS total FROM payment_records p
             WHERE p.state = 'RECORDED' GROUP BY p.invoice_id) p ON p.invoice_id = i.id
  WHERE i.paid_minor <> COALESCE(p.total, 0)
$$;

-- How many files wait for their check, and since when.
CREATE FUNCTION app.files_waiting() RETURNS TABLE (waiting bigint, oldest timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
  SELECT count(*), min(a.created_at) FROM attachments a WHERE a.state = 'QUARANTINED'
$$;
-- +goose StatementEnd

GRANT SELECT ON budget_movements, purchase_orders, purchase_order_lines, goods_receipts, goods_receipt_lines,
  invoices, invoice_receipt_allocations, payment_records, attachments TO bf_definer;
ALTER FUNCTION app.reconciliation_differences() OWNER TO bf_definer;
ALTER FUNCTION app.files_waiting() OWNER TO bf_definer;
REVOKE ALL ON FUNCTION app.reconciliation_differences(), app.files_waiting() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app.reconciliation_differences(), app.files_waiting() TO bf_worker;

CREATE INDEX attachments_waiting_idx ON attachments (created_at) WHERE state = 'QUARANTINED';

-- +goose Down
DROP INDEX attachments_waiting_idx;
DROP FUNCTION app.reconciliation_differences();
DROP FUNCTION app.files_waiting();
REVOKE SELECT ON budget_movements, purchase_orders, purchase_order_lines, goods_receipts, goods_receipt_lines,
  invoices, invoice_receipt_allocations, payment_records, attachments FROM bf_definer;
