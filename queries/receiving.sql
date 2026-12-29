-- name: InsertReceipt :exec
INSERT INTO goods_receipts (id, organization_id, purchase_order_id, received_on, delivery_note, remarks, received_by)
VALUES (@id, @organization_id, @purchase_order_id, @received_on, @delivery_note, @remarks, @received_by);

-- name: InsertLine :exec
INSERT INTO goods_receipt_lines (id, organization_id, purchase_order_id, goods_receipt_id, purchase_order_line_id,
  accepted_qty, rejected_qty, rejection_reason)
VALUES (@id, @organization_id, @purchase_order_id, @goods_receipt_id, @purchase_order_line_id,
  @accepted_qty::text::numeric, @rejected_qty::text::numeric, @rejection_reason);

-- name: DeleteLines :exec
DELETE FROM goods_receipt_lines WHERE organization_id = @organization_id AND goods_receipt_id = @goods_receipt_id;

-- name: OrderOf :one
SELECT purchase_order_id FROM goods_receipts WHERE organization_id = @organization_id AND id = @id;

-- name: LockReceipt :one
SELECT id, state, received_on, delivery_note, remarks, version FROM goods_receipts
WHERE organization_id = @organization_id AND id = @id FOR NO KEY UPDATE;

-- name: UpdateDraft :exec
UPDATE goods_receipts SET received_on = @received_on, delivery_note = @delivery_note, remarks = @remarks,
  version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: MarkPosted :exec
UPDATE goods_receipts SET state = 'POSTED', number = @number::text, posted_at = now(), version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: MarkReversed :exec
UPDATE goods_receipts SET state = 'REVERSED', reversal_reason = @reason::text, reversed_by = @reversed_by::uuid, reversed_at = now(),
  version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: ListReceipts :many
-- assigned_to limits the result to one member's projects; NULL returns all.
SELECT g.id, g.number, g.purchase_order_id, g.state, g.received_on, g.delivery_note, g.remarks, g.received_by,
  u.display_name AS received_by_name, g.posted_at, g.reversal_reason, g.reversed_by, v.display_name AS reversed_by_name,
  g.reversed_at, g.version, g.created_at
FROM goods_receipts g
JOIN purchase_orders po ON po.organization_id = g.organization_id AND po.id = g.purchase_order_id
JOIN requisitions r ON r.organization_id = po.organization_id AND r.id = po.requisition_id
JOIN users u ON u.id = g.received_by
LEFT JOIN users v ON v.id = g.reversed_by
WHERE g.organization_id = @organization_id
  AND (sqlc.narg(id)::uuid IS NULL OR g.id = sqlc.narg(id))
  AND (sqlc.narg(purchase_order_id)::uuid IS NULL OR g.purchase_order_id = sqlc.narg(purchase_order_id))
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
      AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to)))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (g.created_at, g.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY g.created_at DESC, g.id DESC LIMIT @row_limit;

-- name: LinesOf :many
SELECT l.id, l.goods_receipt_id, l.purchase_order_line_id, p.position, p.description, p.unit,
  l.accepted_qty::text AS accepted_qty, l.rejected_qty::text AS rejected_qty, l.rejection_reason,
  (l.allocated_qty > 0)::boolean AS is_allocated
FROM goods_receipt_lines l
JOIN purchase_order_lines p ON p.organization_id = l.organization_id AND p.id = l.purchase_order_line_id
WHERE l.organization_id = @organization_id AND l.goods_receipt_id = ANY(@receipt_ids::uuid[])
ORDER BY l.goods_receipt_id, p.position;

-- name: LockFreeGoods :many
-- Accepted goods of an order that no authorized invoice uses yet, oldest receipt first.
SELECT l.id, l.purchase_order_line_id, (l.accepted_qty - l.allocated_qty)::text AS free_qty
FROM goods_receipt_lines l
JOIN goods_receipts g ON g.organization_id = l.organization_id AND g.id = l.goods_receipt_id
WHERE l.organization_id = @organization_id AND l.purchase_order_id = @purchase_order_id
  AND g.state = 'POSTED' AND l.accepted_qty > l.allocated_qty
ORDER BY g.posted_at, g.id, l.id FOR NO KEY UPDATE OF l;

-- name: ChangeAllocated :exec
UPDATE goods_receipt_lines SET allocated_qty = allocated_qty + @change::text::numeric
WHERE organization_id = @organization_id AND id = @id;
