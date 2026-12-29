# ADR 0009: Idempotency keys inside the business transaction

Status: accepted · Date: 2026-12-29

## Context
Clients retry. A retry must not create a second reservation or payment.

## Decision
Financial actions require an `Idempotency-Key`, unique per tenant, user and operation. The key row is inserted first in the same transaction, and the response is stored in it. A simultaneous duplicate waits, then replays. The same key with different content returns 409. Failed requests leave no key, so they can be retried. Keys last 7 days.

## Consequences
No stuck 'in progress' state exists, because a crash removes the key too. The one exception is `match_failed`, which commits its result and is stored.

## Alternatives
Redis keys: could be lost or disagree with the database.
