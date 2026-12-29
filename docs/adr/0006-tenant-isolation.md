# ADR 0006: Three layers of tenant isolation

Status: accepted · Date: 2026-12-29

## Context
Leaking one customer's data to another is the most damaging failure possible.

## Decision
(1) Go checks membership on every request. (2) Forced row-level security filters every query by the transaction's tenant. (3) Foreign keys include the tenant. A missing tenant returns no rows. The client's `X-Organization-Id` header only selects among verified memberships.

## Consequences
One mistake in one layer does not leak data. Every query must run in a tenant transaction, including reads.

## Alternatives
A database or schema per tenant: stronger separation, but heavy to migrate and operate for small customers.
