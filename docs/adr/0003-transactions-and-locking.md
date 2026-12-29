# ADR 0003: Explicit transactions and a fixed lock order

Status: accepted · Date: 2026-12-29

## Context
Simultaneous requests must not overspend a budget, invoice goods twice or deadlock.

## Decision
The use case owns the transaction and passes it to every module it calls. State, ledger, audit and outbox commit together. Rows are locked in one [fixed order](../architecture/LLD.md#1-lock-order) under `READ COMMITTED`, with the budget near the end. Deadlocks retry the whole transaction.

## Consequences
Behaviour is easy to reason about and test. Writes to one budget run one at a time. Nothing external, such as email, may happen inside a transaction.

## Alternatives
`SERIALIZABLE`: correct, but failures appear as unpredictable retries on a busy budget. Optimistic versions alone: weak for totals many people update; still used for draft edits.
