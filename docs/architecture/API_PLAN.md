# API Plan for Slices 3b to 7

Status: proposed 2026-12-29. This lists every endpoint still to come. Exact schemas are added to [`openapi.yaml`](../../api/openapi.yaml) as the first step of each slice, so the frontend can start on them while the backend is built.

All conventions of the current contract apply. **K** means the call needs an `Idempotency-Key`. **V** means the body carries the `version` it is based on.

## Slice 3b: what the web app needs

| Method and path | Permission | Notes |
|---|---|---|
| GET /permissions | any active member | The caller's own permissions and scopes, for menus and buttons |
| GET /projects/{id} | project.read | Includes `members` (ID and name) for callers with `project.manage` |
| PUT /projects/{id}/members | project.manage | V added: prevents two admins from overwriting each other |
| PATCH /projects/{id} | project.manage | V. Name; archive or reactivate. The code never changes |
| PATCH /sites/{id} | project.manage | Name, address, active |
| PATCH /cost-categories/{id} | project.manage | Name, active |
| GET /invitations | member.manage | Open invitations; never the token |
| POST /invitations/{id}/revoke | member.manage | To send again, revoke and invite once more |

`PUT /projects/{id}/members` changes its request body, which breaks the current frontend call. Both sides change together.

## Slice 4: supplier, quotation, purchase order

| Method and path | Permission | Notes |
|---|---|---|
| GET, PATCH /organization | any member; member.manage | V. Legal name, address and tax number for printed orders |
| GET /suppliers, /suppliers/{id} | supplier.read | Filter by status and text |
| POST /suppliers, PATCH /suppliers/{id} | supplier.manage | V on PATCH. Deactivate instead of delete |
| GET /requisitions/{id}/quotations | quotation.read | With lines, for side-by-side comparison |
| POST /requisitions/{id}/quotations | quotation.manage | Creates a draft |
| GET /quotations/{id} | quotation.read | |
| PATCH /quotations/{id} | quotation.manage | V. Drafts only |
| POST /quotations/{id}/record | quotation.manage | V. Checks that it is complete, then fixes it |
| POST /quotations/{id}/select | quotation.manage | K. Reason required |
| GET /purchase-orders, /purchase-orders/{id} | po.read | Filter by state, project, supplier, requisition |
| POST /purchase-orders | po.manage | K. From a selected quotation |
| PATCH /purchase-orders/{id} | po.manage | V. Delivery date, address and notes; drafts only |
| POST /purchase-orders/{id}/submit-for-approval | po.manage | K, V |
| POST /purchase-orders/{id}/issue | po.issue | K |
| POST /purchase-orders/{id}/cancel | po.manage; po.issue once issued | K. Reason required |

Approval uses the existing `/approval-tasks` endpoints; `subject_type` becomes `PURCHASE_ORDER`.

## Slice 5: receipt, invoice, payment

| Method and path | Permission | Notes |
|---|---|---|
| GET /purchase-orders/{id}/receipts, /receipts/{id} | po.read | |
| POST /purchase-orders/{id}/receipts | receipt.post | Creates a draft |
| PATCH /receipts/{id} | receipt.post | V. Drafts only |
| POST /receipts/{id}/post | receipt.post | K, V |
| POST /receipts/{id}/reverse | receipt.post | K. Reason required |
| POST /purchase-orders/{id}/short-close | po.issue | K. Reason required |
| POST /purchase-orders/{id}/close | po.manage | K |
| GET /invoices, /invoices/{id} | invoice.read | Detail shows ordered, accepted, already invoiced and invoiced quantity per line |
| POST /invoices | invoice.enter | K |
| PATCH /invoices/{id} | invoice.enter | V. Only by the person who entered it, before authorization |
| POST /invoices/{id}/match | invoice.enter or invoice.authorize | Returns every mismatch |
| POST /invoices/{id}/void | invoice.enter | K. Before authorization; reason required |
| POST /invoices/{id}/authorize | invoice.authorize | K |
| POST /invoices/{id}/reverse | invoice.authorize | K. Reason required ([ADR 0015](../adr/0015-correcting-invoices-and-payments.md)) |
| GET /invoices/{id}/payments | invoice.read | |
| POST /invoices/{id}/payments | payment.record | K |
| POST /payments/{id}/reverse | payment.record | K. Reason required |

## Slice 6: notifications, attachments, reports

| Method and path | Permission | Notes |
|---|---|---|
| GET /notifications, POST /notifications/{id}/read, /notifications/read-all | own only | List includes the unread count |
| GET, POST /requisitions/{id}/comments; the same for purchase orders and invoices | read access to the document | Comments cannot be changed or deleted |
| GET /requisitions/{id}/timeline; the same for purchase orders and invoices | read access to the document | Who did what and when, without amounts |
| POST /attachments/initiate | write access to the document | Returns a signed upload URL |
| POST /attachments/{id}/complete | the uploader | Queues the scan |
| GET /attachments/{id}/download | read access to the document | Signed URL, valid 60 s, only for clean files |
| GET /dashboard/summary | per section | Leaves out sections the caller has no permission for |
| GET /reports/spend | budget.read | By project and category |
| GET /reports/overdue | per section | Late approvals, requests and deliveries |
| GET /reports/{spend,overdue}.csv | as above | At most 10,000 rows; audited |
| `q` on lists of requisitions, orders, invoices and suppliers | as the list | Matches number, title text or supplier name |

## Slice 7
No tenant endpoints. Metrics are served on a separate internal port.

## New permissions

Two reads are missing from today's catalogue. Slice 4's migration adds them to the fixed roles of every organization.

| Permission | Roles |
|---|---|
| supplier.read | procurement, finance approver, payment recorder, auditor (ORG) |
| quotation.read | procurement, finance approver, auditor (ORG); project manager (PROJECT) |
