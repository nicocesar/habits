# Reminders and calendar sync pause after 30 idle days (rule 10's window, widened)

## Context

Rule 10: scheduled work runs only for users seen recently, default 7 days. A reminder's job is to bring someone back, so stopping after one quiet week would defeat it; but sending forever to someone who left wastes pushes and keeps gcalkit renewing channels for them.

## Decision

A user not seen in **30 days** (`habit.IdleWindow`) gets one last push — "Reminders paused, open the app to turn them back on" — and then none. Any visit clears the pause. gcalkit's `LiveWindow` is set to the same 30 days so the calendar keeps extending its 14-day window for as long as reminders run. A visit updates `LastSeen` at most once an hour.

## Considered Options

- **7 days (the stack default).** Rejected: a week off is normal, and reminders exist for exactly that week.
- **Never pause.** Rejected: abandoned accounts would get pushes and Google channel renewals indefinitely.

## Consequences

- Cost: pushes are free; the extra work is Datastore reads for the due slots and gcalkit's renewals for up to 30 days per idle user — negligible at this scale, and it costs nothing while nobody has a reminder due.
- Someone who logs only from notifications without opening the app does open it (the notification links into the app), so they stay active.
