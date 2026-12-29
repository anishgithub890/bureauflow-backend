# ADR 0004: Append-only ledger with database-maintained totals

Status: accepted · Date: 2026-12-29

## Context
Balances must be auditable, never negative, and quick to read.

## Decision
`budget_movements` is the record of truth. Each row changes up to four totals (allocated, reserved, committed, spent), so a conversion is a single row. A trigger applies it to the budget row, where a check refuses overspending. The application has no permission to write totals or change past movements.

## Consequences
A bug in Go cannot overspend or make totals drift. The cost is logic inside a trigger, which is less visible; it is kept to two statements and documented.

## Alternatives
Summing the ledger on each request: slower and still needs a lock. Updating totals from Go: one missed update would silently corrupt balances.
