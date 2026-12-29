#!/bin/sh
# Runs a backup every night at BACKUP_HOUR (UTC), and again 15 minutes after a failure.
set -eu
hour="${BACKUP_HOUR:-22}" # 02:00 in Dubai
trap 'exit 0' TERM INT
wait_seconds() { sleep "$1" & wait $!; }
while true; do
  now=$(date +%s)
  next=$((now / 86400 * 86400 + hour * 3600))
  [ "$next" -gt "$now" ] || next=$((next + 86400))
  wait_seconds $((next - now))
  until backup.sh; do
    echo "backup failed; trying again in 15 minutes" >&2
    wait_seconds 900
  done
done
