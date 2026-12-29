#!/bin/sh
# Installs the images named in .env.production, or updates to them. A person runs this on the
# server; that is the approval. It stops at the first problem, before anything new starts.
set -eu
cd "$(dirname "$0")/../.."
env_file="${ENV_FILE:-.env.production}"
compose() { docker compose --env-file "$env_file" -f compose.production.yaml ${EXTRA_COMPOSE:+-f "$EXTRA_COMPOSE"} "$@"; }
step() { printf '\n== %s\n' "$*"; }

if grep -n '=CHANGE_ME$' "$env_file"; then
  echo "fill in these lines of $env_file first" >&2
  exit 1
fi
compose config --quiet
[ -n "${SKIP_PULL:-}" ] || { step "download images"; compose --profile jobs pull --quiet; }

step "start storage and databases"
compose up --detach --wait postgres storage redis sessions
compose run --rm storage-setup
installed=$(compose exec -T postgres psql -U postgres -d bureauflow -Atc "SELECT to_regclass('goose_db_version') IS NOT NULL")
if [ "$installed" = t ]; then
  step "back up before changing the database"
  compose run --rm backup backup.sh
fi
step "update the database"
compose run --rm migrate
step "start everything"
compose up --detach --wait --remove-orphans
compose exec -T worker /app/worker reconcile
if [ "$installed" != t ]; then
  step "make the first backup"
  compose run --rm backup backup.sh
fi
printf '%s %s\n' "$(date -u +%FT%TZ)" "$(grep '_IMAGE=' "$env_file" | tr '\n' ' ')" >> deployments.log
step "done; deployments.log lists what ran before"
