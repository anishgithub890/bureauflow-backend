-- name: InsertComment :one
INSERT INTO comments (id, organization_id, requisition_id, purchase_order_id, invoice_id, body, author_id)
VALUES (@id, @organization_id, sqlc.narg(requisition_id), sqlc.narg(purchase_order_id), sqlc.narg(invoice_id), @body, @author_id)
RETURNING created_at;

-- name: ListComments :many
-- Exactly one of the three document IDs is set.
SELECT c.id, c.body, c.author_id, u.display_name AS author_name, c.created_at
FROM comments c JOIN users u ON u.id = c.author_id
WHERE c.organization_id = @organization_id
  AND (c.requisition_id = sqlc.narg(requisition_id) OR c.purchase_order_id = sqlc.narg(purchase_order_id) OR c.invoice_id = sqlc.narg(invoice_id))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (c.created_at, c.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY c.created_at DESC, c.id DESC LIMIT @row_limit;

-- name: UserName :one
SELECT display_name FROM users WHERE id = @id;

-- name: Timeline :many
-- The history of a document and of its approval tasks, receipts, payments and files. Only named
-- fields leave the audit entries, never amounts. Missing texts are empty.
WITH parts AS (
  SELECT @document_id::uuid AS id
  UNION ALL
  SELECT t.id FROM approval_tasks t
  JOIN workflow_instances i ON i.organization_id = t.organization_id AND i.id = t.workflow_instance_id
  WHERE t.organization_id = @organization_id AND (i.requisition_id = @document_id::uuid OR i.purchase_order_id = @document_id::uuid)
  UNION ALL
  SELECT g.id FROM goods_receipts g WHERE g.organization_id = @organization_id AND g.purchase_order_id = @document_id::uuid
  UNION ALL
  SELECT p.id FROM payment_records p WHERE p.organization_id = @organization_id AND p.invoice_id = @document_id::uuid
  UNION ALL
  SELECT f.id FROM attachments f
  LEFT JOIN goods_receipts g ON g.organization_id = f.organization_id AND g.id = f.goods_receipt_id
  WHERE f.organization_id = @organization_id AND (f.requisition_id = @document_id::uuid OR f.purchase_order_id = @document_id::uuid OR f.invoice_id = @document_id::uuid OR g.purchase_order_id = @document_id::uuid)
)
SELECT a.id, a.action, a.entity_type, a.entity_id, a.actor_id, u.display_name AS actor_name, a.created_at,
  COALESCE(a.after ->> 'step', '')::text AS step, COALESCE(a.after ->> 'decision', '')::text AS decision,
  COALESCE(d.reason, a.after ->> 'reason', '')::text AS reason, COALESCE(a.after ->> 'file_name', '')::text AS file_name
FROM audit_logs a
JOIN parts ON parts.id = a.entity_id
LEFT JOIN users u ON u.id = a.actor_id
LEFT JOIN approval_actions d ON d.organization_id = a.organization_id AND d.approval_task_id = a.entity_id AND a.action = 'approval_task.decide'
WHERE a.organization_id = @organization_id
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (a.created_at, a.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY a.created_at DESC, a.id DESC LIMIT @row_limit;
