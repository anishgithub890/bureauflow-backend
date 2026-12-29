# Deployment

A person deploys, on the server, with one command. Nothing deploys by itself.

## The server
Linux with Docker (Compose 2.24.4 or newer), at least 4 CPUs, 8 GB of memory and 80 GB of disk; the virus scanner alone needs 2 GB. Only ports 22, 80 and 443 may be reachable. Allow SSH with keys only, and turn on automatic security updates and disk encryption.

## First time
1. Point three names to the server, for example `app.`, `login.` and `files.example.com`.
2. Get the code and create the settings:
   ```bash
   git clone https://github.com/anishgithub890/bureauflow-backend.git && cd bureauflow-backend
   make production-env
   ```
3. Fill in every `CHANGE_ME` in `.env.production`: addresses, images, email and the backup storage at another provider. The file is readable only by you and is never committed. **Save a copy in a password manager.**
4. Make the runbook commands work in this terminal:
   ```bash
   export COMPOSE_FILE=compose.production.yaml COMPOSE_ENV_FILES=.env.production
   ```
5. Deploy. It ends with a first backup:
   ```bash
   sh infrastructure/production/deploy.sh
   ```
6. Secure the login administration. From your own computer, run `ssh -L 8081:localhost:8081 <server>` and open http://localhost:8081/admin. Create a personal administrator with a one-time code, then delete the user `admin`.
7. Check from outside: sign up, receive the email, create an organization, upload and open a file. Stop the worker for ten minutes and check that the alert email arrives.

The dashboards are private too: `ssh -L 3001:localhost:3001 <server>`, then http://localhost:3001.

## A new version
1. Read the release notes and check that CI is green for the version.
2. `git pull`, then put the new image digests into `.env.production`.
3. Run `sh infrastructure/production/deploy.sh`. It downloads, backs up, updates the database, and only then replaces the programs. Users may see errors for a few seconds.
4. Watch the dashboard for 15 minutes.

## Go back
Put the previous digests from `deployments.log` into `.env.production` and deploy again. This works because migrations only add things: a column is removed at the earliest one version after the last program that used it. If the database update itself failed, see [Failed migration](failed-migration.md).

## Not covered
One server means that an outage of the server is an outage of the app. Changes to the realm file do not reach an existing Keycloak; make them in the admin console as well.
