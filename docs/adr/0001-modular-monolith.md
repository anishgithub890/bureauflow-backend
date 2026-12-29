# ADR 0001: Modular monolith with two programs

Status: accepted · Date: 2026-12-29

## Context
The specification asks for one Go codebase with strict financial rules that span several modules.

## Decision
One Go module builds `api` and `worker`. Modules call each other only through interfaces, as listed in the [HLD](../architecture/HLD.md#3-modules). Reporting may read across modules, read-only. CI checks the import rules.

## Consequences
One database transaction can cover a whole business action. The cost is discipline: boundaries are a convention backed by linting, not by the network.

## Alternatives
Microservices: would need distributed transactions for budget control. Excluded by the specification.
