# PostgreSQL's client tools in the version of the server, restic for encrypted storage and
# rclone to read the attached files.
FROM restic/restic:0.20.0@sha256:93999df80d4ac6cb148e82d2ef1fe6a81996f17ff535e772723538211b31555a AS restic
FROM rclone/rclone:1.76.1@sha256:62dae32d3bf7a5d665b6bdb184ae8a154f94a4ef3481de0172d9f25768166134 AS rclone
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates postgresql18-client && adduser -D -u 1000 backup
COPY --from=restic /usr/bin/restic /usr/local/bin/
COPY --from=rclone /usr/local/bin/rclone /usr/local/bin/
COPY --chmod=0755 backup.sh restore.sh schedule.sh /usr/local/bin/
# /repository is for a backup disk; normally the backup goes to another provider
RUN mkdir -p /files /metrics /repository && chown backup:backup /files /metrics /repository
USER backup
CMD ["schedule.sh"]
