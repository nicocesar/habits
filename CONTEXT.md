# Habits — domain language

**User** — one account: a username, a password, a time zone. Owns everything below; nobody else sees it (ADR 0003).
*Avoid:* member, customer.

**Habit** — one thing a User counts once a day: "Beer", "Pages". Has a name, an optional unit, a Goal, maybe a Plan, a Reminder and a calendar switch.
*Avoid:* tracker, goal (that's the Goal field), metric.

**Entry** — a Habit's number for one local date. At most one per day; setting it again replaces it. A day without an Entry is *not logged*, which is different from 0.
*Avoid:* log (as a noun), record (as a noun), check-in.

**Goal** — which side of the Target is good: *at most* (a limit), *at least*, or *just a record* (no Target).

**Plan** — how a Habit's Target changes over dates: a start value from a start date, optionally moving in a straight line to an end value by an end date, rounded to a step (ADR 0006).

**Target** — the Plan's number for one date. A day is **met** when its Entry is on the Goal's side of it.
*Avoid:* limit, quota, budget.

**Streak** — consecutive met days ending today (once met) or yesterday.

**Reminder** — a Habit's daily push at a local quarter hour, about that day or the day before, sent only if that day has no Entry yet (ADR 0004).
**Slot** — the UTC quarter hour of a Reminder's next firing; how the Tick finds due Reminders.
**Paused** — a User not seen for 30 days gets no Reminders until they visit (ADR 0005).

**Subscription** — one browser's Web Push endpoint for a User, labelled "Firefox on Linux", with its sent/failed meters.
*Avoid:* device token, registration.

**Tick** — Cloud Scheduler's `POST /tick` every 15 minutes: due Reminders, then gcalkit's pass.

## From gcalkit

The calendar side uses gcalkit's vocabulary (see `../gcalkit/CONTEXT.md`): a User's **Resource** is `user:<id>`, its **Binding** writes to one **Outbound calendar** ("Habits"), each day with a Target is an **Item** `h/<habit>/<date>`, and `habit.Service` is the **Source** (ADR 0007).
