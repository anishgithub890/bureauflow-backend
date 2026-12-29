# 0019. One server, encrypted backups elsewhere

Status: accepted, 2026-12-29

## Decision
- **One Linux server runs everything** with Docker Compose. Only Caddy is reachable; it holds the certificates and limits requests per address, sign-in attempts most strictly. The API is not public, because only the web app's server needs it.
- **`compose.production.yaml` is a file of its own**, not a layer on the development file: nobody should have to combine two files in their head to see what is exposed.
- **A person deploys** with `deploy.sh`, which backs up before it changes the database. Images are named by digest. CI publishes images for a version tag but never deploys.
- **Backups are made with restic**: encrypted before they leave the server, repeated content stored once. The databases are copied first and the files after them, so every file that a database names is in the backup. The backup account can read the database but change nothing.
- **Restoring is rehearsed by `make trial`** in CI: it deploys, uses the app, backs up, destroys the data, restores, and compares every row, right and file.

## Not chosen
- **Continuous archiving** (point-in-time recovery) would lose minutes instead of a day, but needs more parts to run and watch. Choose it when a customer cannot accept losing a day.
- **A managed database** has better availability. Nothing here prevents it: only connection addresses change, and the migration of roles must be checked because managed services give no superuser.
- **Kubernetes**: nothing here needs it.

## Consequences
- Losing the server means an outage until a new one is restored.
- The Caddy image is our own build, because the standard one cannot limit requests. It must be rebuilt for security updates.
- The root user of the server can read everything, including the keys. Access to it must stay with very few people.
