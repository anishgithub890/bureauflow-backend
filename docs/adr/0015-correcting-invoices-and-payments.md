# ADR 0015: Correct invoices and payments by reversing them

Status: accepted · Date: 2026-12-29

## Context
The specification forbids destructive edits but defines no way to correct an authorized invoice or a wrongly recorded payment ([Q1 and Q2](../product/OPEN_QUESTIONS.md)). Mistakes will happen, so both need a way out before slice 5.

## Decision
- A **payment** can be reversed with a reason. Its row stays, marked `REVERSED`, and no longer counts as paid. Its reference may be used again on that invoice.
- An **authorized invoice** can be reversed with a reason, once nothing is paid on it. The new state is `REVERSED`, which is final. The corrected invoice is entered as a new one, so the supplier's number becomes free again.
- Reversing an invoice writes one `REVERSE_RECOGNITION` movement that undoes the exact amounts of its `RECOGNIZE` movement, and frees the received quantities it used.
- Reversing a payment on a `CLOSED` order reopens the order to `RECEIVED`.
- Reversals use the existing permissions `payment.record` and `invoice.authorize`. They need no second person: they release no money, and a new invoice needs independent authorization again.

## Consequences
History stays complete and every mistake has a way out. If the budget was used elsewhere in the meantime, a reversal can fail by a few fils of rounding with `budget_exceeded`; a small budget adjustment solves that.

## Alternatives
Credit notes: closer to accounting practice, but they need partial amounts and matching of their own. Revisit after the pilot. Editing the record: forbidden by the specification.
