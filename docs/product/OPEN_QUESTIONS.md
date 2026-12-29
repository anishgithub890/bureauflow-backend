# Open Questions

Each has a working default, so none blocks building. "Needed by" is when changing the answer becomes expensive.

| # | Question | Default | Needed by |
|---|---|---|---|
| Q1 | How is a mistake in an **authorized invoice** corrected? The specification requires reversals but defines no flow. | Reverse it and enter a new one ([ADR 0015](../adr/0015-correcting-invoices-and-payments.md)) | Slice 5 |
| Q2 | How is a wrongly **recorded payment** corrected? | Reverse it with a reason (ADR 0015) | Slice 5 |
| Q3 | Suppliers often charge **delivery separately**. How is it ordered and matched? | Extra charge lines ([ADR 0016](../adr/0016-delivery-charges.md)) | Slice 4 |
| Q4 | Must budget increases need a second person? The specification says "approved adjustments" but defines no approval step. | Yes | Slice 3 |
| Q5 | Should high-value requests need extra approvers? | No amount limits | Discovery |
| Q6 | Who may create an organization? | Anyone with a verified email | Public launch |
| Q7 | Are project-long budgets enough, or are monthly or yearly ones needed? | Project-long | Slice 3 |
| Q8 | Are unit prices below one fils needed? | No; price by box | Slice 3 |
| Q9 | Can a pilot customer always involve two people? | Yes; no bypass | Pilot |
| Q10 | Is Apache-2.0 the right licence for a commercial product? | No licence file. The repository is already public, so others may read it but have no right to use it | Now |
| Q11 | Suppliers may calculate **VAT on the total** instead of per line, which can differ by a few fils and fail the zero-tolerance match. Allow a small rounding difference? | **Decided by the owner, 2026-12-29:** round VAT on each line. No tolerance, as the specification says; still check real supplier invoices | Slice 5 |
| Q12 | One bank transfer often pays several invoices. May they share a **payment reference**? | **Decided by the owner, 2026-12-29:** yes, which changes the specification's rule. The same reference is still refused twice on one invoice | Slice 5 |
| Q13 | How long must records be kept, and may anything be deleted? | Nothing is deleted. Needs qualified advice | Pilot |

Q3, Q5, Q7, Q9, Q11 and Q12 are good questions for the discovery interviews. No interviews have been held yet.
