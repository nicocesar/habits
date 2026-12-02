# Reminders are Web Push sent from the Tick, found by their UTC quarter-hour slot

## Context

The user wants a daily push notification to record a habit. The service scales to zero (rule 6), the only clock is Cloud Scheduler's 15-minute `POST /tick` (rule 9), and there is no server push to open browsers (rule 8). Web Push goes through the browser vendor's push service, which wakes the device; nothing stays connected to us.

## Decision

- Web Push with VAPID (RFC 8292) and aes128gcm payload encryption (RFC 8291), hand-written on the standard library in `internal/webpush` (rule 1: no SDK). It is tested against RFC 8291's worked example byte for byte.
- A Reminder is a local time on the quarter hour (`21:00`), optionally asking about the day before. Each habit stores `Slot`: the UTC quarter hour of its next firing, indexed. The Tick queries `Slot == now` and `Slot == now − 15 min` (a late Scheduler run still delivers) — two equality queries, no scan of all habits.
- Firing first claims the day with a compare-and-swap on `LastFired` (two overlapping Ticks can't both send), then sends only if the asked-about day isn't logged yet, then recomputes `Slot` for the next day, so daylight-saving changes move it. A slot found outside its local firing hour is only recomputed, never sent.
- Each subscription meters `Sent`/`Failed` (rule 12). A 404/410 from the push service deletes it; five failures in a row delete it too (rule 10).
- The Tick has a 90-second and 500-reminder budget and always answers 200 with the counts and errors in the body.

## Considered Options

- **A Web Push library** (e.g. webpush-go). Rejected: the protocol is ~250 lines of stdlib crypto; a dependency would pull in JWT and HKDF packages we already have in Go 1.27.
- **Scanning every habit on each Tick.** Rejected: 96 Ticks a day times every habit is Datastore reads that grow with sign-ups, most of them for nothing.
- **Cloud Tasks scheduled per reminder.** Rejected: a queue, IAM and per-task cost, for something a 15-minute clock already does.
- **Minute-precise reminder times.** Rejected: the Tick runs every 15 minutes, so quarter hours are what can be honoured.

## Consequences

- A reminder arrives up to a few minutes after its time, and is skipped for the day if the Scheduler misses two runs in a row.
- iOS only delivers Web Push to sites added to the Home Screen; the settings page says so. The site ships a manifest and icons for that.
- Without `VAPID_PRIVATE_KEY` reminders are off and the UI says so. Rotating the key invalidates every subscription.
