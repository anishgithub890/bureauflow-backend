# ADR 0005: Whole fils, exact quantities, per-line rounding

Status: accepted · Date: 2026-12-29

## Context
Floating point cannot represent money exactly, and partial invoices introduce rounding differences.

## Decision
Money is `int64` fils. Quantities are decimals with three places, sent as JSON strings. Each line rounds net, then tax, with halves up; totals sum the rounded lines. Budgets use tax-inclusive amounts. Matching has zero tolerance. When a line is fully invoiced, its leftover commitment is released, absorbing rounding.

## Consequences
Go and PostgreSQL use the same rule, and the database checks it. **Limit:** a unit price below one fils cannot be entered, so very cheap items must be priced by box or bundle.

## Alternatives
Higher-precision prices: possible later, but adds complexity without evidence of need.
