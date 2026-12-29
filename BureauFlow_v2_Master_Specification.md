# BureauFlow 2.0 — Procurement & Internal Operations

**Status:** Proposed product and engineering baseline, superseding v1.0. **Audience:** Claude Code and engineering team. **Mission:** prevent uncontrolled purchasing, reduce delays and reconcile delivery with supplier invoices. **Tagline:** From request to resolution.

## 0. Instructions for Claude Code
Read this entire document before coding. Inspect the repository and environment; preserve existing work. Treat this specification as authoritative over the old generic approval-platform plan. If existing code conflicts, propose a migration rather than deleting it. Produce a milestone plan, ADRs and a requirements-to-tests matrix. Implement one tested vertical slice at a time; stop for review after each milestone. Use idiomatic Go, strict TypeScript, explicit transactions and real business logic. Pin compatible stable dependencies and container versions. No paid services, external deployment, destructive commands or major scope changes without approval. Never invent test results, customer validation or production readiness. Report changed files, commands, test results, risks and next steps. Do not implement future features before core controls work.

## 1. Product discovery and commercial hypothesis
Initial customers: UAE construction, facilities management and service SMEs with roughly 20–200 employees, multiple projects or sites, and purchasing coordinated through email, chat and spreadsheets. Buyer: owner, operations or finance manager. Users: site engineers, project managers, procurement officers, receivers, finance and auditors. This is a hypothesis, not verified market demand. Alternatives include spreadsheets, accounting/ERP purchasing modules, procurement SaaS and general workflow tools. Differentiation hypothesis: fast onboarding, project-level spend controls, transparent fulfillment and lightweight reconciliation without replacing accounting.

Pain points: work stoppages from late materials, duplicate requests, overspending, unauthorized orders, inconsistent supplier quotations, missing delivery evidence, invoice discrepancies and repeated status follow-ups. Each feature must reduce effort, prevent loss or improve accountability. Do not build generic HR/CRM/ERP modules in V2.

### Discovery gate
Interview at least five relevant managers across three organizations. Ask them to walk through their last purchase, quantify delays and rework, show anonymized requisitions/POs/receipts/invoices, identify approval limits, accounting tools, tax treatment, connectivity and language needs, and discuss willingness to pilot/pay. Record evidence and counterexamples. Validate whether budget data is available and who owns it. Obtain consent before using customer documents. Build a clickable prototype or local vertical slice while discovery proceeds; do not claim product-market fit. Pilot with one consenting organization and compare baseline against actual results.

### Success metrics
Measure median and p90 time from submission to approval and delivery; manual follow-ups per request; percentage of requests recorded; overdue deliveries; budget exceptions; invoice discrepancies caught before authorization; active users and completion rate. Pilot hypotheses: 30% faster approval, 50% fewer follow-ups, complete traceability for participating requests. These are targets, not proven savings. Define measurement windows and denominators; do not equate flagged amounts with recovered cash.

## 2. Scope and release gates
**Pilot A:** tenant onboarding, users/roles, projects/sites, AED budgets, requisition line items, sequential approvals, reservations, supplier directory, manually entered quotations, PO issuance, partial goods receipts, invoice entry and three-way matching, manual payment recording, notifications, audit, basic dashboards. Single project and currency per requisition/PO; goods purchases only. Implement all as one coherent vertical slice before expanding.
**Pilot B:** exception approvals, configurable reminders and overdue tasks, exports, better quotation comparison, attachment scanning and operational hardening (scanning is mandatory before accepting untrusted files in any public pilot). **Later:** inventory, services procurement, parallel workflows, supplier portal, accounting integrations, OCR, AI, Arabic localization, mobile/offline, multi-currency, multi-project orders. No payment initiation, bank credentials, tax filing, general ledger, payroll, inventory valuation, arbitrary workflow scripting, GPU, Kubernetes or microservices in pilot. Payment recording is evidence of an external transaction, not money movement.

