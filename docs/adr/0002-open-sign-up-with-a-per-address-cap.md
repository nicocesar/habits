# Open sign-up with a per-address cap (breaks identity.md's invite-only rule)

## Context

identity.md makes accounts invite-only: a member mints an invite link. This project is a generic, self-hostable habit tracker whose point is that a visitor registers on the page and starts counting. There is no email, so there is no verification step either way.

## Decision

Anyone can create an account with a username and a password (bcrypt). Sign-up is capped per client address per day (default 5; the address is stored only as an HMAC under `SESSION_SECRET`). `SIGNUPS=closed` on the service turns sign-up off entirely, for an operator who wants a private instance. Usernames are unique case-insensitively through a `Username` claim record created with version 0, so two racing sign-ups can't both win.

Everything else in identity.md holds: signed session cookies with a `CredVersion` ("log out everywhere", password change), the Origin check on writes, `ADMIN_TOKEN` only for the break-glass route that appoints the first admin, no password reset by email.

## Considered Options

- **Invite-only (the stack default).** Rejected: the operator would have to hand out links to every person, which defeats a public self-serve tracker.
- **Google sign-in.** Rejected for now: identity.md never lets Google create an account, and the Calendar connection is a separate, optional grant. Adding it later as a second login method fits the pattern.
- **A CAPTCHA.** Rejected: a third-party request on every sign-up, and abuse costs little here — an account can create at most 30 habits, and reminders go only to its own devices.

## Consequences

- Strangers can create accounts. They cost a few Datastore entities each and can't see anyone else's data (ADR 0003).
- A forgotten password is unrecoverable unless the admin resets it by hand.
- Google Calendar's unverified-app limit (100 test users) applies to calendar connections, not to sign-up.
