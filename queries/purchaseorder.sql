-- name: LiveOrderExists :one
SELECT EXISTS (SELECT 1 FROM purchase_orders
  WHERE organization_id = @organization_id AND requisition_id = @requisition_id AND state <> 'CANCELLED');

-- name: QuotationRequisition :one
SELECT requisition_id FROM quotations WHERE organization_id = @organization_id AND id = @id;

-- name: SelectedQuotation :one
-- The quotation with its newest selection, if it is the selected one.
SELECT q.supplier_id, q.delivery_date, q.net_minor, q.tax_minor, q.gross_minor, s.id AS selection_id
FROM quotations q
JOIN quotation_selections s ON s.organization_id = q.organization_id AND s.quotation_id = q.id
WHERE q.organization_id = @organization_id AND q.id = @id AND q.state = 'SELECTED'
ORDER BY s.created_at DESC, s.id DESC LIMIT 1;

-- name: SiteOfRequisition :one
SELECT s.name, s.address FROM requisitions r
JOIN sites s ON s.organization_id = r.organization_id AND s.id = r.site_id
WHERE r.organization_id = @organization_id AND r.id = @requisition_id;

-- name: InsertOrder :exec
INSERT INTO purchase_orders (id, organization_id, requisition_id, selection_id, supplier_id, budget_id, delivery_date,
  delivery_address, notes, net_minor, tax_minor, gross_minor, created_by)
VALUES (@id, @organization_id, @requisition_id, @selection_id, @supplier_id, @budget_id, @delivery_date,
  @delivery_address, @notes, @net_minor, @tax_minor, @gross_minor, @created_by);

-- name: CopyLines :execrows
INSERT INTO purchase_order_lines (id, organization_id, purchase_order_id, position, kind, requisition_line_id,
  description, unit, quantity, unit_price_minor, tax_rate_bps, net_minor, tax_minor, gross_minor)
SELECT uuidv7(), l.organization_id, @purchase_order_id::uuid, l.position, l.kind, l.requisition_line_id,
  l.description, l.unit, l.quantity, l.unit_price_minor, l.tax_rate_bps, l.net_minor, l.tax_minor, l.gross_minor
FROM quotation_lines l WHERE l.organization_id = @organization_id AND l.quotation_id = @quotation_id;

-- name: ListOrders :many
-- assigned_to limits the result to one member's projects; NULL returns all.
SELECT po.id, po.number, po.state, po.requisition_id, r.number AS requisition_number, r.project_id, sel.quotation_id,
  po.supplier_id, s.name AS supplier_name, po.delivery_date, po.delivery_address, po.notes, po.net_minor, po.tax_minor,
  po.gross_minor, po.created_by, c.display_name AS created_by_name, po.issued_by, i.display_name AS issued_by_name,
  po.issued_at, po.issued_details, po.version, po.created_at
FROM purchase_orders po
JOIN requisitions r ON r.organization_id = po.organization_id AND r.id = po.requisition_id
JOIN quotation_selections sel ON sel.organization_id = po.organization_id AND sel.id = po.selection_id
JOIN suppliers s ON s.organization_id = po.organization_id AND s.id = po.supplier_id
JOIN users c ON c.id = po.created_by
LEFT JOIN users i ON i.id = po.issued_by
WHERE po.organization_id = @organization_id
  AND (sqlc.narg(id)::uuid IS NULL OR po.id = sqlc.narg(id))
  AND (sqlc.narg(state)::text IS NULL OR po.state = sqlc.narg(state))
  AND (sqlc.narg(project_id)::uuid IS NULL OR r.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(supplier_id)::uuid IS NULL OR po.supplier_id = sqlc.narg(supplier_id))
  AND (sqlc.narg(requisition_id)::uuid IS NULL OR po.requisition_id = sqlc.narg(requisition_id))
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
      AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to)))
  AND (sqlc.narg(search)::text IS NULL OR strpos(lower(concat_ws(chr(10), po.number, r.number, s.name)), lower(sqlc.narg(search))) > 0)
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (po.created_at, po.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY po.created_at DESC, po.id DESC LIMIT @row_limit;

-- name: LinesOf :many
SELECT id, position, kind, requisition_line_id, description, unit, quantity::text AS quantity, unit_price_minor,
  tax_rate_bps, net_minor, tax_minor, gross_minor, accepted_qty::text AS accepted_qty,
  short_closed_qty::text AS short_closed_qty, invoiced_qty::text AS invoiced_qty
FROM purchase_order_lines WHERE organization_id = @organization_id AND purchase_order_id = @purchase_order_id ORDER BY position;

-- name: RequisitionOf :one
SELECT requisition_id FROM purchase_orders WHERE organization_id = @organization_id AND id = @id;

-- name: OrderVisible :one
SELECT EXISTS (
  SELECT 1 FROM purchase_orders po JOIN requisitions r ON r.organization_id = po.organization_id AND r.id = po.requisition_id
  WHERE po.organization_id = @organization_id AND po.id = @id
    AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
        AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to))));

