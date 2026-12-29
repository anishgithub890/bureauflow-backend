-- name: InsertAuditLog :exec
INSERT INTO audit_logs (id, organization_id, actor_id, action, entity_type, entity_id, correlation_id, before, after)
VALUES (@id, @organization_id, @actor_id, @action, @entity_type, @entity_id, @correlation_id, @before, @after);

-- name: ListAuditLogs :many
SELECT a.id, a.actor_id, u.display_name AS actor_name, a.action, a.entity_type, a.entity_id, a.correlation_id,
  a.before, a.after, a.created_at
FROM audit_logs a LEFT JOIN users u ON u.id = a.actor_id
WHERE a.organization_id = @organization_id
  AND (sqlc.narg(entity_id)::uuid IS NULL OR a.entity_id = sqlc.narg(entity_id))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (a.created_at, a.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY a.created_at DESC, a.id DESC LIMIT @row_limit;
