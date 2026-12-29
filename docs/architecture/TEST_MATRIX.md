# Requirements-to-Tests Matrix

Status: slices 1 to 6 have tests: FR01–FR16 and N01–N14. FR15 is checked for every route that exists so far. All property tests exist. Everything else is planned. Mark a row done only with a passing CI run.

Integration tests use real PostgreSQL through Testcontainers and connect as `bf_app` or `bf_worker`, never as the owner, so RLS and grants are really exercised.

All tests live in `tests/<package>`, apart from the code they test, so they use only exported functions. `tests/dbtest` starts the test database.

## Functional requirements

| ID | Slice | Key tests |
|---|---|---|
| FR01 | 2 | Organization and admin are created together, or neither; invitation refused when expired, reused, unverified or for another email |
| FR02 | 2, 3b | Admin creates project and site; assigning another tenant's member fails; two simultaneous edits of a project cannot undo each other |
| FR03 | 3 | New budget is zero; approved adjustment changes it; self-approval refused; totals equal the ledger |
| FR04 | 3 | Client totals ignored; rounding cases; only the owner edits; stale version gives 409 |
| FR05 | 3 | Failure injected after each step leaves nothing behind; repeated key returns the same response; changed content gives 409 |
| FR06 | 3 | **Two simultaneous AED 8,000 requests against AED 10,000: exactly one succeeds**, repeated 100 times |
| FR07 | 3 | Two simultaneous decisions: one wins; requester refused; rejection restores the available amount |
| FR08 | 4 | Reason required; higher price reserves the difference or fails; incomplete quote cannot be selected |
| FR09 | 4 | Issue refused before approval; two simultaneous issues commit once; issued lines cannot change |
| FR10 | 5 | Several partial receipts; over-receipt refused; rejected goods not counted |
| FR11 | 5 | Duplicate number refused despite spacing or case; each mismatch code triggered alone; 100 invoiced against 80 accepted flags 20 |
| FR12 | 5 | Two simultaneous authorizations cannot share a received quantity |
| FR13 | 5 | Overpayment refused; the same reference is refused twice on one invoice but accepted on another; budget unchanged by payment; reversing a payment and an invoice restores every total exactly ([ADR 0015](../adr/0015-correcting-invoices-and-payments.md)) |
| FR14 | 4, 5 | Close refused with open obligations; cancel and short-close release the right commitment; close works when a remainder is worth 0 fils |
| FR15 | 2–6 | Every endpoint tested with a second tenant: 404 and no content. Lists, search, comments, timelines, dashboard and reports show each role only what it may open |
| FR16 | 3, 6 | Worker crash, retry, lease expiry and dead-letter; one notification per event and recipient; the right people for every event, and only those who may read the document; one reminder a week |
| FR17 | 1, 7 | Clean checkout starts from documented commands; `make trial` deploys the production setup, backs it up, destroys it, restores it and compares every row, right and file |

## Negative and security tests

| ID | Slice | Test |
|---|---|---|
| N01 | 2 | Table-driven: every route with another tenant's IDs and with a forged organization header |
| N02 | 2 | Two tenants share one pooled connection; no context returns nothing; every tenant table has forced RLS (read from the catalogue, so new tables cannot be missed) |
| N03 | 2 | Own-role change, blocked combinations and last-admin removal refused, including two simultaneous removals |
| N04 | 3–5 | SOD1–SOD5, each with a user who holds every relevant role |
| N05 | 2 | Membership revoked between two requests using the same token |
| N06 | 2 | Expired, wrong issuer, wrong audience, wrong algorithm, ID token used as access token |
| N07 | 2 | Injection strings in every filter and text field |
| N08 | 3 | `bf_app` cannot update or delete ledger, audit or decision rows |
| N09 | 1 | Logs captured in a test contain no token or email; database errors are hidden |
| N10 | 2 | Limits apply; behaviour with Redis stopped matches ADR 0013 |
| N11 | 3 | `available_minor` absent without `budget.read` |
| N12 | 4 | An issued PO prints the same after its supplier is changed |
| N13 | 6 | File replaced during or after the scan, wrong type, oversized file, password-protected file, zip bomb and test virus are never downloadable; scanner stopped releases nothing |
| N14 | 6 | CSV text starting with a formula sign is neutralised; notifications of another member are invisible; the worker's role cannot read amounts |

## Property tests
- Any random sequence of valid budget actions keeps the available amount at or above zero, and totals equal to the ledger.
- Any random sequence of receipts, invoices, short-closes and reversals ends with zero commitment, and the order can be closed.
- Go and PostgreSQL rounding agree on random inputs.

## Gates
Every slice must pass: `go test ./...`, `go test -race ./...`, golangci-lint, govulncheck, migrations up from empty, generated code up to date, and at least 80% coverage of core domain packages.
