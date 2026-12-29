-- name: SyncUser :one
SELECT app.sync_user(@id::uuid, @issuer::text, @subject::text, @email::text, @email_verified::boolean, @display_name::text)::uuid AS id;
