# A Target is a Plan that steps in a straight line between two dates

## Context

The motivating use is cutting down (beers: four a day now, one a day in three months). A fixed number is the simple case; per-weekday targets are another option.

## Decision

A habit's `Goal` is *at most*, *at least* or *just a record*. With a goal it has a `Plan`: a start value from a start date, and optionally an end value reached on an end date. Between them the Target moves linearly, rounded to `Step` (default 1, e.g. 0.5 for half beers); after the end date it stays at the end value. Without an end date it is fixed. The Target is computed per date, never stored per day, so editing the plan re-targets every day at once. "Met" is `value ≤ target` or `value ≥ target`.

## Considered Options

- **One fixed target.** Rejected as the only option: it can't express a taper without editing it every week. It remains the no-end-date case.
- **A target per weekday.** Rejected for now: more form for less benefit; it could later combine with a Plan.
- **Stored per-day targets.** Rejected: changing the plan would mean rewriting rows, and history would disagree with the plan shown.

## Consequences

- Changing a plan changes past days' targets too (the month view and the calendar's last 60 days follow it).
- Rounding is half-away-from-zero, so a taper from 4 to 1 over 84 days spends 21 days at 3, then 2 at the midpoint of the next stretch, and so on.
