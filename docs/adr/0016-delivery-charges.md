# ADR 0016: Delivery and similar charges are extra order lines

Status: proposed · Date: 2026-12-29

## Context
Suppliers often charge delivery separately ([Q3](../product/OPEN_QUESTIONS.md)). Hiding it in unit prices would make every such invoice fail the zero-tolerance match.

## Decision
A quotation may add up to five `CHARGE` lines beside its `GOODS` lines. A charge has a description, one unit named `lot`, a price and a tax rate, and no requisition line. It then behaves like any other line: the receiver accepts the lot, or part of it, and the invoice is matched against that.

## Consequences
No special rule in receipts, matching or the ledger. The receiver must confirm the charge, which is one extra click. Charges raise the quote's total, so they are part of the comparison and of the budget check.

## Alternatives
Matching charges by amount without a receipt: a second matching method to build and test. No support: likely to fail with the first real supplier.
