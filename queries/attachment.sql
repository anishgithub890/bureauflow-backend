-- name: InsertAttachment :exec
INSERT INTO attachments (id, organization_id, requisition_id, purchase_order_id, goods_receipt_id, invoice_id, file_name, object_key, size_bytes, upload_expires_at, uploaded_by)
VALUES (@id, @organization_id, sqlc.narg(requisition_id), sqlc.narg(purchase_order_id), sqlc.narg(goods_receipt_id), sqlc.narg(invoice_id), @file_name, @object_key, @size_bytes, @upload_expires_at, @uploaded_by);

-- name: InsertJob :exec
INSERT INTO attachment_jobs (attachment_id, organization_id, available_at) VALUES (@attachment_id, @organization_id, @available_at);

-- name: CountAttachments :one
-- Exactly one of the document IDs is set.
SELECT count(*) FROM attachments WHERE organization_id = @organization_id
  AND (requisition_id = sqlc.narg(requisition_id) OR purchase_order_id = sqlc.narg(purchase_order_id)
    OR goods_receipt_id = sqlc.narg(goods_receipt_id) OR invoice_id = sqlc.narg(invoice_id));

-- name: ListAttachments :many
-- Either one attachment by its ID, or those of the one document that is set. Files that
-- were announced but not uploaded are visible to their uploader only.
SELECT a.id, a.requisition_id, a.purchase_order_id, a.goods_receipt_id, a.invoice_id, a.file_name, a.object_key, a.size_bytes,
  a.state, a.upload_expires_at, a.content_type, a.sha256, a.rejection_reason, a.uploaded_by, u.display_name AS uploaded_by_name, a.created_at
FROM attachments a JOIN users u ON u.id = a.uploaded_by
WHERE a.organization_id = @organization_id
  AND (a.id = sqlc.narg(id) OR a.requisition_id = sqlc.narg(requisition_id) OR a.purchase_order_id = sqlc.narg(purchase_order_id)
    OR a.goods_receipt_id = sqlc.narg(goods_receipt_id) OR a.invoice_id = sqlc.narg(invoice_id))
  AND (a.state <> 'PENDING_UPLOAD' OR a.uploaded_by = @viewer_id)
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (a.created_at, a.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY a.created_at DESC, a.id DESC LIMIT @row_limit;

-- name: MarkUploaded :execrows
UPDATE attachments SET state = 'QUARANTINED' WHERE organization_id = @organization_id AND id = @id AND state = 'PENDING_UPLOAD';

-- name: JobDueNow :exec
UPDATE attachment_jobs SET available_at = now() WHERE organization_id = @organization_id AND attachment_id = @attachment_id;

-- name: ClaimJob :one
-- Takes the oldest due job and hides it until the lease ends.
UPDATE attachment_jobs SET lease_token = @lease_token::uuid, attempts = attempts + 1,
  available_at = now() + make_interval(secs => @lease_seconds::float8)
WHERE attachment_id = (SELECT j.attachment_id FROM attachment_jobs j WHERE j.available_at <= now()
                       ORDER BY j.available_at, j.attachment_id LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING attachment_id, organization_id, attempts;

-- name: FileToProcess :one
SELECT file_name, object_key, state, upload_expires_at FROM attachments WHERE organization_id = @organization_id AND id = @id;

-- name: Decide :execrows
UPDATE attachments SET state = @state, checked_at = now(), size_bytes = COALESCE(sqlc.narg(size_bytes), size_bytes),
  content_type = sqlc.narg(content_type), sha256 = sqlc.narg(sha256), rejection_reason = sqlc.narg(rejection_reason)
WHERE organization_id = @organization_id AND id = @id AND state = 'QUARANTINED';

-- name: RescheduleJob :execrows
-- Counted attempts end in a rejection, so an outage must not add to them.
UPDATE attachment_jobs SET attempts = @attempts, lease_token = NULL, last_error = sqlc.narg(last_error), available_at = @available_at
WHERE attachment_id = @attachment_id AND lease_token = @lease_token::uuid;

-- name: ForgetUpload :execrows
-- Removes an announced file that was never uploaded, together with its job.
DELETE FROM attachments a WHERE a.organization_id = @organization_id AND a.id = @id AND a.state = 'PENDING_UPLOAD'
  AND EXISTS (SELECT 1 FROM attachment_jobs j WHERE j.attachment_id = a.id AND j.lease_token = @lease_token::uuid);

-- name: DeleteJob :execrows
DELETE FROM attachment_jobs WHERE attachment_id = @attachment_id AND lease_token = @lease_token::uuid;
