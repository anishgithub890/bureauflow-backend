# Outage or slowness

Alerts: `ServiceDown`, `RequestsFail`, `RequestsSlow`, `DatabaseConnectionsShort`, `DiskAlmostFull`, `MemoryShort`

1. **What is running?** `docker compose ps`. Anything not `healthy` is the first suspect.
2. **What does it say?** `docker compose logs --since 15m api` (then `worker`, `postgres`, `keycloak`). Search for `"level":"ERROR"`. A user can give you the `trace_id` of an error message; the same ID is in the logs and in the traces.
3. **Then:**

| You see | Do |
|---|---|
| `postgres` down | Look at its log and the free disk space (`df -h`). Start it with `docker compose up -d postgres`. If data files are damaged, go to the backups |
| `not ready` in the API log | The API runs but the database does not answer. See the row above |
| Disk almost full | `docker system df`. Old images: `docker image prune`. Never delete volumes |
| `keycloak` down | People who are signed in can go on for some minutes; nobody can sign in. `docker compose restart keycloak` |
| `redis` down | Sensitive actions such as invitations return 503 on purpose. `docker compose restart redis`; it holds nothing worth keeping |
| Slow, connections short | Open the dashboard: is one route slow? Look at one of its traces. Raising `DB_MAX_CONNS` helps only if the database itself is not busy |
| It started with a new version | Go back to the previous version |
| Memory short | `docker stats`. The virus scanner needs about 1 GB. Stopping it is safe for a while: files then wait |

4. **Afterwards:** note the cause, how long it lasted and what would have shown it earlier.

These alerts run on the same server as the app. If the whole server is gone, they are gone too, so a service elsewhere must also check the public address.
