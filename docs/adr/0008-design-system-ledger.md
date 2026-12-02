# Design system: Ledger

## Context

Rule 24: each project gets its own palette, type and personality.

## Decision

**Ledger** — a tally kept on warm paper.

- **Signature:** tally marks. Whole-number days (1–20) are drawn as groups of four strokes and an amber slash, under the number; the brand mark is the same five-bar gate.
- **Palette:** paper `#f4efe4`, sheet `#fbf8f1`, ink `#1d2029`, muted `#6d675b`, hairline rule `#e1d8c5`; one accent, desk-lamp amber `#c2741a`, for actions and today. Status: moss `#4f7b4a` on target, brick `#b0452f` off target, khaki `#8b8169` logged without a target. A dark theme with the same roles follows the OS.
- **Type:** system fonts only (no third-party requests). Old-style serif (Iowan Old Style / Palatino / Georgia) for headings and every numeral, tabular; system sans for text.
- **Shapes:** pill buttons, round ±1 buttons, 10 px cards with a 4 px status-coloured top edge, day squares for the 14-day strip and the month grid.

## Considered Options

- **Self-hosted webfonts.** Rejected for v0: the system serif stacks carry the look, and it keeps the binary and first paint small.
- **A chart library for history.** Rejected: the month grid and the strip are plain HTML squares, server-rendered.

## Consequences

- The whole look is `cmd/server/static/style.css`, with the tokens at the top.
