#!/bin/sh
# Creates .env from .env.example with random local passwords. Keeps an existing .env.
set -eu
cd "$(dirname "$0")/../.."

if [ -f .env ]; then
  echo ".env already exists, left unchanged"
  exit 0
fi

umask 077
while IFS= read -r line; do
  case "$line" in
    *=__GENERATE__) echo "${line%__GENERATE__}$(openssl rand -hex 24)" ;;
    *) echo "$line" ;;
  esac
done < .env.example > .env
echo "created .env"
