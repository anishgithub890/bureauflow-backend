# Threat Model

Status: controls T01–T05, T07–T17 and T20–T24 are implemented for everything built so far; the rest is design. Nobody other than the author has reviewed them yet. Test IDs refer to the [test matrix](../architecture/TEST_MATRIX.md). Reviewed again at each slice.

## What we protect
1. Separation between tenants
2. Budget, order, invoice and payment integrity
3. Supplier prices and personal data
4. Credentials and tokens
5. The audit history

## Who might attack
An outsider; a user of another tenant; an insider trying to approve or pay their own request; a malicious supplier document; a compromised dependency or operator account.

## Threats and controls

| ID | Threat | Controls | Tests |
|---|---|---|---|
| T01 | Reading another tenant's data by guessing an ID | Membership check, forced RLS, tenant in foreign keys, 404 for hidden resources | FR02, FR15, N01 |
| T02 | Tenant context leaking through a pooled connection | Context is transaction-local; missing context returns nothing | N02 |
| T03 | Forged `X-Organization-Id` | Header only selects among verified memberships | N01 |
| T04 | Raising one's own privileges | Nobody edits their own roles; fixed role permissions; last-admin rule | N03 |
| T05 | Approving or paying one's own request | SOD1–SOD5 checked on each document | FR07, FR13, N04 |
| T06 | One person using two accounts | Verified email per invitation; audit. **Not fully preventable** | – |
| T07 | Overspending through simultaneous requests | Budget row lock and database check | FR06 |
| T08 | Paying for the same goods twice | Allocation locks, quantity checks, unique supplier invoice number | FR11, FR12 |
| T09 | Repeated request creates a second effect | Idempotency key and unique ledger source | FR05, FR13 |
| T10 | Continued access after removal | Membership read from the database on every request | N05 |
| T11 | Stolen or forged token | Signature, issuer, audience, expiry and type checks; short lifetime; BFF keeps tokens out of the browser | N06 |
| T12 | Invitation stolen or guessed | Random 256-bit token, only its hash stored, single use, expiry, verified email match, one generic error | FR01 |
| T13 | SQL injection | Parameterised queries through sqlc | N07 |
| T14 | Rewriting history | No update or delete privilege on ledger, audit or decisions. **A database superuser still could** | N08 |
| T15 | Secrets or personal data in logs | Allow-list of logged fields; database errors never returned | N09 |
| T16 | Flooding or brute force | Rate limits per user, body limits, timeouts, page limits. Caddy limits requests per address before they reach anything, and sign-in attempts to 20 a minute | N10, `make trial` |
| T17 | Malicious upload | Quarantine, type taken from the content, scan, rejection of files that cannot be looked into, and download of only the scanned bytes. Separate storage keys and database rights: the API cannot release a file ([ADR 0017](../adr/0017-file-storage-and-scanning.md)) | N13 |
| T18 | CSRF and XSS | SameSite cookies, origin checks, output escaping in the BFF and UI | UI phase |
| T19 | Server-side request forgery | The API fetches no user-supplied URL; Keycloak and SMTP hosts come from configuration | review |
| T20 | Vulnerable dependency or image | Pinned versions; govulncheck and Trivy in CI | CI |
| T21 | Misuse of the RLS-bypassing functions | Few functions, fixed `search_path`, minimal grants, review required. Those for monitoring return record IDs but no amounts, and only the worker may call them | N02 |
| T22 | Budget balance revealed to someone without access | The error shows only the shortfall unless the actor has `budget.read` | N11 |
| T23 | Spreadsheet formula hidden in a request and run by whoever opens an export | Formula signs neutralised in CSV files; every download audited | N14 |
| T24 | Changing supplier details after approval | Printed details are fixed at issue; supplier changes are audited. **No bank details are stored** | N12 |
| T25 | Losing the data, or an attacker destroying it | Encrypted backups at another provider, rehearsed restore. **The server's key can also delete backups**: turn on object lock there | FR17 |

**T22 remainder:** a requester can still infer the balance from the shortfall and their own total. Hiding the shortfall would make the error much less useful, so this is accepted unless the owner disagrees.

**Amounts in the audit log:** a tenant admin cannot open requisitions or budgets, but has `audit.read`, and audit entries include amounts. An audit trail without amounts would be of little use, so this is accepted unless the owner disagrees.

## Privileged operators
Platform operators have no tenant access through the API. Whoever holds the database owner credentials can read everything. That access must be limited, logged by the host and covered in customer agreements.

## Not claimed
No UAE privacy, data residency, retention or VAT compliance is claimed. Qualified advice is needed before commercial use.