## 3. Roles and separation of duties
| Role | Responsibilities |
|---|---|
| Platform operator | Tenant lifecycle; no routine access to tenant content |
| Tenant admin | Membership, role and policy configuration |
| Requester/site engineer | Own drafts, submit, track, confirm delivery issues |
| Project manager | Assigned project approvals and visibility |
| Procurement officer | Suppliers, quotes, draft/issue authorized POs |
| Receiver | Record accepted/rejected quantities and evidence |
| Finance approver | Budget approvals, invoice review and payment authorization |
| Payment recorder | Record externally executed payments with reference |
| Auditor | Authorized read-only records and audit history |

Default deny. Check active membership, tenant, permission, project assignment and resource relationship on every operation. Roles can be combined only under explicit policy; prohibit self-approval, and require independent payment authorization from invoice entry/payment recording by default. Prevent last-admin removal. Admin cannot rewrite history or grant platform privileges. Small organizations unable to separate roles must use a documented, explicitly approved exception policy; never silently bypass controls. Permission keys follow resource.action (project.manage, budget.adjust, requisition.submit, approval.decide, po.issue, receipt.post, invoice.match, invoice.authorize, payment.record, audit.read etc.).

## 4. End-to-end business workflow
1. Requester selects project/site, cost category, required date, justification and item lines (description, unit, quantity, estimated unit price). Save draft; submit with idempotency key.
2. Validate project, policy, currency, positive quantities and amounts. Reserve estimated gross budget atomically or block with a budget exception. Snapshot published approval policy version. Create manager task and audit/outbox in same transaction.
3. Manager approves business need; rejection releases reservation. Procurement enters supplier quotations and compares total cost, delivery date and terms. Select quote with reason; if price exceeds reservation, require atomic additional reservation and finance review. Do not issue an order based solely on a requisition approval.
4. Finance authorizes final amount and supplier; issue immutable numbered PO and convert reservation to commitment atomically. Send or export PO; do not imply supplier accepted it unless recorded.
5. Receiver posts partial or full goods receipt by PO line, with accepted/rejected quantities and evidence. Prevent over-receipt by default. Rejected goods do not count as accepted. Corrections use reversal records, never destructive edits.
6. Finance enters supplier invoice and lines, references PO, checks duplicate supplier invoice number and performs three-way matching against accepted receipts and prior invoices. Mismatches block authorization until resolved by corrected invoice, receipt or documented authorized exception.
7. Authorize matched invoice; convert corresponding commitment into recognized spend (operational budget basis, not accounting ledger). Record externally made payments with amount, date and unique reference; support partial payment without double counting spend. Close only when required deliveries, invoice reconciliation and payment records are complete, or authorized cancellation/short-close resolves outstanding quantities and commitments.

## 5. Business rules and invariants
### Budget control
Use AED integer minor units (fils) for money; use exact decimal quantities with explicit precision, never float. Store tax amounts separately; pilot uses gross tax-inclusive budget basis, no automated UAE VAT compliance claims. Document rounding per line and reconcile totals server-side. Budget available = approved allocation + approved adjustments - active reservations - open commitments - recognized spend. All ledger movements are append-only with unique source/action keys. Lock budget row in a transaction, re-read balances, validate available amount, write movement and source state together. No negative availability unless an explicit authorized budget increase is posted first. Acquire locks in deterministic order. Cancellation/rejection releases only outstanding reservation; PO cancellation releases only unfulfilled/uninvoiced commitment. Recognized spend is not reduced by payment; credit/correction handling requires explicit reversal and audit. No negative balances or duplicate movements. Reconcile ledger and cached totals periodically. Example: AED 100k allocation, 65k recognized, 20k committed leaves 15k; 18k request blocked by 3k.

### Matching and payment
Match by PO line and unit; compare cumulative accepted receipt quantity minus previously allocated invoice quantity, agreed unit price, currency, tax and gross totals. Default tolerance zero; any future tolerance must be tenant policy and tested. Lock PO/receipt allocation rows during authorization. Never authorize same receipt quantity twice. Duplicate invoice uniqueness scoped to tenant + supplier + normalized invoice number; flag suspicious duplicates separately. Example: 100 units ordered at AED 50, 80 accepted, invoice for 100: flag 20 units/AED 1,000 before full authorization. Partial invoice for 80 can proceed if all other checks pass. Exceptions require reason, independent authorization and budget consistency; pilot can instead require correction and defer override functionality. Payment total cannot exceed authorized invoice amount. Do not automatically mark paid from email or AI output.

