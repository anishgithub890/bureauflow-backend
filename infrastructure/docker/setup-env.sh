#!/bin/sh
# Creates .env from .env.example with random local passwords. If .env exists, its values
# stay as they are and only missing entries are added.
set -eu
cd "$(dirname "$0")/../.."
umask 077
touch .env

grep -E '^[A-Z_]+=' .env.example | while IFS= read -r line; do
  name="${line%%=*}"
  if grep -q "^$name=" .env; then
    continue
  fi
  case "$line" in
    *=__GENERATE__) echo "$name=$(openssl rand -hex 24)" >> .env ;;
    *) echo "$line" >> .env ;;
  esac
  echo "added $name to .env"
done
