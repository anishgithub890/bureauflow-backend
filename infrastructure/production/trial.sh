#!/bin/bash
# Rehearses production on this computer: deploy, use, back up, lose the server, restore,
# compare. It uses its own containers, volumes and passwords, and removes them at the end.
set -euo pipefail
cd "$(dirname "$0")/../.."
work=$(mktemp -d)
export COMPOSE_PROJECT_NAME=bureauflow-trial ENV_FILE="$work/env" EXTRA_COMPOSE=infrastructure/production/trial.yaml SKIP_PULL=1
compose() { docker compose --env-file "$ENV_FILE" -f compose.production.yaml -f "$EXTRA_COMPOSE" --profile jobs "$@"; }
cleanup() {
  code=$?
  [ "$code" = 0 ] || compose logs --tail 25 2>/dev/null | tail -150
  compose down --volumes --timeout 3 >/dev/null 2>&1 || true
  rm -rf "$work"
  exit "$code"
}
trap cleanup EXIT
say() { printf '\n### %s (%s s)\n' "$*" "$SECONDS"; }
fail() { echo "FAILED: $*" >&2; exit 1; }
json() { python3 -c "import sys,json;print(json.load(sys.stdin)$1)"; }

# ---------- settings ----------
: "${BACKEND_IMAGE:=bureauflow-backend:dev}"
cat > "$ENV_FILE" <<SETTINGS
APP_DOMAIN=app.localhost
AUTH_DOMAIN=auth.localhost
FILES_DOMAIN=files.localhost
PUBLIC_PORT=:18443
HTTP_PORT=18000
HTTPS_PORT=18443
KEYCLOAK_ADMIN_PORT=18081
CADDY_GLOBAL=local_certs
BACKEND_IMAGE=$BACKEND_IMAGE
CADDY_IMAGE=bureauflow-caddy:dev
BACKUP_IMAGE=bureauflow-backup:dev
WEB_IMAGE=bureauflow-caddy:dev
SMTP_HOST=mail.invalid
SMTP_AUTH=false
SMTP_REQUIRE_TLS=false
SMTP_USERNAME=
SMTP_PASSWORD=
SMTP_FROM_ADDRESS=no-reply@bureauflow.test
ALERT_EMAIL=operators@bureauflow.test
BACKUP_REPOSITORY=/repository/main
BACKUP_ACCESS_KEY=
BACKUP_SECRET_KEY=
SETTINGS
sh infrastructure/docker/setup-env.sh infrastructure/production/.env.example "$ENV_FILE" >/dev/null
setting() { sed -n "s/^$1=//p" "$ENV_FILE"; }
password="Trial-$(openssl rand -hex 12)"

# ---------- helpers ----------
api() { # method path [body]; prints the response body
  curl --silent --show-error --fail-with-body -X "$1" "http://127.0.0.1:18080/api/v1$2" -H "Authorization: Bearer $token" \
    ${organization:+-H "X-Organization-Id: $organization"} -H "Idempotency-Key: $(uuidgen)" -H 'Content-Type: application/json' ${3:+-d "$3"}
}
sign_in() {
  token=$(curl -sf "http://127.0.0.1:18081/realms/bureauflow/protocol/openid-connect/token" -d "grant_type=password&client_id=trial&username=trial" \
    --data-urlencode "password=$password" -H 'X-Forwarded-Proto: https' -H 'X-Forwarded-Host: auth.localhost:18443' | json '["access_token"]')
}
public() { curl -sk -o /dev/null -w '%{http_code}' --resolve '*:18443:127.0.0.1' "$@"; }
expect() { [ "$1" = "$2" ] || fail "$3: expected $1, got $2"; echo "ok  $3"; }
# Everything in both databases: rows, rights, functions. Left out are a random line that pg_dump
# adds, and a column label in a view that PostgreSQL writes out only after a restore.
contents() {
  for database in bureauflow keycloak; do
    compose exec -T postgres pg_dump -U postgres --column-inserts "$database" | grep -vE '^.(un)?restrict ' |
      sed 's/::text AS text,$/::text,/' | sort
  done
}
quiet() { "$@" > "$work/log" 2>&1 || { cat "$work/log"; return 1; }; }