### States
Requisition: DRAFT -> IN_REVIEW -> APPROVED -> ORDERED; REJECTED/CANCELLED terminal before order. Approval task: PENDING -> APPROVED/REJECTED/CANCELLED. Quote: DRAFT -> RECORDED -> SELECTED/NOT_SELECTED. PO: DRAFT -> ISSUED -> PARTIALLY_RECEIVED -> RECEIVED -> CLOSED; CANCELLED only before receipt, short-close explicitly audited. Receipt: DRAFT -> POSTED -> REVERSED (only if downstream allocations safely reversed first). Invoice: DRAFT -> MATCH_PENDING -> MATCHED or EXCEPTION -> AUTHORIZED -> PARTIALLY_PAID -> PAID. Match status may be recalculated before authorization. Financial corrections use explicit compensating transactions. Enforce transitions in domain service and database constraints where feasible. Published workflow versions immutable; snapshot eligible approvers, check current permission at decision; no eligible approver means actionable error, not auto-approval. Sequential approvals first; no arbitrary scripts. Use UTC timestamps, Asia/Dubai display default, unique tenant-scoped document numbers with gaps allowed.

## 6. Functional acceptance criteria
| ID | Requirement / acceptance test |
|---|---|
| FR01 | Create tenant and admin membership atomically; invitations single-use, expiring and bound to verified email. |
| FR02 | Tenant admin creates projects/sites, assigns active same-tenant members; cross-tenant references rejected. |
| FR03 | Finance creates budget and approved adjustments; balance derived from auditable ledger. |
| FR04 | Requester creates multi-line draft; totals recalculated server-side; only owner edits eligible draft. |
| FR05 | Submit creates reservation, instance, first task, audit and outbox atomically; repeated request returns same result. |
| FR06 | Two concurrent AED 8k requests against AED 10k available cannot both reserve. |
| FR07 | Authorized approver decides once; self-approval denied; rejection releases reservation. |
| FR08 | Procurement records supplier and quotes; selection reason required; changed amount revalidated. |
| FR09 | PO issued only after final finance approval; immutable lines and unique number; commitment conversion once. |
| FR10 | Partial receipts supported; cumulative accepted quantity cannot exceed order without approved policy. |
| FR11 | Invoice duplicate blocked; matching detects price/quantity/currency/tax mismatch and previous allocations. |
| FR12 | Concurrent invoice authorization cannot allocate same receipt quantity twice. |
| FR13 | Payment recorder cannot exceed authorized balance; unique external reference; no second spend movement. |
| FR14 | Close/cancel/short-close enforces outstanding obligations and releases eligible commitments. |
| FR15 | Tenant-scoped inbox, search, timeline, comments, attachments and dashboards; unauthorized IDs reveal no content. |
| FR16 | Durable notifications, retries, audit records, export and overdue indicators. |
| FR17 | Backup restore, security tests, demo seed and reproducible local startup documented. |

## 7. Architecture and stack
Modular monolith Go API plus separate Go worker; PostgreSQL source of truth; no distributed transaction requirement. Domain modules communicate through explicit application interfaces and shared transaction orchestration for financial invariants. Avoid generic repository abstractions where sqlc suffices.

