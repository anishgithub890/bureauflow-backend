# A company saw data of another

Treat every report as true until it is disproved. This is the most serious incident there is.

1. **Stop access within minutes**: `docker compose stop web api`. An outage is better than a leak.
2. **Keep the evidence** before any restart:
   ```bash
   docker compose logs --no-color --timestamps api worker web caddy > incident.log
   docker compose run --rm backup backup.sh
   ```
3. Write down who reported it, what they saw, when, and the `X-Trace-Id` or the time of the request.
4. Find the request in `incident.log`. Each line has the user, the organization and the route.
5. Look for the cause, most likely first:
   - The browser or the web app mixed up two organizations: the API log shows one correct organization.
   - A person is a member of both: check `memberships` and the audit entries of the invitation.
   - A query ran without tenant protection. Every table must show `t | t`, apart from the few listed in [Database design](../architecture/DATABASE_DESIGN.md):
     ```bash
     docker compose exec postgres psql -U postgres -d bureauflow -c "SELECT relname, relrowsecurity, relforcerowsecurity FROM pg_class WHERE relkind = 'r' AND relnamespace = 'public'::regnamespace ORDER BY 2, 1"
     ```
   - A function that bypasses the protection returned too much: `\df app.*`.
6. Write a test that shows the leak, correct it, and only then start `api` and `web` again.
7. Find everybody affected: search the logs for the same route since the version was deployed (`deployments.log`).
8. Tell the affected companies what was visible, to whom and for how long. **Ask a lawyer the same day**: data protection law may set short deadlines for reporting.