say "deploy"
quiet sh infrastructure/production/deploy.sh

say "what the internet can reach"
expect 200 "$(public https://app.localhost:18443/)" "web app"
expect 200 "$(public https://auth.localhost:18443/realms/bureauflow/.well-known/openid-configuration)" "login"
expect 404 "$(public https://auth.localhost:18443/admin/)" "no admin console"
expect 404 "$(public https://auth.localhost:18443/realms/master/.well-known/openid-configuration)" "no master realm"
expect 404 "$(public https://files.localhost:18443/clean/)" "no list of files"
expect 404 "$(public -X DELETE 'https://files.localhost:18443/clean/x?X-Amz-Signature=x')" "no deleting"
expect 403 "$(public 'https://files.localhost:18443/clean/x?X-Amz-Signature=x')" "no forged download"
open=$(docker ps --filter label=com.docker.compose.project=bureauflow-trial --format '{{.Names}} {{.Ports}}' | grep '0.0.0.0:' | grep -v caddy || true)
expect "" "$open" "only the proxy has public ports"
codes=$(for _ in $(seq 25); do public -X POST https://auth.localhost:18443/realms/bureauflow/login-actions/authenticate; echo; done | sort | uniq -c | tr -s ' \n' ' ')
case "$codes" in *" 5 429"*) echo "ok  sign-in attempts are limited ($codes)" ;; *) fail "sign-in attempts: $codes" ;; esac

restarted=$(docker ps --quiet --filter label=com.docker.compose.project=bureauflow-trial | xargs docker inspect --format '{{.Name}} {{.RestartCount}}' | grep -v ' 0$' || true)
expect "" "$restarted" "no program had to be restarted"