| Layer | Selected stack |
|---|---|
| Web | Next.js App Router, React, strict TypeScript, pnpm |
| UI | Tailwind CSS, shadcn/ui, accessible components, TanStack Table, Recharts |
| State/forms | TanStack Query, React Hook Form, Zod; Zustand only for justified UI state |
| API | Go, Chi, net/http, context, slog, go-playground/validator |
| Contracts | OpenAPI 3, oapi-codegen, generated TypeScript client |
| Data | PostgreSQL, pgx/pgxpool, sqlc, Goose migrations |
| Identity | Keycloak OIDC authorization code + PKCE; server-side Next.js session/BFF |
| Cache | Redis for rate limits and ephemeral cache, never authoritative budget or approval state |
| Files | Private S3-compatible object storage; local MinIO or compatible emulator; scanner such as ClamAV |
| Async | PostgreSQL transactional outbox, Go worker, bounded goroutines, SMTP adapter, local Mailpit |
| Telemetry | OpenTelemetry, Prometheus, Grafana, structured logs; Loki optional |
| Tests | Go testing, Testify, Testcontainers, Vitest, Playwright, k6 |
| CI/security | GitHub Actions, golangci-lint, govulncheck, Trivy, dependency scans |
| Deploy | Docker Compose, Caddy TLS, Linux VPS; optional Vercel frontend subject to plan terms |
| Later | NATS JetStream, gRPC, Temporal, Terraform, Kubernetes only if justified; Python/OCR/Ollama/vLLM for AI |

```mermaid
flowchart TD
 Browser --> Web[Next.js BFF]
 Web --> IdP[Keycloak]
 Web --> API[Go Chi API]
 API --> PG[(PostgreSQL)]
 API --> Redis[(Redis)]
 API --> S3[Private object storage]
 API --> IdP
 PG --> Worker[Go outbox worker]
 Worker --> Mail[Email provider]
 Worker --> S3
 API --> OTel[Telemetry]
 Worker --> OTel
```

## 8. Repository and module boundaries
```
bureauflow/
  apps/web/src/{app,components,features,lib,services,types}/
  apps/backend/cmd/{api,worker}/main.go
  apps/backend/internal/{identity,organization,authorization,project,budget,requisition,workflow,supplier,quotation,purchaseorder,receiving,invoice,payment,notification,attachment,audit,reporting}/
  apps/backend/internal/platform/{config,database,cache,http,telemetry,outbox,storage}/
  apps/backend/{migrations,queries,tests,go.mod,sqlc.yaml,Dockerfile}
  api/openapi.yaml
  packages/api-client/
  infrastructure/{docker,monitoring}/
  docs/{product,architecture,adr,security,runbooks}/
  .github/workflows/
  compose.yaml
  Makefile
  .env.example
  README.md
```
Each complex module: domain entities/rules, application use cases, infrastructure sqlc adapters, transport handlers/DTOs. Dependencies point inward. Composition root wires interfaces; context cancellation and deadlines propagate. No HTTP handler directly mutates financial tables. Shared transaction manager passes pgx transaction to participating repositories. Use typed domain errors and explicit authorization checks.

## 9. Database design
UUID primary keys; tenant-owned tables include organization_id, created_at, updated_at where mutable, composite unique (organization_id,id) and composite foreign keys to prevent cross-tenant links. Use check constraints for positive amounts/quantities, valid states and unique source actions. Index tenant + status + created_at, tenant + project, assigned user + pending status, document numbers and due dates. Use keyset pagination. RLS with non-owner app role, FORCE RLS where appropriate, SET LOCAL tenant context within transactions, fail closed; migration role separate. Worker uses explicit tenant-scoped processing and narrowly scoped claim privileges. Test pooled connection reuse and cross-tenant joins.

| Tables | Important fields and constraints |
|---|---|
| users, organizations, memberships, invitations | OIDC issuer+subject unique; tenant slug; membership status; hashed invitation token/expiry |
| roles, permissions, member_roles, role_permissions | Tenant-scoped role assignments |
| departments, projects, sites, project_members | project code, status, site project FK, member role |
| budgets, budget_adjustments, budget_movements | project/category/currency unique; signed movement type, amount, source ID/action unique; approved adjustments |
| requisitions, requisition_lines | project/site, requester, state, required date, policy version; qty, unit, estimate, tax, gross |
| workflows, workflow_versions, workflow_steps, workflow_instances, approval_tasks, approval_actions | immutable versions, ordered steps, target role/member, decision reason; unique active step per instance |
| suppliers, quotations, quotation_lines | supplier code, normalized name, terms, delivery estimate, selected reason, requisition line reference |
| purchase_orders, purchase_order_lines | unique PO number, selected quote, approval snapshot, immutable price/qty/tax, requisition line FK |
| goods_receipts, goods_receipt_lines | PO, receiver, delivery reference, accepted/rejected qty, reversal reference |
| invoices, invoice_lines, invoice_matches | supplier invoice normalized unique, PO line, price/qty/tax, match result and reasons |
| invoice_receipt_allocations | invoice line, receipt line, allocated qty; cumulative allocation checked transactionally |
| payment_records | invoice, external reference unique per tenant, amount, paid_at, recorder |
| comments, attachments | authorized resource link, private object key, hash, scan status; avoid unchecked polymorphic references |
| notifications, outbox_events, idempotency_keys, audit_logs | event dedupe, attempts, lease, next retry, actor/action/correlation, sanitized before/after |

