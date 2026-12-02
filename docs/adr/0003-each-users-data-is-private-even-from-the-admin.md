# Each user's data is private, even from the admin page

## Context

Habits people track (drinking, smoking, weight) are personal. The product promise is that nobody else can see them.

## Decision

- Every Habit, Entry and Subscription carries its owner's `UserID`. `habit.Service` loads them only through methods that take the owner and compare IDs; a mismatch is `ErrNotFound`, and the web layer answers it with the same 404 page as an unknown path.
- No page lists another user's records. The admin page shows counts (accounts, active users, habits, devices, pushes sent) and the last Tick — never usernames, habit names or values.
- Push payloads carry the habit name and target, which the push service (Google, Mozilla, Apple) relays encrypted (RFC 8291); it can't read them.
- Calendar events are written `private` (gcalkit's default) into a calendar of their own.
- Deleting an account deletes its habits, entries and subscriptions, disconnects Google (removing the calendar and revoking the grant) and frees the username.

## Considered Options

- **An admin view of a user's habits for support.** Rejected: it would make the promise false. An operator with database access can still read records; the promise is about the app.

## Consequences

- Support questions can't be answered from the admin page. The per-device push meters (sent, failed, last error) are shown to the user themselves on Settings.
