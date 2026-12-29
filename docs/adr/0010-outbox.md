# ADR 0010: PostgreSQL outbox for events

Status: accepted · Date: 2026-12-29

## Context
A notification must not be lost if the process dies, nor sent for an action that rolled back.

## Decision
Events are written in the business transaction. The worker claims them with leases and processes them [at least once](../architecture/LLD.md#9-outbox-worker). The worker has run since slice 3, but nothing reacts to events until notifications arrive in slice 6. Events completed before then are not notified later.

## Consequences
No extra infrastructure. Consumers must tolerate repeats. Email can rarely be duplicated.

## Alternatives
NATS or Kafka: deferred by the specification.
