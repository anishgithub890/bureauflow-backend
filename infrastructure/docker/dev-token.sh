#!/bin/sh
# Prints a short-lived access token for a local demo user. Works only with the development realm.
set -eu
cd "$(dirname "$0")/../.."
. ./.env
curl --fail --silent --show-error \
  --data-urlencode "username=$1" --data-urlencode "password=$DEV_USER_PASSWORD" \
  --data "grant_type=password&client_id=bureauflow-dev&scope=openid" \
  "http://localhost:${KEYCLOAK_PORT:-8081}/realms/bureauflow/protocol/openid-connect/token" |
  sed -E 's/.*"access_token":"([^"]+)".*/\1/'
