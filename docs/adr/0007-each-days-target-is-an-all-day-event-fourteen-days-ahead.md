# Each day's target is an all-day event, fourteen days ahead, through gcalkit

## Context

The user wants each day's target in their Google Calendar. This is gcalkit's first real app: gcalkit writes an app's Items into an Outbound calendar it creates, reverts edits made in Google, and asks the app's `Source` for the truth. Its Horizon is `[now − 1 day, now + 366 days]`, and Reconcile deletes any event in that window the Source doesn't list.

## Decision

- One Resource per user (`user:<id>`), bound to a calendar called `CALENDAR_NAME` ("Habits") on their first Google Connection, in the user's time zone. No Inbound calendars.
- For each habit with a Target and "show in Google Calendar" on, each day from the plan's start to **14 days ahead** is one all-day Item, `h/<habit>/<date>`: "Beer ≤ 3" before it's logged, then "Beer 2 / ≤ 3 ✓" (Basil) or "Beer 4 / ≤ 3 ✗" (Tomato), linking back to that day.
- `habit.Service` is the Source: it lists those days from the same records the app writes, so Reconcile never removes what `Put` just added. Logging a day `Put`s that day; saving a habit re-`Put`s (or `Remove`s) the last 60 days and the 14 ahead; turning the calendar off or deleting the habit removes them back to the plan's start. Connecting `Put`s the last 60 days too, since Bind's Reconcile only reaches one day back.
- Connecting the calendar turns "show in Google Calendar" on for every habit with a target, and new habits start with it on: connecting is the request to see targets there. Settings lists which habits are in the calendar and which aren't. (First real use: a habit made before connecting stayed off, and the new calendar sat empty.)
- gcalkit's daily Reconcile slides the 14-day window forward for Live users (ADR 0005).

## Considered Options

- **The whole 366-day Horizon.** Rejected: ~367 writes per habit on connect, and a year of identical events clutters the calendar. Two weeks shows what's coming.
- **A recurring event.** Rejected: gcalkit writes single events, and a taper changes the number every few days.
- **Writing into the user's primary calendar.** Not possible by design: gcalkit only writes calendars it created (its ADR 0004).

## Consequences

- Past days keep their events as a record; gcalkit doesn't reconcile before its Horizon, so the app's own syncs keep them current for 60 days back.
- The Google OAuth consent screen needs `calendar.app.created` (sensitive scope): until verified, only listed test users can connect, up to 100.
- If gcalkit's first run against real Google shows repeated `revert` steps on untouched events, that is gcalkit's content-hash check disagreeing with real Google (its README warns about this) — fix it in `../gcalkit` via `go.work`.
