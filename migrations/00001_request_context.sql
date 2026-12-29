-- +goose Up
-- Read the tenant and user that database.InTenantTx sets for each transaction.
-- NULLIF matters: on a reused connection the setting reverts to '' rather than NULL.
CREATE FUNCTION app.current_org_id() RETURNS uuid LANGUAGE sql STABLE
  RETURN NULLIF(current_setting('app.org_id', true), '')::uuid;
CREATE FUNCTION app.current_user_id() RETURNS uuid LANGUAGE sql STABLE
  RETURN NULLIF(current_setting('app.user_id', true), '')::uuid;

-- +goose Down
DROP FUNCTION app.current_user_id();
DROP FUNCTION app.current_org_id();
