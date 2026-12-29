-- name: Claim :execrows
-- Waits if another transaction is using the same key, then adds nothing.
INSERT INTO idempotency_keys (organization_id, actor_id, operation, key, request_hash)
VALUES (@organization_id, @actor_id, @operation, @key, @request_hash) ON CONFLICT DO NOTHING;

-- name: Stored :one
SELECT request_hash, response FROM idempotency_keys
WHERE organization_id = @organization_id AND actor_id = @actor_id AND operation = @operation AND key = @key;

-- name: SaveResponse :exec
UPDATE idempotency_keys SET response = @response
WHERE organization_id = @organization_id AND actor_id = @actor_id AND operation = @operation AND key = @key;

-- name: DeleteExpired :execrows
-- The worker_cleanup policy decides which keys are old enough.
DELETE FROM idempotency_keys WHERE created_at < now() - interval '7 days';
