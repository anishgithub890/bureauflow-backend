# BureauFlow Backend

Procurement control for small companies: from request to resolution. This repository holds the Go API and worker, and the API contract the frontend will be generated from. It is under construction; see the [documentation](docs/README.md) and the [specification](BureauFlow_v2_Master_Specification.md).

**Status:** all endpoints in the current API contract work. You can create organizations, invite members, assign roles, manage projects, sites and cost categories, set budgets that need two people, raise purchase requisitions that reserve budget and go through approval, compare supplier quotations, approve and issue purchase orders, record deliveries, check supplier invoices against orders and deliveries, record payments, and close orders. People are notified in the app and by email, can comment, attach files that are scanned for viruses, and see timelines, a dashboard and reports. It can be deployed to one server with monitoring and encrypted backups.

## Start
You need Docker with at least 4 GB of memory, Make and OpenSSL. The virus scanner alone uses about 1 GB. Development also needs the Go version in `go.mod`.

```bash
make dev
```

This creates `.env` with random local passwords, builds the image, applies migrations and waits until everything is healthy. Then:

```bash
curl -i http://127.0.0.1:8080/readyz
```

Try the API as a demo user (`amira`, `bilal` or `chen`):

```bash
curl -H "Authorization: Bearer $(make -s token USER_NAME=amira)" http://127.0.0.1:8080/api/v1/me
```

Emails, such as invitations, arrive at http://localhost:8025. Keycloak's admin console is at http://localhost:8081 (user `admin`, password in `.env`). The demo users and the token command exist only in this local setup.

If a port is taken, change it in `.env`. `make down` stops everything and keeps the data.

`make monitoring` also starts dashboards (http://localhost:3001, user `admin`, password in `.env`), alerts (sent to the same local mailbox) and traces (http://localhost:16686). It needs about 500 MB more memory. What to do when something goes wrong is in the [runbooks](docs/runbooks/README.md).

## Work on it
Run `make` to list all commands. Before pushing: `make lint coverage vuln generate alerts-check`.

| Path | Content |
|---|---|
| `api/openapi.yaml` | API contract; Go code is generated from it |
| `cmd` | `api`, `worker` and `migrate` programs |
| `internal/<module>` | One folder per business module; `store` inside it is generated from `queries` |
| `internal/app` | Connects the modules into one API |
| `internal/platform` | Configuration, database, HTTP, email, rate limits, money, idempotency, events, file storage, virus scanner |
| `queries` | SQL queries, one file per module |
| `tests/load` | Load test: `make load`, results in [Load test](docs/architecture/LOAD_TEST.md) |
| `tests` | All tests, one folder per package, plus the `dbtest` helper |
| `migrations` | Database changes, in order; never edit one that has been released |
| `infrastructure/production`, `infrastructure/backup` | Production setup and encrypted backups; `make trial` rehearses both, including a restore. See [Deployment](docs/runbooks/deployment.md) |
| `infrastructure/monitoring` | Metrics, alert rules and the dashboard |
| `infrastructure/docker` | Local setup: database roles (created on first start only), storage buckets and the Keycloak realm. `keycloak-themes` is a copy of `keycloak-theme/bureauflow` in the frontend repository; change it there |

Changing a password in `.env` after the first start does not change it in the existing database.