```mermaid
erDiagram
 ORGANIZATION ||--o{ PROJECT : owns
 PROJECT ||--o{ BUDGET : allocates
 BUDGET ||--o{ BUDGET_MOVEMENT : records
 PROJECT ||--o{ REQUISITION : requests
 REQUISITION ||--|{ REQUISITION_LINE : contains
 REQUISITION ||--o{ QUOTATION : compares
 SUPPLIER ||--o{ QUOTATION : offers
 REQUISITION ||--o{ PURCHASE_ORDER : authorizes
 PURCHASE_ORDER ||--|{ PURCHASE_ORDER_LINE : contains
 PURCHASE_ORDER ||--o{ GOODS_RECEIPT : receives
 GOODS_RECEIPT ||--|{ GOODS_RECEIPT_LINE : contains
 PURCHASE_ORDER ||--o{ INVOICE : billed
 INVOICE ||--|{ INVOICE_LINE : contains
 INVOICE_LINE ||--o{ INVOICE_RECEIPT_ALLOCATION : allocates
 GOODS_RECEIPT_LINE ||--o{ INVOICE_RECEIPT_ALLOCATION : supports
 INVOICE ||--o{ PAYMENT_RECORD : settles
```
Pilot may restrict one PO per requisition; document constraint and do not silently support split orders. Design migrations and exact schema before implementing each slice.

## 10. API contract
Prefix /api/v1; tenant context from verified membership and explicit organization selection, never trust arbitrary header alone. OpenAPI source of truth; generate Go/TS types. JSON response data/meta; RFC 9457 problem details for errors. HTTP 400 malformed, 401 unauthenticated, 403 forbidden, 404 inaccessible resource, 409 state/idempotency conflict, 422 business validation, 429 rate limit. Idempotency-Key for financial mutations; scope by tenant/actor/operation, hash payload, replay response for same hash, reject changed payload. Use optimistic version or row lock as appropriate. Never expose raw SQL errors.

| Method | Endpoint |
|---|---|
| GET | /me |
| POST | /organizations, /invitations, /invitations/accept |
| GET/POST | /projects, /sites, /budgets |
| POST | /budgets/{id}/adjustments |
| GET | /budgets/{id}/movements |
| GET/POST | /requisitions |
| GET/PATCH | /requisitions/{id} |
| POST | /requisitions/{id}/submit, /cancel |
| GET | /approval-tasks |
| POST | /approval-tasks/{id}/approve, /reject |
| GET/POST | /suppliers, /requisitions/{id}/quotations |
| POST | /quotations/{id}/select |
| GET/POST | /purchase-orders |
| POST | /purchase-orders/{id}/submit-for-approval, /issue, /cancel, /short-close, /close |
| GET/POST | /purchase-orders/{id}/receipts |
| POST | /receipts/{id}/post, /reverse |
| GET/POST | /invoices |
| POST | /invoices/{id}/match, /authorize, /payments |
| GET | /dashboard/summary, /reports/spend, /reports/overdue, /audit-logs, /notifications |
| POST | /attachments/initiate, /attachments/{id}/complete, /notifications/{id}/read |

