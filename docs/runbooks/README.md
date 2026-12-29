# Runbooks

What to do when something goes wrong. Commands are written for the folder with the compose file; the names of the services are the same everywhere.

| Runbook | When |
|---|---|
| [Outage](outage.md) | The app does not answer, is slow or returns errors |
| [Stuck work](stuck-work.md) | Notifications, emails or file checks do not happen |
| [Totals differ](totals-differ.md) | The nightly check found a wrong total |

Rules for every incident: write down the time and what you see before changing anything. Copy the logs before restarting. Never correct data by hand in the database without a backup and a second person.
