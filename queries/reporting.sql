-- name: LimitDuration :exec
SELECT set_config('statement_timeout', @timeout::text, true);

-- name: BudgetFigures :one
SELECT COALESCE(sum(b.allocated_minor), 0)::bigint AS allocated, COALESCE(sum(b.reserved_minor), 0)::bigint AS reserved,
  COALESCE(sum(b.committed_minor), 0)::bigint AS committed, COALESCE(sum(b.spent_minor), 0)::bigint AS spent
FROM budgets b
WHERE b.organization_id = @organization_id
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = b.organization_id
      AND pm.project_id = b.project_id AND pm.membership_id = sqlc.narg(assigned_to)));

-- name: RequestFigures :one
-- owner limits the result to one user's own; assigned_to widens that to their projects.
-- The minutes are 0 if nothing was approved.
SELECT count(*) FILTER (WHERE r.state = 'IN_REVIEW')::int AS in_review,
  count(minutes)::int AS approved,
  COALESCE(avg(minutes), 0)::float8 AS average_minutes,
  COALESCE(percentile_disc(0.5) WITHIN GROUP (ORDER BY minutes), 0)::float8 AS median_minutes,
  COALESCE(percentile_disc(0.9) WITHIN GROUP (ORDER BY minutes), 0)::float8 AS p90_minutes
FROM requisitions r
LEFT JOIN LATERAL (
  SELECT extract(epoch FROM i.completed_at - r.submitted_at) / 60 AS minutes FROM workflow_instances i
  WHERE i.organization_id = r.organization_id AND i.requisition_id = r.id AND i.state = 'APPROVED'
    AND i.completed_at > now() - interval '90 days'
) approval ON true
WHERE r.organization_id = @organization_id
  AND (sqlc.narg(owner)::uuid IS NULL OR r.requester_id = sqlc.narg(owner) OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
      AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to)::uuid));

-- name: OrderFigures :one
SELECT count(DISTINCT po.id)::int AS open_orders, COALESCE(sum(l.committed_minor), 0)::bigint AS committed
FROM purchase_orders po
JOIN requisitions r ON r.organization_id = po.organization_id AND r.id = po.requisition_id
JOIN purchase_order_lines l ON l.organization_id = po.organization_id AND l.purchase_order_id = po.id
WHERE po.organization_id = @organization_id AND po.state IN ('ISSUED','PARTIALLY_RECEIVED','RECEIVED')
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
      AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to)));

-- name: InvoiceExceptions :one
SELECT count(*)::int FROM invoices i
JOIN purchase_orders po ON po.organization_id = i.organization_id AND po.id = i.purchase_order_id
JOIN requisitions r ON r.organization_id = po.organization_id AND r.id = po.requisition_id
WHERE i.organization_id = @organization_id AND i.state = 'EXCEPTION'
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
      AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to)));

-- name: SpendRows :many
SELECT b.id, b.project_id, p.code AS project_code, p.name AS project_name, b.cost_category_id, c.name AS category_name,
  b.allocated_minor, b.reserved_minor, b.committed_minor, b.spent_minor
FROM budgets b
JOIN projects p ON p.organization_id = b.organization_id AND p.id = b.project_id
JOIN cost_categories c ON c.organization_id = b.organization_id AND c.id = b.cost_category_id
WHERE b.organization_id = @organization_id
  AND (sqlc.narg(project_id)::uuid IS NULL OR b.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = b.organization_id
      AND pm.project_id = b.project_id AND pm.membership_id = sqlc.narg(assigned_to)))
ORDER BY p.code, c.name, b.id LIMIT @row_limit;

-- name: OverdueRows :many
-- total counts the whole rule, even if row_limit cuts the list. Oldest first.
SELECT o.subject_type, o.subject_id, o.requisition_number, o.order_number, o.project_id, p.code AS project_code,
  o.due_date::date AS due_date, o.days_late::int AS days_late, count(*) OVER ()::int AS total
FROM overdue_items o JOIN projects p ON p.organization_id = o.organization_id AND p.id = o.project_id
WHERE o.organization_id = @organization_id AND o.rule = @rule::text
  AND (sqlc.narg(project_id)::uuid IS NULL OR o.project_id = sqlc.narg(project_id))
  AND app.member_can(@membership_id::uuid, CASE o.subject_type WHEN 'REQUISITION' THEN 'requisition.read' ELSE 'po.read' END,
    o.project_id, CASE o.subject_type WHEN 'REQUISITION' THEN o.requester_id END)
ORDER BY o.due_date, o.subject_id LIMIT @row_limit;
