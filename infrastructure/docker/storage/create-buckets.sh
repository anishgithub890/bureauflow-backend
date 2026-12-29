#!/bin/sh
# Creates the buckets that do not exist yet. Runs inside the network of the storage container.
set -eu
existing="$(echo 's3.bucket.list' | weed shell -master=127.0.0.1:9333 2>/dev/null)"
for bucket in quarantine clean; do
  if ! echo "$existing" | grep -qw "$bucket"; then
    echo "s3.bucket.create -name $bucket" | weed shell -master=127.0.0.1:9333
  fi
done
created="$(echo 's3.bucket.list' | weed shell -master=127.0.0.1:9333 2>/dev/null)"
for bucket in quarantine clean; do
  echo "$created" | grep -qw "$bucket" || { echo "bucket $bucket is missing" >&2; exit 1; }
done
