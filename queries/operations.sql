-- name: Backlog :one
-- What waits in the queues of the worker. The times are zero if nothing waits.
SELECT
  (SELECT count(*) FROM outbox_events WHERE state = 'PENDING') AS events_waiting,
  (SELECT COALESCE(extract(epoch FROM now() - min(created_at)), 0) FROM outbox_events WHERE state = 'PENDING')::float8 AS events_oldest,
  (SELECT count(*) FROM outbox_events WHERE state = 'DEAD') AS events_dead,
  (SELECT count(*) FROM email_deliveries WHERE state = 'PENDING') AS emails_waiting,
  (SELECT COALESCE(extract(epoch FROM now() - min(created_at)), 0) FROM email_deliveries WHERE state = 'PENDING')::float8 AS emails_oldest,
  (SELECT count(*) FROM email_deliveries WHERE state = 'DEAD') AS emails_dead,
  (SELECT f.waiting FROM app.files_waiting() f)::bigint AS files_waiting,
  (SELECT COALESCE(extract(epoch FROM now() - f.oldest), 0) FROM app.files_waiting() f)::float8 AS files_oldest;

-- name: Differences :many
SELECT d.check_name::text AS check_name, d.organization_id::uuid AS organization_id, d.record_id::uuid AS record_id
FROM app.reconciliation_differences() d ORDER BY 1, 2, 3;

-- name: EventTenant :one
SELECT organization_id FROM outbox_events WHERE id = @id;

-- name: ReplayEvent :one
UPDATE outbox_events SET state = 'PENDING', attempts = 0, available_at = now(), last_error = NULL
WHERE id = @id AND state = 'DEAD' RETURNING event_type;
