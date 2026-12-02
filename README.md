# Habits

A private daily tally. Each person who signs up keeps a number a day for
anything they want to count — beers, pages, push-ups — with an optional
target that can step down (or up) over weeks, a daily push-notification
reminder, and each day's target shown in their Google Calendar.

Nobody else can see a user's records, the admin included.

Running instance: https://habits.nicocesar.com (counting beers, with a target
that goes down). Host your own: it is one Go binary.

## Features

- **Open sign-up** with a username and password; no email (ADR 0002).
- **Habits** with a unit and a goal: *at most*, *at least*, or *just a record*.
- **Targets** as a plan: a number from a date, optionally moving in a straight
  line to another number by another date (ADR 0006).
- **Today**: one card per habit with big +/− buttons, tally marks and the last
  14 days. **History**: a month grid and stats.
- **Reminders**: Web Push at a quarter hour you pick, about that day or the day
  before, sent only if the day isn't logged yet (ADR 0004). Works in desktop
  browsers, Android, and iOS 16.4+ once added to the Home Screen.
- **Google Calendar**: each day's target as an all-day event in a calendar of
  its own, ✓ or ✗ once logged, 14 days ahead — via
  [gcalkit](https://github.com/nicocesar/gcalkit) (ADR 0007).
- **Privacy**: delete your account and everything goes, including the Google
  calendar.

## Run it locally

```sh
make demo     # filesystem store in ./data, a fake in-process Google; http://localhost:8080
make tick     # what Cloud Scheduler does every 15 minutes
make test
```

Reminders need a key: `make vapid`, then `VAPID_PRIVATE_KEY=… make demo`.
Browsers only allow push on `https://` or `localhost`.

## Stack

Go standard library HTTP and `html/template`, everything embedded in one
static binary on a distroless image, Cloud Run scaled to zero, Firestore in
Datastore mode, Cloud Scheduler for the only clock. No JavaScript framework:
pages are server-rendered forms; JS only registers for push. Design and
reasons: `CONTEXT.md` (vocabulary), `docs/adr/` (decisions), `SETUP.md`
(one-time GCP setup).

## Configuration

All by environment variable; see the top of `cmd/server/main.go`. The
optional pieces turn themselves off and say so when unset: reminders without
`VAPID_PRIVATE_KEY`, Calendar without `GOOGLE_CLIENT_ID`/`GOOGLE_CLIENT_SECRET`/
`GCALKIT_TOKEN_KEY`. `SIGNUPS=closed` makes an instance private.

## Developing gcalkit alongside

The app depends on a released gcalkit. To change the library at the same
time, with it checked out at `../gcalkit`:

```sh
go work init . ../gcalkit     # go.work is gitignored; the Docker build ignores it
```

## License

Apache-2.0
