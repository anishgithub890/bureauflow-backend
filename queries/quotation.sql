-- name: InsertQuotation :exec
INSERT INTO quotations (id, organization_id, requisition_id, supplier_id, reference, valid_until, delivery_date, terms,
  net_minor, tax_minor, gross_minor, created_by)
VALUES (@id, @organization_id, @requisition_id, @supplier_id, @reference, @valid_until, @delivery_date, @terms,
  @net_minor, @tax_minor, @gross_minor, @created_by);

-- name: InsertLine :exec
INSERT INTO quotation_lines (id, organization_id, quotation_id, position, kind, requisition_line_id, description, unit,
  quantity, unit_price_minor, tax_rate_bps, net_minor, tax_minor, gross_minor)
VALUES (@id, @organization_id, @quotation_id, @position, @kind, @requisition_line_id, @description, @unit,
  @quantity::text::numeric, @unit_price_minor, @tax_rate_bps, @net_minor, @tax_minor, @gross_minor);

-- name: DeleteLines :exec
DELETE FROM quotation_lines WHERE organization_id = @organization_id AND quotation_id = @quotation_id;

-- name: LinesOf :many
SELECT id, quotation_id, position, kind, requisition_line_id, description, unit, quantity::text AS quantity,
  unit_price_minor, tax_rate_bps, net_minor, tax_minor, gross_minor
FROM quotation_lines WHERE organization_id = @organization_id AND quotation_id = ANY(@quotation_ids::uuid[])
ORDER BY quotation_id, position;

-- name: RequisitionLines :many
SELECT id, description, unit, quantity::text AS quantity FROM requisition_lines
WHERE organization_id = @organization_id AND requisition_id = @requisition_id ORDER BY position;

-- name: RequisitionVisible :one
-- assigned_to limits the answer to one member's projects; NULL accepts any project.
SELECT EXISTS (
  SELECT 1 FROM requisitions r WHERE r.organization_id = @organization_id AND r.id = @id
    AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
        AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to))));

-- name: ListQuotations :many
SELECT q.id, q.requisition_id, q.supplier_id, s.name AS supplier_name, q.reference, q.state, q.valid_until, q.delivery_date,
  q.terms, q.net_minor, q.tax_minor, q.gross_minor, q.created_by, u.display_name AS created_by_name, q.recorded_at,
  q.version, q.created_at
FROM quotations q
JOIN requisitions r ON r.organization_id = q.organization_id AND r.id = q.requisition_id
JOIN suppliers s ON s.organization_id = q.organization_id AND s.id = q.supplier_id
JOIN users u ON u.id = q.created_by
WHERE q.organization_id = @organization_id
  AND (sqlc.narg(id)::uuid IS NULL OR q.id = sqlc.narg(id))
  AND (sqlc.narg(requisition_id)::uuid IS NULL OR q.requisition_id = sqlc.narg(requisition_id))
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
      AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to)))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (q.created_at, q.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY q.created_at DESC, q.id DESC LIMIT @row_limit;

-- name: CurrentSelections :many
SELECT DISTINCT ON (s.quotation_id) s.quotation_id, s.reason, s.selected_by, u.display_name AS selected_by_name, s.created_at
FROM quotation_selections s JOIN users u ON u.id = s.selected_by
WHERE s.organization_id = @organization_id AND s.quotation_id = ANY(@quotation_ids::uuid[])
ORDER BY s.quotation_id, s.created_at DESC, s.id DESC;

-- name: RequisitionOf :one
SELECT requisition_id FROM quotations WHERE organization_id = @organization_id AND id = @id;

-- name: LockQuotation :one
-- A quotation is valid through its last day in the organization's own time zone.
SELECT q.id, q.supplier_id, q.reference, q.state, q.valid_until, q.delivery_date, q.terms, q.net_minor, q.tax_minor,
  q.gross_minor, q.version,
  COALESCE(q.valid_until < (now() AT TIME ZONE o.display_timezone)::date, false)::boolean AS is_expired
FROM quotations q JOIN organizations o ON o.id = q.organization_id
WHERE q.organization_id = @organization_id AND q.id = @id FOR NO KEY UPDATE OF q;

-- name: UpdateDraft :exec
UPDATE quotations SET supplier_id = @supplier_id, reference = @reference, valid_until = @valid_until,
  delivery_date = @delivery_date, terms = @terms, net_minor = @net_minor, tax_minor = @tax_minor,
  gross_minor = @gross_minor, version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: MarkRecorded :exec
UPDATE quotations SET state = 'RECORDED', recorded_at = now(), version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: Deselect :exec
UPDATE quotations SET state = 'NOT_SELECTED', version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND requisition_id = @requisition_id AND state = 'SELECTED';

-- name: MarkSelected :exec
UPDATE quotations SET state = 'SELECTED', version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: InsertSelection :exec
INSERT INTO quotation_selections (id, organization_id, requisition_id, quotation_id, reason, selected_by)
VALUES (@id, @organization_id, @requisition_id, @quotation_id, @reason, @selected_by);
