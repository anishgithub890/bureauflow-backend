-- Reference design, NOT a migration. Run once per cluster by a superuser.
-- Slice 1 turns this into the Compose/provisioning bootstrap script.
CREATE ROLE bf_owner   NOLOGIN;            -- owns tables; used by the migration job only
CREATE ROLE bf_definer NOLOGIN BYPASSRLS;  -- owns a few narrow SECURITY DEFINER functions
CREATE ROLE bf_app     NOLOGIN;            -- API connections
CREATE ROLE bf_worker  NOLOGIN;            -- worker connections
GRANT bf_definer TO bf_owner;              -- lets migrations assign function ownership

CREATE SCHEMA app AUTHORIZATION bf_owner;
GRANT USAGE, CREATE ON SCHEMA public TO bf_owner;
GRANT USAGE ON SCHEMA public TO bf_definer, bf_app, bf_worker;
GRANT USAGE ON SCHEMA app TO bf_app, bf_worker;
GRANT USAGE, CREATE ON SCHEMA app TO bf_definer;
