# Stuck work

Alerts: `QueueStuck`, `QueueNotMeasured`, `EventsGivenUp`, `EmailsGivenUp`, `TaskFails`

Business actions are not affected. Nothing in a queue is lost while the worker is down.

1. `docker compose ps worker` and `docker compose logs --since 1h worker`.
2. If it hangs, copy the log and restart it: `docker compose restart worker`. Work in progress returns after its lease, at most 5 minutes later.

## Events given up
An event is tried 10 times over several hours. The log line `outbox: event failed` has its `event_id` and the reason.

1. Fix the cause first. Otherwise the event fails 10 times again.
2. Put it back: `docker compose exec worker /app/worker replay <event-id> "<reason>"`. The reason appears in the customer's audit log, so write it for them.

People may be notified late, but not twice: a notification exists once per event and person.

## Emails given up
The notification is still in the app. The log line has the reason, often an address that does not exist or a wrong password for the mail server. An email may be sent twice if the worker stops at the very moment of sending.

## Files waiting
Usually the scanner. `docker compose logs scanner`; it needs about a minute to start and about 1 GB of memory. Files continue by themselves when it is back. Never mark a file as clean by hand.
