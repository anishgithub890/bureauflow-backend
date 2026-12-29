# Open Questions

Each has a working default, so none blocks slices 1 to 3. "Needed by" is when changing the answer becomes expensive.

| # | Question | Default | Needed by |
|---|---|---|---|
| Q1 | How is a mistake in an **authorized invoice** corrected? The specification requires reversals but defines no flow. | Not possible yet. Design a reversal before slice 5. | Slice 5 |
| Q2 | How is a wrongly **recorded payment** corrected? | Same as Q1: a reversal record | Slice 5 |
| Q3 | Suppliers often charge **delivery separately**. How is it ordered and matched? | Not supported; include it in unit prices | Slice 4 |
| Q4 | Must budget increases need a second person? The specification says "approved adjustments" but defines no approval step. | Yes | Slice 3 |
| Q5 | Should high-value requests need extra approvers? | No amount limits | Discovery |
| Q6 | Who may create an organization? | Anyone with a verified email | Public launch |
| Q7 | Are project-long budgets enough, or are monthly or yearly ones needed? | Project-long | Slice 3 |
| Q8 | Are unit prices below one fils needed? | No; price by box | Slice 3 |
| Q9 | Can a pilot customer always involve two people? | Yes; no bypass | Pilot |
| Q10 | Is Apache-2.0 the right licence for a commercial product? | No licence file until decided | First public push |

Q3, Q5, Q7 and Q9 are good questions for the discovery interviews. No interviews have been held yet.
