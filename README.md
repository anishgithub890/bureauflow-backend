# BureauFlow

Procurement control for small companies: from request to resolution. The backend is under construction; see the [documentation](docs/README.md) and the [specification](BureauFlow_v2_Master_Specification.md).

**Status:** foundation only. The API answers health checks; there are no business endpoints yet.

## Start
You need Docker, Make and OpenSSL. Development also needs the Go version in `apps/backend/go.mod`.

```bash
make dev
```

This creates `.env` with random local passwords, builds the image, applies migrations and waits until everything is healthy. Then:

```bash
curl -i http://127.0.0.1:8080/readyz
```

If a port is taken, change it in `.env`. `make down` stops everything and keeps the data.

## Work on it
Run `make` to list all commands. Before pushing: `make lint coverage vuln generate`.

| Path | Content |
|---|---|
| `api/openapi.yaml` | API contract; Go code is generated from it |
| `apps/backend/cmd` | `api`, `worker` and `migrate` programs |
| `apps/backend/internal/platform` | Configuration, database, HTTP |
| `apps/backend/tests` | All tests, one folder per package, plus the `dbtest` helper |
| `apps/backend/migrations` | Database changes, in order; never edit one that has been released |
| `infrastructure/docker/postgres` | Database roles, created on first start only |

Changing a password in `.env` after the first start does not change it in the existing database.
