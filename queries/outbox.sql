-- name: Append :exec
INSERT INTO outbox_events (id, organization_id, event_type, aggregate_id, payload, correlation_id)
VALUES (@id, @organization_id, @event_type, @aggregate_id, @payload, @correlation_id);

-- name: Claim :one
-- Takes the oldest due event and hides it until the lease ends.
UPDATE outbox_events SET lease_token = @lease_token::uuid, attempts = attempts + 1,
  available_at = now() + make_interval(secs => @lease_seconds::float8)
WHERE id = (SELECT e.id FROM outbox_events e WHERE e.state = 'PENDING' AND e.available_at <= now()
            ORDER BY e.available_at, e.id LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING id, organization_id, event_type, aggregate_id, payload, correlation_id, attempts, actor_id;

-- name: Finish :execrows
UPDATE outbox_events SET state = 'PROCESSED', processed_at = now(), lease_token = NULL, last_error = NULL
WHERE id = @id AND lease_token = @lease_token::uuid AND state = 'PENDING';

-- name: Fail :execrows
UPDATE outbox_events SET state = @state, last_error = @last_error::text, lease_token = NULL,
  available_at = now() + make_interval(secs => @delay_seconds::float8)
WHERE id = @id AND lease_token = @lease_token::uuid AND state = 'PENDING';

-- name: DeleteProcessed :execrows
DELETE FROM outbox_events WHERE state = 'PROCESSED' AND processed_at < now() - interval '30 days';