-- name: LockLines :many
SELECT id, position, description, unit, quantity::text AS quantity, unit_price_minor, tax_rate_bps,
  accepted_qty::text AS accepted_qty, short_closed_qty::text AS short_closed_qty, invoiced_qty::text AS invoiced_qty,
  committed_minor
FROM purchase_order_lines WHERE organization_id = @organization_id AND purchase_order_id = @purchase_order_id
ORDER BY id FOR NO KEY UPDATE;

-- name: SaveLine :exec
UPDATE purchase_order_lines SET accepted_qty = @accepted_qty::text::numeric, short_closed_qty = @short_closed_qty::text::numeric,
  invoiced_qty = @invoiced_qty::text::numeric, committed_minor = @committed_minor
WHERE organization_id = @organization_id AND id = @id;

-- name: InsertShortClose :exec
INSERT INTO po_short_closes (id, organization_id, purchase_order_id, reason, actor_id)
VALUES (@id, @organization_id, @purchase_order_id, @reason, @actor_id);

-- name: LockOrder :one
-- assigned_to limits it to one member's projects; NULL accepts any project.
SELECT po.id, po.state, po.requisition_id, po.supplier_id, po.budget_id, po.delivery_date, po.delivery_address, po.notes,
  po.gross_minor, po.created_by, po.version, r.project_id, r.requester_id, sel.selected_by
FROM purchase_orders po
JOIN requisitions r ON r.organization_id = po.organization_id AND r.id = po.requisition_id
JOIN quotation_selections sel ON sel.organization_id = po.organization_id AND sel.id = po.selection_id
WHERE po.organization_id = @organization_id AND po.id = @id
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
      AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to)))
FOR NO KEY UPDATE OF po;

-- name: UpdateDraft :exec
UPDATE purchase_orders SET delivery_date = @delivery_date, delivery_address = @delivery_address, notes = @notes,
  version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: SetState :exec
UPDATE purchase_orders SET state = @state, version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: PrintedDetails :one
-- Buyer and supplier exactly as they are now, to be fixed on the order.
SELECT COALESCE(NULLIF(o.legal_name, ''), o.name)::text AS buyer_name, o.address AS buyer_address, o.tax_number AS buyer_tax_number,
  s.code, s.name, s.contact_name, s.email, s.phone, s.address, s.tax_number, s.payment_terms
FROM organizations o JOIN suppliers s ON s.organization_id = o.id
WHERE o.id = @organization_id AND s.id = @supplier_id;

-- name: MarkIssued :exec
UPDATE purchase_orders SET state = 'ISSUED', number = @number::text, issued_by = @issued_by::uuid, issued_at = now(),
  issued_details = @issued_details, version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: CommitLines :exec
UPDATE purchase_order_lines SET committed_minor = gross_minor
WHERE organization_id = @organization_id AND purchase_order_id = @purchase_order_id;
