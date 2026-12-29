# Load test

Measured on 2026-12-29 with `make load`. **All targets of the specification were met**: 95% of reads within 200 ms, 95% of writes within 500 ms, with 500 people at the same time.

## Setup
- **Computer:** a laptop (Apple M1 Pro). Docker had 8 processors and 8 GB, shared by the API, PostgreSQL, the worker and the load generator. No network in between and no proxy or web app in front, so users will see somewhat longer times.
- **Data:** 100 companies with 550 users, 248,000 old requests, 50,000 of them in one company; 565 MB.
- **People:** they open lists, requests and dashboards, search, raise requests and approve them, and pause 1 to 3 seconds between steps. One in ten works for the largest company.
- **Not covered:** orders, invoices, payments, files and reports under load; login; hours of continuous use.

## Results

| People | Requests per second | | median | 95% within | 99% within | slowest |
|---|---|---|---|---|---|---|
| 250 | 143 | Reading | 4 ms | 10 ms | 15 ms | 53 ms |
| | | Searching | 4 ms | 10 ms | 34 ms | 40 ms |
| | | Writing | 9 ms | 13 ms | 20 ms | 40 ms |
| 500 | 292 | Reading | 5 ms | 12 ms | 24 ms | 164 ms |
| | | Searching | 4 ms | 10 ms | 30 ms | 112 ms |
| | | Writing | 10 ms | 17 ms | 37 ms | 158 ms |

No answer was wrong.

- **One budget, 50 people, no pauses:** 1,200 requests for a budget with room for 1,000. Exactly 1,000 were accepted and 200 refused. 95% of the answers came within 284 ms, the slowest after 526 ms.
- **Search** among the 50,000 requests of one company takes about 60 ms, although it has no index. It grows with the size of the company, so look at it again when one passes 150,000 documents.
- **Nightly reconciliation** of everything took under a second and found no differences.
- **Emails and notifications** of the busiest minute were done 18 seconds later.

**Noise:** other programs were running on the laptop. An earlier run of the same version, with more going on, had 95% of the reads within 246 ms at 500 people. Measure again on the real server before promising numbers to a customer.

## What the test found
The first run missed the targets by far: 95% of reads within 2.9 seconds, and 23 of 1,200 rivals for the budget got an error. The averages looked fine; only the slowest answers gave it away.

| Problem | Cause | Correction |
|---|---|---|
| Showing the approvals of one request read the requests of **all** companies | With row-level security, PostgreSQL uses an index only for conditions it knows to be harmless. `COALESCE` is not one of them | `CASE`, which means the same and is allowed. 7,300 pages became 18 |
| The approval inbox sorted all tasks to show 25 | No index in the order of the page | One index |
| Lists with optional filters used one general plan | PostgreSQL reuses plans of prepared statements | Every query is planned for its real filters |
| A few people waited 10 seconds for a busy budget and got an error | A row lock lets newcomers overtake | A fair line in front of the lock |

**Lesson:** examine slow queries as the role `bf_app`. An administrator bypasses row-level security and sees a different, faster plan. `TestLookupsDoNotReadEveryDocument` and `TestABusyBudgetServesEverybodyInTurn` keep these from coming back.
