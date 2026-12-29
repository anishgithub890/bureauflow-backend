-- name: InsertBudget :exec
INSERT INTO budgets (id, organization_id, project_id, cost_category_id)
VALUES (@id, @organization_id, @project_id, @cost_category_id);

-- name: ListBudgets :many
-- assigned_to limits the result to one member's projects; NULL returns all.
SELECT b.id, b.project_id, b.cost_category_id, b.allocated_minor, b.reserved_minor, b.committed_minor, b.spent_minor, b.created_at
FROM budgets b
WHERE b.organization_id = @organization_id
  AND (sqlc.narg(id)::uuid IS NULL OR b.id = sqlc.narg(id))
  AND (sqlc.narg(project_id)::uuid IS NULL OR b.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = b.organization_id
      AND pm.project_id = b.project_id AND pm.membership_id = sqlc.narg(assigned_to)))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (b.created_at, b.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY b.created_at DESC, b.id DESC LIMIT @row_limit;

-- name: FindActiveBudget :one
SELECT id FROM budgets
WHERE organization_id = @organization_id AND project_id = @project_id
  AND cost_category_id = @cost_category_id AND currency = 'AED' AND is_active;

-- name: QueueForBudget :exec
-- A fair line in front of the row lock, which alone would let newcomers overtake.
SELECT pg_advisory_xact_lock(hashtextextended(@id::uuid::text, 0));

-- name: LockBudget :one
SELECT allocated_minor, (allocated_minor - reserved_minor - committed_minor - spent_minor)::bigint AS available_minor
FROM budgets WHERE organization_id = @organization_id AND id = @id FOR NO KEY UPDATE;

-- name: InsertMovement :exec
INSERT INTO budget_movements (id, organization_id, budget_id, movement_type, source_type, source_id, requisition_id,
  allocated_delta, reserved_delta, committed_delta, spent_delta, actor_id)
VALUES (@id, @organization_id, @budget_id, @movement_type, @source_type, @source_id, @requisition_id,
  @allocated_delta, @reserved_delta, @committed_delta, @spent_delta, @actor_id);

-- name: ListMovements :many
SELECT m.id, m.movement_type, m.source_type, m.source_id, m.allocated_delta, m.reserved_delta,
  m.committed_delta, m.spent_delta, m.actor_id, u.display_name AS actor_name, m.created_at
FROM budget_movements m JOIN users u ON u.id = m.actor_id
WHERE m.organization_id = @organization_id AND m.budget_id = @budget_id
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (m.created_at, m.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY m.created_at DESC, m.id DESC LIMIT @row_limit;

-- name: InsertAdjustment :exec
INSERT INTO budget_adjustments (id, organization_id, budget_id, amount_minor, reason, proposed_by)
VALUES (@id, @organization_id, @budget_id, @amount_minor, @reason, @proposed_by);

-- name: LockAdjustment :one
SELECT id, budget_id, amount_minor, state, proposed_by FROM budget_adjustments
WHERE organization_id = @organization_id AND id = @id FOR NO KEY UPDATE;

-- name: DecideAdjustment :exec
UPDATE budget_adjustments
SET state = @state, decided_by = @decided_by::uuid, decision_reason = sqlc.narg(decision_reason), decided_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: ListAdjustments :many
SELECT a.id, a.budget_id, a.amount_minor, a.reason, a.state, a.proposed_by, p.display_name AS proposed_by_name,
  a.decided_by, d.display_name AS decided_by_name, a.decision_reason, a.created_at
FROM budget_adjustments a
JOIN users p ON p.id = a.proposed_by
LEFT JOIN users d ON d.id = a.decided_by
WHERE a.organization_id = @organization_id
  AND (sqlc.narg(id)::uuid IS NULL OR a.id = sqlc.narg(id))
  AND (sqlc.narg(budget_id)::uuid IS NULL OR a.budget_id = sqlc.narg(budget_id))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (a.created_at, a.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY a.created_at DESC, a.id DESC LIMIT @row_limit;
