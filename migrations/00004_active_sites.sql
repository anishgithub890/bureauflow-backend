-- +goose Up
-- Sites can be switched off once they are no longer used. Rows are never deleted, because
-- old requisitions refer to them.
ALTER TABLE sites ADD COLUMN is_active boolean NOT NULL DEFAULT true;
GRANT UPDATE (is_active) ON sites TO bf_app;
CREATE INDEX invitations_open_list_idx ON invitations (organization_id, created_at DESC, id DESC)
  WHERE accepted_at IS NULL AND revoked_at IS NULL;

-- +goose Down
DROP INDEX invitations_open_list_idx;
ALTER TABLE sites DROP COLUMN is_active;
