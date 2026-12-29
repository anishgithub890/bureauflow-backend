-- name: InsertInvoice :exec
INSERT INTO invoices (id, organization_id, purchase_order_id, supplier_id, supplier_number, invoice_date, due_date,
  stated_net_minor, stated_tax_minor, stated_gross_minor, net_minor, tax_minor, gross_minor, entered_by)
VALUES (@id, @organization_id, @purchase_order_id, @supplier_id, @supplier_number, @invoice_date, @due_date,
  @stated_net_minor, @stated_tax_minor, @stated_gross_minor, @net_minor, @tax_minor, @gross_minor, @entered_by);

-- name: InsertLine :exec
INSERT INTO invoice_lines (id, organization_id, purchase_order_id, invoice_id, purchase_order_line_id, position, quantity,
  unit, unit_price_minor, tax_rate_bps, net_minor, tax_minor, gross_minor)
VALUES (@id, @organization_id, @purchase_order_id, @invoice_id, @purchase_order_line_id, @position, @quantity::text::numeric,
  @unit, @unit_price_minor, @tax_rate_bps, @net_minor, @tax_minor, @gross_minor);

-- name: DeleteLines :exec
DELETE FROM invoice_lines WHERE organization_id = @organization_id AND invoice_id = @invoice_id;

-- name: OrderOf :one
SELECT purchase_order_id FROM invoices WHERE organization_id = @organization_id AND id = @id;

-- name: LockInvoice :one
SELECT id, purchase_order_id, supplier_number, invoice_date, due_date, state, stated_net_minor, stated_tax_minor,
  stated_gross_minor, net_minor, tax_minor, gross_minor, paid_minor, entered_by, authorized_by, version
FROM invoices WHERE organization_id = @organization_id AND id = @id FOR NO KEY UPDATE;

-- name: UpdateInvoice :exec
UPDATE invoices SET supplier_number = @supplier_number, invoice_date = @invoice_date, due_date = @due_date, state = @state,
  stated_net_minor = @stated_net_minor, stated_tax_minor = @stated_tax_minor, stated_gross_minor = @stated_gross_minor,
  net_minor = @net_minor, tax_minor = @tax_minor, gross_minor = @gross_minor, version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: SetState :exec
UPDATE invoices SET state = @state, version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: MarkAuthorized :exec
UPDATE invoices SET state = 'AUTHORIZED', authorized_by = @authorized_by::uuid, authorized_at = now(),
  version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: Withdraw :exec
-- state is VOIDED or REVERSED
UPDATE invoices SET state = @state, reversal_reason = @reason::text, reversed_by = @reversed_by::uuid, reversed_at = now(),
  version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: SetPaid :exec
UPDATE invoices SET state = @state, paid_minor = @paid_minor, version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: OutdateMatches :exec
UPDATE invoices SET state = 'MATCH_PENDING', version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND purchase_order_id = @purchase_order_id AND state IN ('MATCHED', 'EXCEPTION');

-- name: UnsettledExists :one
SELECT EXISTS (SELECT 1 FROM invoices WHERE organization_id = @organization_id AND purchase_order_id = @purchase_order_id
  AND state NOT IN ('PAID', 'VOIDED', 'REVERSED'));

-- name: InsertMatch :exec
INSERT INTO invoice_matches (id, organization_id, invoice_id, result, mismatches, run_by)
VALUES (@id, @organization_id, @invoice_id, @result, @mismatches, @run_by);

-- name: LatestMatch :one
SELECT m.result, m.mismatches, m.run_by, u.display_name AS run_by_name, m.created_at
FROM invoice_matches m JOIN users u ON u.id = m.run_by
WHERE m.organization_id = @organization_id AND m.invoice_id = @invoice_id
ORDER BY m.created_at DESC, m.id DESC LIMIT 1;

-- name: SetReleased :exec
UPDATE invoice_lines SET committed_released_minor = @committed_released_minor
WHERE organization_id = @organization_id AND id = @id;

