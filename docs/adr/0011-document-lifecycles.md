# ADR 0011: Filling gaps in document lifecycles

Status: accepted · Date: 2026-12-29

## Context
The specification's state lists leave some outcomes undefined.

## Decision
- **PO approval:** add `PENDING_APPROVAL` and `APPROVED`. A rejected PO returns to `DRAFT`.
- **Changing supplier:** cancel the unissued PO and select another quote. The requisition stays `APPROVED` and keeps its reservation.
- **Cancelling an issued PO:** the commitment is released and the requisition stays `ORDERED` for good. Buying again needs a new request.
- **One live PO per requisition,** covering all its lines. Split orders are refused.
- **Invoice mistakes:** add `VOIDED`, before authorization only, which frees the supplier's invoice number.
- **Budget period:** a budget covers the whole project, with no monthly or yearly limit.

## Consequences
Every document has a defined way out except two, listed as [open questions](../product/OPEN_QUESTIONS.md): correcting an authorized invoice and correcting a recorded payment.

## Alternatives
Reopening requisitions after a cancelled order: rejected, because the old approval may no longer be valid.
