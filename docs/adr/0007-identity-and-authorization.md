# ADR 0007: Keycloak for identity, our database for authority

Status: accepted · Date: 2026-12-29

## Context
Login must be secure and standard. Permissions depend on projects and documents that Keycloak does not know.

## Decision
Keycloak issues short-lived tokens for audience `bureauflow-api`. The API validates them and ignores any roles inside. Roles, scopes and [separation-of-duties rules](../architecture/LLD.md#separation-of-duties) are read from our database inside each transaction. Invitations bind to a verified email. Any user with a verified email may create an organization; suspending one is an operator command, not a public API.

## Consequences
Revoking access works immediately, without waiting for a token to expire. Permission checks cost a query per request.

## Alternatives
Roles in tokens: stale until expiry, and they would spread business rules into Keycloak. **Pilot limit:** the small-company exception policy is not built, so at least two people are required.
