-- name: InsertPayment :exec
INSERT INTO payment_records (id, organization_id, invoice_id, amount_minor, paid_on, reference, recorded_by)
VALUES (@id, @organization_id, @invoice_id, @amount_minor, @paid_on, @reference, @recorded_by);

-- name: InvoiceOf :one
SELECT invoice_id FROM payment_records WHERE organization_id = @organization_id AND id = @id;

-- name: LockPayment :one
SELECT id, state, amount_minor FROM payment_records WHERE organization_id = @organization_id AND id = @id FOR NO KEY UPDATE;

-- name: MarkReversed :exec
UPDATE payment_records SET state = 'REVERSED', reversal_reason = @reason::text, reversed_by = @reversed_by::uuid, reversed_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: ListPayments :many
SELECT p.id, p.invoice_id, p.state, p.amount_minor, p.paid_on, p.reference, p.recorded_by, u.display_name AS recorded_by_name,
  p.reversal_reason, p.reversed_by, v.display_name AS reversed_by_name, p.reversed_at, p.created_at
FROM payment_records p JOIN users u ON u.id = p.recorded_by LEFT JOIN users v ON v.id = p.reversed_by
WHERE p.organization_id = @organization_id
  AND (sqlc.narg(id)::uuid IS NULL OR p.id = sqlc.narg(id))
  AND (sqlc.narg(invoice_id)::uuid IS NULL OR p.invoice_id = sqlc.narg(invoice_id))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (p.created_at, p.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY p.created_at DESC, p.id DESC LIMIT @row_limit;
