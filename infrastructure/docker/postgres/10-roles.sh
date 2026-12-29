#!/bin/sh
# Runs once, when the PostgreSQL data volume is first created. Design: docs/architecture/DATABASE_DESIGN.md
set -eu
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  -v owner_pw="$BF_OWNER_PASSWORD" -v app_pw="$BF_APP_PASSWORD" -v worker_pw="$BF_WORKER_PASSWORD" \
  -v backup_pw="$BF_BACKUP_PASSWORD" <<'SQL'
CREATE ROLE bf_owner   LOGIN PASSWORD :'owner_pw';   -- migration job only
CREATE ROLE bf_app     LOGIN PASSWORD :'app_pw';
CREATE ROLE bf_worker  LOGIN PASSWORD :'worker_pw';
CREATE ROLE bf_backup  LOGIN PASSWORD :'backup_pw' BYPASSRLS; -- reads everything, writes nothing
GRANT pg_read_all_data TO bf_backup;
CREATE ROLE bf_definer NOLOGIN BYPASSRLS;            -- owns a few reviewed functions
GRANT bf_definer TO bf_owner;

ALTER ROLE bf_app    SET lock_timeout = '5s';
ALTER ROLE bf_app    SET statement_timeout = '10s';
ALTER ROLE bf_app    SET idle_in_transaction_session_timeout = '15s';
ALTER ROLE bf_worker SET lock_timeout = '5s';
ALTER ROLE bf_worker SET statement_timeout = '60s';
ALTER ROLE bf_worker SET idle_in_transaction_session_timeout = '60s';

CREATE SCHEMA app AUTHORIZATION bf_owner;
GRANT USAGE, CREATE ON SCHEMA public TO bf_owner;
GRANT USAGE ON SCHEMA public TO bf_definer, bf_app, bf_worker;
GRANT USAGE ON SCHEMA app TO bf_app, bf_worker;
GRANT USAGE, CREATE ON SCHEMA app TO bf_definer;
SQL
