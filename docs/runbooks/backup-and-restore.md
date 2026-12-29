# Backup and restore

Every night at `BACKUP_HOUR` (22:00 UTC, 02:00 in Dubai) and before every deployment, the service `backup` stores both databases and all checked files at another provider, encrypted with `BACKUP_PASSWORD`. It keeps 14 daily, 8 weekly and 12 monthly backups.

**At most one day of work can be lost.** Documents still waiting for the virus check are not included.

The commands expect the two `export` lines from [Deployment](deployment.md).

## Alert: BackupMissing
1. `docker compose logs --tail 50 backup` shows the reason. It tries again every 15 minutes.
2. Usual causes: the storage account is full or its key expired; the server's disk is full.
3. Run one now: `docker compose run --rm backup backup.sh`

## Look at the backups
```bash
docker compose run --rm backup restic snapshots
```

## Restore onto a new server
You need the saved `.env.production`. Without `BACKUP_PASSWORD` the backups cannot be read by anybody.

1. Prepare the server as described in [Deployment](deployment.md), steps 1 to 3, with the **saved** `.env.production`. Use the image versions that were running; `deployments.log` or the release page lists them.
2. Start only the storage and the databases:
   ```bash
   docker compose up --detach --wait postgres storage
   docker compose run --rm storage-setup
   ```
3. Restore the newest backup. For an older one, add its tag, such as `restore.sh run-20270105T220000Z`:
   ```bash
   docker compose run --rm restore
   ```
   It refuses to touch a database that has data. If it stops halfway, repeat it.
4. Start everything and compare all totals with the records behind them:
   ```bash
   sh infrastructure/production/deploy.sh
   ```
5. Sign in, open an organization you know, and open an attachment. Then point the domains to the new server.
6. Tell the customers from which time on entries are missing.

## Restore on the same server
Only if the data is lost or damaged beyond repair. Stop everything (`docker compose down`) and keep the damaged data by renaming, not deleting: copy the volume `bureauflow_postgres-data` first. Then remove the volumes `bureauflow_postgres-data` and `bureauflow_storage-data`, and continue with step 2 above.

## Practise
`make trial` rehearses all of this on a computer with test data, and CI repeats it for every change. Once a quarter, also restore the **real** backup on a spare server: only that proves that the saved password and the storage account work.

## Known limit
The server holds a key that can also delete backups. Whoever takes over the server could therefore destroy both. Turn on versioning or object lock with at least 30 days at the backup provider.
