# Failed migration

`deploy.sh` stops at "update the database". The old programs keep running and the backup from a minute ago exists.

1. **Do not deploy again yet.** Read the error in the terminal.
2. Each migration is one transaction: a failed one has changed nothing. See which ones are done:
   ```bash
   docker compose exec postgres psql -U postgres -d bureauflow -c 'SELECT version_id, tstamp FROM goose_db_version ORDER BY id DESC LIMIT 5'
   ```
3. Decide by the cause:

   | Error | Do |
   |---|---|
   | `lock timeout`, `deadlock detected` | Somebody was working. Repeat the deployment at a quiet time |
   | `violates … constraint` | The data has a case the migration did not expect. Go back to the old version, then correct the migration and test it on a restored backup |
   | `No space left` | Free disk space first |

4. Going back is safe: put the old digests into `.env.production` and deploy.
5. Never edit a migration that ran anywhere, and never run its "down" part in production; it deletes data. Write a new one.
6. If data was damaged: stop `api` and `worker` first, then [restore](backup-and-restore.md).
