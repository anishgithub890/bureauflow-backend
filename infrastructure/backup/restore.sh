#!/bin/sh
# Loads a backup into an EMPTY system: restore.sh [run-...]. Without a run it takes the
# newest. Needs a superuser in PGUSER and storage keys that may write files.
set -eu
run="${1:-$(restic snapshots --json --host bureauflow --path /files | tr ',' '\n' | grep -o 'run-[0-9TZ]*' | sort | tail -1)}"
[ -n "$run" ] || { echo "there is no backup" >&2; exit 1; }

for database in bureauflow keycloak; do
  tables=$(psql -At -d "$database" -c "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'")
  [ "$tables" = 0 ] || { echo "database $database is not empty; nothing was changed" >&2; exit 1; }
done
echo "restoring $run"
# Files first: if this fails, the databases are still empty and the restore can be repeated.
# The key may write but not list or read, so nothing is compared first.
restic restore --quiet --host bureauflow --tag "$run" --path /files latest --target / >/dev/null
rclone copy --quiet --no-check-dest --s3-no-head /files :s3:clean
psql -q -d bureauflow -c 'DROP SCHEMA IF EXISTS app' # empty; the backup brings its own
for database in bureauflow keycloak; do
  restic dump --quiet --host bureauflow --tag "$run" --path "/$database.dump" latest "/$database.dump" > "/tmp/$database.dump"
  pg_restore --exit-on-error --single-transaction --dbname "$database" "/tmp/$database.dump"
  psql -q -d "$database" -c 'ANALYZE'
  rm "/tmp/$database.dump"
done
echo "restored $run; now run: worker reconcile"