Abbreviated action paths above inherit the preceding resource prefix. Define exact schemas, pagination, filters and examples in OpenAPI. Example line: {"description":"Electrical cable","quantity":"100.000","unit":"m","unit_price_minor":5000,"currency":"AED"}. Use integer JSON money with safe bounds or string encoding if beyond JS safe integer. Include trace ID and field-level errors.

## 11. Frontend requirements
Responsive desktop/tablet/mobile browser; accessible keyboard navigation, labels, focus, loading/empty/error states, confirmation for irreversible actions. Four role-based workspaces: requester, procurement, finance, management; receiver uses mobile-friendly receipt screen. Routes: /login, /onboarding, /dashboard, /projects, /projects/[id]/budgets, /requisitions, /requisitions/new, /requisitions/[id], /approvals, /suppliers, /quotations/[id], /purchase-orders, /purchase-orders/[id], /receipts/new, /invoices, /invoices/[id], /reports, /audit-logs, /settings. Show available budget, commitment and recognized spend distinctly; show status timeline, owner, required date, next action and reason for blocked action. Quote comparison displays price, tax, delivery and terms; never automatically choose lowest price. Matching screen shows ordered/accepted/already allocated/invoiced quantities and discrepancies per line. Dashboard includes approval duration, overdue deliveries, open commitments and exception queue. UI permission hiding is convenience, not security. Use server-side authorization and avoid storing access tokens in localStorage.

## 12. Async processing and reliability
Write outbox event in same transaction as business mutation. Worker claims bounded batches with SKIP LOCKED or lease-based claim; do not hold DB transaction across network calls. Lease expiry, exponential backoff with jitter, max attempts, dead-letter state and audited manual replay. At-least-once delivery; consumers dedupe by event ID + recipient/action. Email provider may duplicate after crash; document limitation. Events: requisition.submitted, approval.decided, budget.reserved/released, po.issued, receipt.posted, invoice.exception/authorized, payment.recorded. In-app notifications durable and tenant scoped. Scheduler identifies overdue requests/POs and dedupes reminders by rule/time window. Graceful shutdown, bounded goroutines, timeouts, health/readiness checks and connection pool limits. Redis outage must not bypass security controls; document fail-closed rate-limit behavior and availability tradeoff.

## 13. Security and compliance
OIDC code+PKCE, validate issuer/audience/signature/expiry and access-token type, rotate JWKS, short-lived tokens, server-side session with Secure HttpOnly SameSite cookies, CSRF/origin protection. BFF forwards authenticated requests; Go independently checks token and tenant membership. TLS, least privilege DB/storage roles, parameterized queries, no public buckets. Presigned upload scoped to tenant/key, size limits, MIME/magic validation, quarantine, scan before download, short-lived signed download after authorization. No sensitive values in logs or telemetry. Audit append-only at application level with restricted DB privileges; not inherently tamper-proof against privileged DB operators. Backups encrypted and restore tested. Threat model: IDOR, tenant leakage, privilege escalation, self-approval, race conditions, duplicate payments, malicious attachments, CSRF, XSS, SSRF, secret exposure. No claim of UAE regulatory or tax compliance; validate applicable privacy, retention, data residency and VAT requirements with qualified experts before commercial rollout. Use fictional seed data only.

## 14. Testing and quality gates
Unit: money/rounding, state transitions, budget ledger, approval policy, matching and authorization. Integration with real PostgreSQL: migrations, RLS, composite FKs, atomic reservation/commitment conversion, concurrent approvals, duplicate invoices, receipt allocations, partial payments, cancellation and outbox rollback. E2E: register tenant, create project/budget, submit, approve, select quote, issue PO, receive partial goods, block mismatched invoice, correct invoice, authorize, record payment, close. Negative tests: two tenants, self-approval, revoked membership, invalid transitions, stale version, changed idempotency payload, missing approver, overspend, over-receipt, overpayment, malicious file. Worker tests: crash/retry/dedupe/lease expiry. Run go test ./..., go test -race ./..., lint, govulncheck, frontend typecheck/lint/test/build, Playwright, migration smoke and container scan. Coverage target 80% for core domain logic; coverage not substitute for invariants. Load test with k6 and publish actual results. No milestone complete with failing mandatory tests.

