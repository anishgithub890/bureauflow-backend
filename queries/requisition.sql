-- name: InsertRequisition :exec
INSERT INTO requisitions (id, organization_id, project_id, site_id, cost_category_id, requester_id,
  required_date, justification, net_minor, tax_minor, gross_minor)
VALUES (@id, @organization_id, @project_id, @site_id, @cost_category_id, @requester_id,
  @required_date, @justification, @net_minor, @tax_minor, @gross_minor);

-- name: InsertLine :exec
INSERT INTO requisition_lines (id, organization_id, requisition_id, position, description, unit, quantity,
  unit_price_minor, tax_rate_bps, net_minor, tax_minor, gross_minor)
VALUES (@id, @organization_id, @requisition_id, @position, @description, @unit, @quantity::text::numeric,
  @unit_price_minor, @tax_rate_bps, @net_minor, @tax_minor, @gross_minor);

-- name: DeleteLines :exec
DELETE FROM requisition_lines WHERE organization_id = @organization_id AND requisition_id = @requisition_id;

-- name: LinesOf :many
SELECT id, position, description, unit, quantity::text AS quantity, unit_price_minor, tax_rate_bps, net_minor, tax_minor, gross_minor
FROM requisition_lines WHERE organization_id = @organization_id AND requisition_id = @requisition_id ORDER BY position;

-- name: ListRequisitions :many
-- owner limits the result to one user's own; assigned_to widens that to their projects.
-- With both NULL every requisition of the tenant is returned.
SELECT r.id, r.number, r.state, r.project_id, r.site_id, r.cost_category_id, r.requester_id, u.display_name AS requester_name,
  r.required_date, r.justification, r.net_minor, r.tax_minor, r.gross_minor, r.version, r.created_at, r.submitted_at
FROM requisitions r JOIN users u ON u.id = r.requester_id
WHERE r.organization_id = @organization_id
  AND (sqlc.narg(id)::uuid IS NULL OR r.id = sqlc.narg(id))
  AND (sqlc.narg(state)::text IS NULL OR r.state = sqlc.narg(state))
  AND (sqlc.narg(project_id)::uuid IS NULL OR r.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(owner)::uuid IS NULL OR r.requester_id = sqlc.narg(owner) OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
      AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to)::uuid))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (r.created_at, r.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY r.created_at DESC, r.id DESC LIMIT @row_limit;

-- name: LockRequisition :one
SELECT id, number, state, project_id, site_id, cost_category_id, budget_id, requester_id, required_date, justification,
  net_minor, tax_minor, gross_minor, reserved_minor, version
FROM requisitions WHERE organization_id = @organization_id AND id = @id FOR NO KEY UPDATE;

-- name: UpdateDraft :exec
UPDATE requisitions SET project_id = @project_id, site_id = @site_id, cost_category_id = @cost_category_id,
  required_date = @required_date, justification = @justification, net_minor = @net_minor, tax_minor = @tax_minor,
  gross_minor = @gross_minor, version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: MarkSubmitted :exec
UPDATE requisitions SET state = 'IN_REVIEW', number = @number::text, budget_id = @budget_id::uuid,
  submitted_at = now(), version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: SetState :exec
UPDATE requisitions SET state = @state, version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: NextNumber :one
-- The year follows the organization's own time zone.
INSERT INTO document_counters (organization_id, document_type, year, last_value)
SELECT o.id, 'REQUISITION', extract(year FROM now() AT TIME ZONE o.display_timezone)::smallint, 1
FROM organizations o WHERE o.id = @organization_id
ON CONFLICT (organization_id, document_type, year) DO UPDATE SET last_value = document_counters.last_value + 1
RETURNING year, last_value;
