-- name: InsertWorkflow :exec
INSERT INTO workflows (id, organization_id, subject_type) VALUES (@id, @organization_id, @subject_type);

-- name: InsertVersion :exec
INSERT INTO workflow_versions (id, organization_id, workflow_id, version, created_by)
VALUES (@id, @organization_id, @workflow_id, @version, @created_by::uuid);

-- name: InsertStep :exec
INSERT INTO workflow_steps (id, organization_id, workflow_version_id, position, name, role_id)
SELECT @id::uuid, r.organization_id, @workflow_version_id::uuid, @position::smallint, @name::text, r.id
FROM roles r WHERE r.organization_id = @organization_id AND r.key = @role_key;

-- name: PublishVersion :exec
UPDATE workflow_versions SET published_at = now() WHERE organization_id = @organization_id AND id = @id;

-- name: CurrentVersions :many
-- The newest published version of each policy.
SELECT DISTINCT ON (w.id) w.id AS workflow_id, w.subject_type, v.id AS version_id, v.version
FROM workflows w
JOIN workflow_versions v ON v.organization_id = w.organization_id AND v.workflow_id = w.id AND v.published_at IS NOT NULL
WHERE w.organization_id = @organization_id
ORDER BY w.id, v.version DESC;

-- name: StepsOf :many
SELECT s.id, s.workflow_version_id, s.position, s.name, s.role_id, r.key AS role_key
FROM workflow_steps s JOIN roles r ON r.organization_id = s.organization_id AND r.id = s.role_id
WHERE s.organization_id = @organization_id AND s.workflow_version_id = ANY(@version_ids::uuid[])
ORDER BY s.workflow_version_id, s.position;

-- name: EligibleApprovers :many
-- Active members who hold the step's role now and whose approval right covers the project.
SELECT DISTINCT m.id
FROM memberships m
JOIN member_roles mr ON mr.organization_id = m.organization_id AND mr.membership_id = m.id AND mr.role_id = @role_id
JOIN role_permissions rp ON rp.organization_id = mr.organization_id AND rp.role_id = mr.role_id
  AND rp.permission_key = 'approval.decide'
WHERE m.organization_id = @organization_id AND m.status = 'ACTIVE' AND m.user_id <> ALL(@excluded_users::uuid[])
  AND (rp.scope = 'ORG' OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = m.organization_id
      AND pm.project_id = @project_id AND pm.membership_id = m.id))
ORDER BY m.id;

-- name: InsertInstance :exec
INSERT INTO workflow_instances (id, organization_id, workflow_version_id, requisition_id, purchase_order_id)
VALUES (@id, @organization_id, @workflow_version_id, @requisition_id, @purchase_order_id);

-- name: LockActiveInstance :one
SELECT id, workflow_version_id FROM workflow_instances
WHERE organization_id = @organization_id AND state = 'ACTIVE'
  AND (requisition_id = sqlc.narg(requisition_id) OR purchase_order_id = sqlc.narg(purchase_order_id))
FOR NO KEY UPDATE;

-- name: FinishInstance :exec
UPDATE workflow_instances SET state = @state, completed_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: InsertTask :exec
INSERT INTO approval_tasks (id, organization_id, workflow_instance_id, workflow_step_id)
VALUES (@id, @organization_id, @workflow_instance_id, @workflow_step_id);

-- name: InsertCandidates :exec
INSERT INTO approval_task_candidates (organization_id, approval_task_id, membership_id)
SELECT @organization_id::uuid, @approval_task_id::uuid, unnest(@membership_ids::uuid[]);

-- name: DeleteCandidates :exec
DELETE FROM approval_task_candidates WHERE organization_id = @organization_id AND approval_task_id = @approval_task_id;

-- name: SubjectOfTask :one
SELECT i.requisition_id, i.purchase_order_id FROM approval_tasks t
JOIN workflow_instances i ON i.organization_id = t.organization_id AND i.id = t.workflow_instance_id
WHERE t.organization_id = @organization_id AND t.id = @id;

-- name: LockTask :one
SELECT t.state, t.workflow_step_id FROM approval_tasks t
WHERE t.organization_id = @organization_id AND t.id = @id FOR NO KEY UPDATE;

-- name: SetTaskState :exec
UPDATE approval_tasks SET state = @state WHERE organization_id = @organization_id AND id = @id;

-- name: CancelPendingTask :exec
UPDATE approval_tasks SET state = 'CANCELLED'
WHERE organization_id = @organization_id AND workflow_instance_id = @workflow_instance_id AND state = 'PENDING';

-- name: InsertAction :exec
INSERT INTO approval_actions (id, organization_id, approval_task_id, decision, reason, actor_id)
VALUES (@id, @organization_id, @approval_task_id, @decision, sqlc.narg(reason), @actor_id);

-- name: CandidatesOf :many
SELECT c.approval_task_id, c.membership_id, u.id AS user_id, u.display_name
FROM approval_task_candidates c
JOIN memberships m ON m.organization_id = c.organization_id AND m.id = c.membership_id
JOIN users u ON u.id = m.user_id
WHERE c.organization_id = @organization_id AND c.approval_task_id = ANY(@task_ids::uuid[])
ORDER BY u.display_name, u.id;

-- name: ListTasks :many
-- candidate selects one member's inbox; assigned_to hides projects they have since left.
-- CASE instead of COALESCE: with row-level security, only CASE lets the join use an index.
SELECT t.id, t.state, t.created_at, s.name AS step_name, i.requisition_id, i.purchase_order_id,
  r.number AS requisition_number, po.number AS order_number, COALESCE(po.gross_minor, r.gross_minor)::bigint AS gross_minor,
  a.actor_id, u.display_name AS actor_name, a.reason, a.created_at AS decided_at
FROM approval_tasks t
JOIN workflow_steps s ON s.organization_id = t.organization_id AND s.id = t.workflow_step_id
JOIN workflow_instances i ON i.organization_id = t.organization_id AND i.id = t.workflow_instance_id
LEFT JOIN purchase_orders po ON po.organization_id = i.organization_id AND po.id = i.purchase_order_id
JOIN requisitions r ON r.organization_id = i.organization_id AND r.id = CASE WHEN i.requisition_id IS NULL THEN po.requisition_id ELSE i.requisition_id END
LEFT JOIN approval_actions a ON a.organization_id = t.organization_id AND a.approval_task_id = t.id
LEFT JOIN users u ON u.id = a.actor_id
WHERE t.organization_id = @organization_id
  AND (sqlc.narg(id)::uuid IS NULL OR t.id = sqlc.narg(id))
  AND (sqlc.narg(requisition_id)::uuid IS NULL OR i.requisition_id = sqlc.narg(requisition_id))
  AND (sqlc.narg(purchase_order_id)::uuid IS NULL OR i.purchase_order_id = sqlc.narg(purchase_order_id))
  AND (sqlc.narg(state)::text IS NULL OR t.state = sqlc.narg(state))
  AND (sqlc.narg(candidate)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM approval_task_candidates c WHERE c.organization_id = t.organization_id
      AND c.approval_task_id = t.id AND c.membership_id = sqlc.narg(candidate)))
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = r.organization_id
      AND pm.project_id = r.project_id AND pm.membership_id = sqlc.narg(assigned_to)))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (t.created_at, t.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY t.created_at DESC, t.id DESC LIMIT @row_limit;