## 15. Deployment and operations
Local Docker Compose: PostgreSQL, Redis, Keycloak, object storage, Mailpit, API, worker, web; monitoring optional profile. Make targets setup, dev, migrate, generate, seed, test, lint, build, down. .env.example contains placeholders only. Keycloak realm import for dev, separate production realm/client secrets. CI builds immutable images, runs tests and scans, deploys only after approval. Run migrations as separate job; backup before risky migration; forward-fix or documented rollback. Single VPS with Caddy TLS is acceptable for demo, not HA. No GPU required. Vercel optional; verify commercial plan terms and BFF connectivity. Estimate actual hosting after sizing; no guaranteed price. Monitor API latency/error rate, DB pool, outbox backlog/age, worker failures, disk, backup age, budget reconciliation errors. Runbooks for outage, stuck jobs, failed migrations, tenant leakage and restore. Proposed production objectives: p95 reads <200ms, writes <500ms under agreed workload, notification <60s normal load, RPO 24h/RTO 4h, 99.9% availability only after appropriate infrastructure; not measured or promised. Start load scenario 100 tenants, 10k users, 500 active concurrent users as stretch target, validate on chosen hardware.

## 16. Implementation milestones
0. Discovery: interview script, evidence log, prototype, baseline metrics, scope ADR. Gate: validate pain or revise hypothesis.
1. Foundation: repo, Go/Next.js, Compose, CI, health checks, OpenAPI, migrations, seed, README. Gate: clean reproducible startup and tests.
2. Identity/tenancy/projects: Keycloak, memberships, RBAC, RLS, project/site setup. Gate: cross-tenant and privilege tests.
3. Budget/requisition/approval: ledger, concurrency, policy versioning, approval inbox. Gate: overspend and duplicate approval tests.
4. Supplier/quote/PO: comparison, final finance approval, reservation conversion, immutable PO export. Gate: no unauthorized or duplicate order.
5. Receiving/invoice/payment: partial receipt, matching, allocation, external payment record, close. Gate: mismatch and concurrency scenarios pass.
6. UX/notifications/reporting: four workspaces, timeline, dashboards, overdue indicators, audit and secure attachments. Gate: end-to-end usability and security checks.
7. Hardening/deployment: load tests, backup restore, threat model, runbooks, demo video, deploy with approval. Gate: actual results documented.
8. Customer pilot: consent, baseline, training, feedback, measured outcomes and prioritized improvements. No expansion without evidence.
9. Optional AI/integrations: OCR extracts invoice/quote fields into draft with provenance/confidence and human verification; natural-language request drafting; anomaly flags. Go remains authoritative. No AI approval, payment or budget mutation. Evaluate extraction accuracy on consented anonymized documents; defend against prompt injection and tenant data leakage.

## 17. Definition of done and documentation
Each milestone: working code, migrations, tests, OpenAPI updates, accessibility checks, security review, documented assumptions and reproducible commands. Maintain PRODUCT_VISION.md, DISCOVERY.md, PRD.md, BRD.md, HLD.md, LLD.md, DATABASE_DESIGN.md, SECURITY.md, THREAT_MODEL.md, TESTING_STRATEGY.md, DEPLOYMENT.md, ROADMAP.md, ADRs and runbooks. Use Mermaid for diagrams. Provide demo script showing a budget exception and invoice discrepancy, not just happy-path CRUD. Record all decisions and unresolved questions. Proposed license Apache-2.0 subject to owner approval; product name/trademark/domain not checked. No implementation, market validation, legal review or performance testing has been completed by this specification.

## 18. Initial Claude prompt
Read BureauFlow_v2_Master_Specification.md completely. It supersedes the generic BureauFlow v1 plan. Act as principal product engineer, Go/Next.js architect and security engineer. Inspect the existing repository, identify conflicts with v1, propose a migration and milestone plan, and implement Milestone 1 only after presenting the plan. Preserve business invariants, avoid paid services and unnecessary infrastructure, run tests and report actual results. Stop for review before the next milestone. Maintain a discovery backlog; never claim customer validation without evidence.
