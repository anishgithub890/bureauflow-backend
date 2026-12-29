#!/bin/sh
# Creates .env from .env.example with random passwords. If .env exists, its values stay as
# they are and only missing entries are added. Other files: setup-env.sh <example> <target>
set -eu
cd "$(dirname "$0")/../.."
umask 077
example="${1:-.env.example}" target="${2:-.env}"
touch "$target"

grep -E '^[A-Z_]+=' "$example" | while IFS= read -r line; do
  name="${line%%=*}"
  if grep -q "^$name=" "$target"; then
    continue
  fi
  case "$line" in
    *=__GENERATE__) echo "$name=$(openssl rand -hex 24)" >> "$target" ;;
    *) echo "$line" >> "$target" ;;
  esac
  echo "added $name to $target"
done
