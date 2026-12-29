#!/bin/sh
# Stores one backup of both databases and the attached files. Everything is encrypted before
# it leaves this container. Parts of one backup share a tag such as run-20270105T010000Z.
set -eu
run="run-$(date -u +%Y%m%dT%H%M%SZ)"
store() { restic backup --quiet --host bureauflow --tag "$run" "$@"; }

# Exit code 10 means that there is no repository. Any other problem must not start a new one.
code=0; restic cat config >/dev/null 2>&1 || code=$?
if [ "$code" = 10 ]; then
  restic init
elif [ "$code" != 0 ]; then
  restic cat config >/dev/null # shows the reason and stops
fi

# The databases come first: every file they name then exists when the files are copied.
for database in bureauflow keycloak; do
  # restic compresses, and finds repeated parts only in uncompressed input
  store --stdin-filename "$database.dump" --stdin-from-command -- pg_dump --format=custom --compress=0 "$database"
done
# "copy" never deletes, so an emptied storage cannot empty the backup.
rclone copy --quiet :s3:clean /files
store /files

restic forget --quiet --host bureauflow --group-by host,paths --keep-daily 14 --keep-weekly 8 --keep-monthly 12 --prune
restic check --quiet

# Read by node-exporter; the alert BackupMissing depends on it.
printf 'bureauflow_backup_last_success_timestamp_seconds %s\n' "$(date +%s)" > /metrics/backup.prom.new
mv /metrics/backup.prom.new /metrics/backup.prom
echo "backup $run finished"