-- name: InsertAllocation :exec
INSERT INTO invoice_receipt_allocations (id, organization_id, purchase_order_line_id, invoice_line_id, goods_receipt_line_id, quantity)
VALUES (@id, @organization_id, @purchase_order_line_id, @invoice_line_id, @goods_receipt_line_id, @quantity::text::numeric);

-- name: ReleaseAllocations :many
UPDATE invoice_receipt_allocations a SET released_at = now() FROM invoice_lines l
WHERE a.organization_id = @organization_id AND l.organization_id = a.organization_id AND l.id = a.invoice_line_id
  AND l.invoice_id = @invoice_id AND a.released_at IS NULL
RETURNING a.goods_receipt_line_id, a.quantity::text AS quantity;

-- name: ListInvoices :many
-- assigned_to limits the result to one member's projects; NULL returns all.
SELECT i.id, i.purchase_order_id, po.number AS purchase_order_number, r.project_id, i.supplier_id, s.name AS supplier_name,
  i.supplier_number, i.invoice_date, i.due_date, i.state, i.stated_net_minor, i.stated_tax_minor, i.stated_gross_minor,
  i.net_minor, i.tax_minor, i.gross_minor, i.paid_minor, i.entered_by, e.display_name AS entered_by_name,
  i.authorized_by, a.display_name AS authorized_by_name, i.authorized_at, i.reversal_reason, i.reversed_by,
  v.display_name AS reversed_by_name, i.reversed_at, i.version, i.created_at,
  (i.state NOT IN ('VOIDED','REVERSED') AND EXISTS (
    SELECT 1 FROM invoices d WHERE d.organization_id = i.organization_id AND d.supplier_id = i.supplier_id AND d.id <> i.id
      AND d.state NOT IN ('VOIDED','REVERSED')
      AND ((d.loose_key = i.loose_key AND i.loose_key <> '') OR (d.invoice_date = i.invoice_date AND d.gross_minor = i.gross_minor))
  ))::boolean AS possible_duplicate
FROM invoices i
JOIN purchase_orders po ON po.organization_id = i.organization_id AND po.id = i.purchase_order_id
JOIN requisitions r ON r.organization_id = po.organization_id AND r.id = po.requisition_id
JOIN suppliers s ON s.organization_id = i.organization_id AND s.id = i.supplier_id
JOIN users e ON e.id = i.entered_by
LEFT JOIN users a ON a.id = i.authorized_by
LEFT JOIN users v ON v.id = i.reversed_by
WHERE i.organization_id = @organization_id
  AND (sqlc.narg(id)::uuid IS NULL OR i.id = sqlc.narg(id))
  AND (sqlc.narg(state)::text IS NULL OR i.state = sqlc.narg(state))
  AND (sqlc.narg(supplier_id)::uuid IS NULL OR i.supplier_id = sqlc.narg(supplier_id))
  AND (sqlc.narg(purchase_order_id)::uuid IS NULL OR i.purchase_order_id = sqlc.narg(purchase_order_id))
  AND (sqlc.narg(project_id)::uuid IS NULL OR r.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
      AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to)))
  AND (sqlc.narg(search)::text IS NULL OR strpos(lower(concat_ws(chr(10), i.supplier_number, po.number, s.name)), lower(sqlc.narg(search))) > 0)
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (i.created_at, i.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY i.created_at DESC, i.id DESC LIMIT @row_limit;

-- name: LinesOf :many
SELECT l.id, l.purchase_order_line_id, l.position, p.description, l.quantity::text AS quantity, l.unit, l.unit_price_minor,
  l.tax_rate_bps, l.net_minor, l.tax_minor, l.gross_minor, l.committed_released_minor, p.quantity::text AS ordered_qty,
  p.accepted_qty::text AS accepted_qty, p.invoiced_qty::text AS invoiced_qty
FROM invoice_lines l
JOIN purchase_order_lines p ON p.organization_id = l.organization_id AND p.id = l.purchase_order_line_id
WHERE l.organization_id = @organization_id AND l.invoice_id = @invoice_id ORDER BY l.position;
