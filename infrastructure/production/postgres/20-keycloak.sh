#!/bin/sh
# Gives Keycloak a database of its own, and keeps each program out of the other's.
set -eu
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -v pw="$KEYCLOAK_DB_PASSWORD" <<'SQL'
CREATE ROLE keycloak LOGIN PASSWORD :'pw';
CREATE DATABASE keycloak OWNER keycloak;
REVOKE CONNECT ON DATABASE keycloak, bureauflow FROM PUBLIC;
GRANT CONNECT ON DATABASE keycloak TO bf_backup;
GRANT CONNECT ON DATABASE bureauflow TO bf_owner, bf_app, bf_worker, bf_backup;
SQL