say "use it"
admin() { compose exec -T keycloak /opt/keycloak/bin/kcadm.sh "$@" --config /tmp/kcadm.config; }
admin config credentials --server http://localhost:8080 --realm master --user admin --password "$(setting KEYCLOAK_ADMIN_PASSWORD)" 2>/dev/null
expect mail.invalid "$(admin get realms/bureauflow --fields 'smtpServer(host)' | json '["smtpServer"]["host"]')" "login emails use the configured server"
expect https://app.localhost:18443/* "$(admin get clients -r bureauflow -q clientId=bureauflow-web --fields redirectUris | json '[0]["redirectUris"][0]')" "login returns only to the app"
console=$(curl -sf http://127.0.0.1:18081/admin/master/console/ | grep -oE '"(authServerUrl|authUrl)": *"[^"]*"' | head -1)
case "$console" in *http://localhost:18081*) echo "ok  the admin console works from the server only" ;; *) fail "admin console signs in at: $console" ;; esac
admin create clients -r bureauflow -s clientId=trial -s publicClient=true -s directAccessGrantsEnabled=true \
  -s 'protocolMappers=[{"name":"aud","protocol":"openid-connect","protocolMapper":"oidc-audience-mapper","config":{"included.custom.audience":"bureauflow-api","access.token.claim":"true"}}]' 2>/dev/null
admin create users -r bureauflow -s username=trial -s email=trial@example.test -s emailVerified=true -s enabled=true -s firstName=Trial -s lastName=User 2>/dev/null
admin set-password -r bureauflow --username trial --new-password "$password"
organization="" ; sign_in
organization=$(api POST /organizations '{"name":"Trial Company","slug":"trial"}' | json '["data"]["id"]')
project=$(api POST /projects '{"code":"T1","name":"Trial project"}' | json '["data"]["id"]')
category=$(api POST /cost-categories '{"code":"MAT","name":"Materials"}' | json '["data"]["id"]')
api GET "/projects/$project" >/dev/null; echo "ok  organization, project and category $category"

# A file on a request, uploaded and downloaded through the proxy like a browser does it.
compose exec -T postgres psql -q -U postgres -d bureauflow -c "INSERT INTO requisitions (id, organization_id, project_id, cost_category_id, requester_id, required_date, justification)
  SELECT uuidv7(), '$organization', '$project', '$category', id, current_date, 'Trial' FROM users;
  INSERT INTO member_roles SELECT m.organization_id, m.id, r.id, m.user_id FROM memberships m JOIN roles r ON r.organization_id = m.organization_id AND r.key = 'requester' ON CONFLICT DO NOTHING" || fail "prepare a request"
requisition=$(api GET /requisitions | json '["data"][0]["id"]')
printf '%%PDF-1.4\ntrial %s\n' "$password" > "$work/file.pdf"
started=$(api POST /attachments/initiate "{\"subject_type\":\"REQUISITION\",\"subject_id\":\"$requisition\",\"file_name\":\"trial.pdf\",\"size_bytes\":$(wc -c < "$work/file.pdf")}")
file=$(echo "$started" | json '["data"]["attachment"]["id"]')
expect 200 "$(public -X PUT -H 'Origin: https://app.localhost:18443' --data-binary @"$work/file.pdf" "$(echo "$started" | json '["data"]["upload"]["url"]')")" "upload through the proxy"
api POST "/attachments/$file/complete" >/dev/null
for _ in $(seq 90); do
  state=$(api GET "/attachments/$file" | json '["data"]["state"]'); [ "$state" = QUARANTINED ] || break; sleep 1
done
expect CLEAN "$state" "file checked"
download() {
  curl -sk --resolve '*:18443:127.0.0.1' -o "$work/back.pdf" "$(api GET "/attachments/$file/download" | json '["data"]["url"]')"
  cmp "$work/file.pdf" "$work/back.pdf" || fail "$1"; echo "ok  $1"
}
download "same file comes back"

say "back up"
quiet compose stop api worker keycloak web
contents > "$work/before"
quiet compose run --rm backup backup.sh; tail -1 "$work/log"
quiet compose run --rm backup backup.sh; tail -1 "$work/log"
grep_repository() { compose run --rm backup sh -c "grep -rlE '$1' /repository | wc -l" 2>/dev/null | tr -d ' \r'; }
expect 0 "$(grep_repository 'Trial Company|trial@example.test')" "nothing readable in the repository"
if compose run --rm -e RESTIC_PASSWORD=wrong backup restic snapshots >/dev/null 2>&1; then fail "opened with a wrong password"; fi
if compose run --rm restore >"$work/log" 2>&1; then fail "restored over existing data"; fi
grep -q 'is not empty; nothing was changed' "$work/log" || fail "$(cat "$work/log")"; echo "ok  refuses to restore over existing data"

say "lose the server and restore"
start=$(date +%s)
compose rm --stop --force postgres storage backup >/dev/null 2>&1
docker volume rm bureauflow-trial_postgres-data bureauflow-trial_storage-data bureauflow-trial_backup-files >/dev/null
quiet compose up --detach --wait postgres storage
quiet compose run --rm storage-setup
quiet compose run --rm restore; tail -1 "$work/log"
contents > "$work/after"
diff "$work/before" "$work/after" | cut -c1-300 | head -20
cmp "$work/before" "$work/after" || fail "the databases differ"
echo "ok  both databases are exactly as before ($(grep -c '^INSERT' "$work/after") rows, all rights and functions)"
quiet sh infrastructure/production/deploy.sh
echo "ok  running again after $(($(date +%s) - start)) seconds"
sign_in; echo "ok  the same user can sign in"
download "the file is back too"
metrics=$(compose exec -T prometheus wget -qO- 'http://localhost:9090/api/v1/query?query=bureauflow_backup_last_success_timestamp_seconds')
for _ in $(seq 20); do case "$metrics" in *'"value"'*) break ;; esac; sleep 2
  metrics=$(compose exec -T prometheus wget -qO- 'http://localhost:9090/api/v1/query?query=bureauflow_backup_last_success_timestamp_seconds'); done
case "$metrics" in *'"value"'*) echo "ok  monitoring sees the backup" ;; *) fail "monitoring does not see the backup" ;; esac
say "all good"
