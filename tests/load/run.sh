#!/bin/bash
# Measures the API with 100 companies and 250,000 old requests, on containers of its own that
# are removed afterwards. Results: docs/architecture/LOAD_TEST.md
set -euo pipefail
cd "$(dirname "$0")/../.."
LOAD_DIR=$(mktemp -d)
export LOAD_DIR COMPOSE_PROJECT_NAME=bureauflow-load
mkdir "$LOAD_DIR/public"
chmod 755 "$LOAD_DIR" "$LOAD_DIR/public"
compose() { docker compose --env-file "$LOAD_DIR/env" -f compose.yaml -f tests/load/compose.yaml "$@"; }
cleanup() {
  code=$?
  [ "$code" = 0 ] || compose logs --tail 15 api worker postgres 2>/dev/null | cut -c1-300 || true
  [ -n "${KEEP:-}" ] || { compose down --volumes --timeout 3 >/dev/null 2>&1 || true; rm -rf "$LOAD_DIR"; }
  exit "$code"
}
trap cleanup EXIT
[ -z "${KEEP:-}" ] || echo "kept: LOAD_DIR=$LOAD_DIR"
say() { printf '\n### %s (%s s)\n' "$*" "$SECONDS"; }
sql() { compose exec -T postgres psql -U postgres -d bureauflow -AtF ' ' -c "$1"; }

printf 'POSTGRES_PORT=28432\nAPI_PORT=28080\nMAILPIT_PORT=28025\nSTORAGE_PORT=28333\nLOG_LEVEL=WARN\n' > "$LOAD_DIR/env"
sh infrastructure/docker/setup-env.sh .env.example "$LOAD_DIR/env" >/dev/null
say "start"
compose up --detach --wait keys postgres redis mailpit storage api worker >/dev/null 2>&1
compose run --rm storage-setup >/dev/null 2>&1
say "fill"
API_URL=http://127.0.0.1:28080/api/v1 \
  ADMIN_URL="postgres://postgres:$(sed -n 's/^POSTGRES_PASSWORD=//p' "$LOAD_DIR/env")@127.0.0.1:28432/bureauflow?sslmode=disable" \
  go run ./tests/load/seed
sql "SELECT count(*) || ' requests, database ' || pg_size_pretty(pg_database_size('bureauflow')) FROM requisitions"

say "search among 50,000 requests of one company, one person"
python3 - "$LOAD_DIR/users.json" <<'PYTHON'
import json, sys, time, urllib.request
user = next(u for u in json.load(open(sys.argv[1])) if u.get('contested') and u['role'] == 'project_manager')
for text in ['Generator', 'unit%2049', 'PR-2020-0499', 'nothing%20like%20this']:
    times = []
    for _ in range(15):
        request = urllib.request.Request(f'http://127.0.0.1:28080/api/v1/requisitions?limit=25&q={text}',
                                         headers={'Authorization': 'Bearer ' + user['token'], 'X-Organization-Id': user['organization']})
        start = time.perf_counter()
        rows = len(json.load(urllib.request.urlopen(request))['data'])
        times.append((time.perf_counter() - start) * 1000)
    print(f'{text:24} {rows:3} rows  median {sorted(times)[7]:.0f} ms, slowest {max(times):.0f} ms')
PYTHON

missed=0
sql "CREATE EXTENSION pg_stat_statements" >/dev/null
k6() { # script, more k6 arguments
  local script=$1; shift
  docker run --rm --network bureauflow-load_default -v "$PWD/tests/load:/scripts:ro" -v "$LOAD_DIR:/load:ro" \
    grafana/k6:2.4.0@sha256:d41bb79cd8de5a7ad619b53570e3712633e8bff0937010a5c6c57a4747e7a276 run --quiet --no-usage-report "$@" "/scripts/$script" 2> "$LOAD_DIR/k6.log" ||
    { missed=1; echo "a target was missed"; grep -v 'some thresholds' "$LOAD_DIR/k6.log" | cut -c1-300 | head -5 || true; }
}
usage() { sleep 35; docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' | grep '^bureauflow-load-\(api\|worker\|postgres\)' || true; }
for people in ${STEPS:-100 500}; do
  say "$people people"
  sql "SELECT pg_stat_statements_reset()" >/dev/null
  usage & k6 office.js --env PEOPLE="$people"; wait $!
  echo "the queries that used most of the database's time:"
  sql "SELECT round(100 * total_exec_time / sum(total_exec_time) OVER ()) || '%', calls || ' x', round(mean_exec_time::numeric, 1) || ' ms,', shared_blks_hit / calls || ' pages:',
    substring(query FROM 'name: ([A-Za-z]+)'), left(regexp_replace(query, '\s+', ' ', 'g'), 60) FROM pg_stat_statements ORDER BY total_exec_time DESC LIMIT 6"
done
say "50 people want one budget"
k6 contest.js
sql "SELECT 'budget ' || allocated_minor || ', reserved ' || reserved_minor FROM budgets WHERE allocated_minor = 1000000"

say "are all totals still right?"
time compose exec -T worker /app/worker reconcile
waited=0
while [ "$(sql "SELECT count(*) FROM outbox_events WHERE state = 'PENDING'")" != 0 ] && [ "$waited" -lt 120 ]; do sleep 2; waited=$((waited + 2)); done
echo "the queue was empty after $waited more seconds"
say "done"
exit "$missed"
