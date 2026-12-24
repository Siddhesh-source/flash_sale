# Rail booking UI

Source of truth for the pages served by `cmd/api`. The second half of this file
describes the old events storefront, which goes away with the old engine.

## Idea

Indian trains used to carry a printed reservation chart pasted beside the coach
door: wide computer paper with pale green bands, one line per berth. The page is
that chart, filling in live. It suits the product, because the chart is where the
promise shows: **one line, two passengers, never on the same stretch.**

Everything around the chart stays quiet.

## Layout

```text
┌ Demo Express  [3A] [Sleeper]            Fictional train. No real tickets. ┐
├──────────────────────────────┬──────────────────────────────────────────┤
│ JOURNEY PANEL                │ CHART            BCT ST BRC RTM KOTA MTJ NDLS
│ One headline: where you are. │ B1-1  LB         ███████▒▒▒▒▒▒░░░░░░     │
│ One sentence: what it means. │ B1-2  MB         ░░░░░░░░░░░░░░░░░░░     │
│ One main action.             │ █ booked  ▒ held  □ free  ▣ yours        │
└──────────────────────────────┴──────────────────────────────────────────┘
```

Below 900px the chart follows the panel. At 320px it keeps its columns and
shortens the station codes' spacing; nothing scrolls sideways.

## Tokens

| Token | Value | Use |
|---|---|---|
| `--ink` | `#14212b` | Text, booked berths |
| `--ink-soft` | `#4a5a66` | Supporting text (6.9:1 on paper) |
| `--paper` | `#fbfcfa` | Page |
| `--band` | `#e3efe4` | Every second bay of eight berths |
| `--rule` | `#b9c7bd` | Lines and field borders |
| `--signal` | `#b3261e` | Deadlines and errors only |
| `--go` | `#0b6b43` | Main action, your berths, focus |

- **Type:** system fonts only, so nothing loads from another site. Headlines use
  Bahnschrift or DIN Alternate, the family railway signs come from. Berths, codes
  and clocks use a monospaced face, because they line up on the chart.
- **Shape:** square corners, one-pixel rules, no shadows.
- **Motion:** none, except that the clock changes.

## Rules

- The panel shows exactly one state from `docs/RAIL.md` §4.2, taken from the
  server. Refreshing gives the same screen.
- State is never colour alone: booked is solid, held is striped, free is empty,
  yours has an outline and a label. Each line also has a text description.
- The headline is announced when it changes. The countdown is announced at 5 min,
  2 min and 30 s only.
- A disabled action says why. An error says what to do next.
- Simulated things say so where they appear: the one-time code, the train, and
  that payment is not built yet.

---

# Old storefront: Flagship Events UI

Status: foundation draft, ready for design review

The product is a calm events storefront for high-demand releases. Its memorable
promise is **calm control under pressure**: the customer always sees the current
state, the next action and the reason they can trust the queue.

This document is the visual source of truth for the public storefront. It
describes discovery and the customer surface first. The operator control room is
a separate product surface and must not share customer navigation.

The storefront has two modes: a compact Mumbai discovery view at `/`, and a live
sale detail view at `/event/{id}`. Discovery is editorial and image-led; the
detail route remains state-led and owns the reservation journey.

## Product shape

The flagship experience is one event, not a catalogue of filler cards:

**Night Signals**  
Live electronic music at The Foundry, Mumbai · 14 September 2027 · ₹1,499

The event has a clear editorial image direction: a single grainy night photograph
of a crowd entering a lit venue, with generous negative space and no text baked
into the image. Until final photography exists, use a quiet charcoal panel with a
small line drawing of venue doors. Never use a generic stock-photo collage.

### Customer surface map

1. **Discover** — one editorial event introduction and one primary action.
2. **Event detail** — date, location, price, availability, countdown and facts.
3. **Waiting room** — queue position, admission state, sale start and fairness note.
4. **Reservation status** — held, confirmed, awaiting payment, expired or failed.
5. **Confirmation** — a clear ticket/reservation reference and event details.

The header is one row: wordmark, event link, and a restrained status link when a
reservation exists. No mega-menu, search bar, notification tray or account shell
is needed for the flagship journey.

## Visual principles

- **Editorial, not dashboard-like.** Use composition and type hierarchy instead of
  metric tiles or badge clusters. Discovery may use a small event grid because
  the event itself is the interaction; merch stays secondary.
- **Quiet urgency.** Countdown and availability are legible, never flashing or
  shouting. State changes earn motion; the whole page does not animate.
- **Visible fairness.** Explain the queue in one short sentence near the position,
  not in a help centre or hidden modal.
- **One next action.** Each state has one primary action and at most one secondary
  text link.
- **Evidence over decoration.** A live timestamp, reservation state and last-updated
  label build more trust than ornamental shadows or gradients. Images are local,
  compressed and used to identify the event, not to carry text.

Forbidden: gradients, glassmorphism, decorative blobs, oversized rounded cards,
dense pills, fake live counters, emoji as state icons, stock-photo mosaics, nested
tabs, carousels, and copy that uses hype without information.

## Tokens

### Color

Light mode is the only theme in this foundation. Dark mode is not added until a
real use case exists.

| Token | Value | Use |
|---|---|---|
| `--ink-950` | `#17191C` | primary text and wordmark |
| `--ink-700` | `#4B535B` | supporting text |
| `--ink-500` | `#737C84` | metadata and timestamps |
| `--paper-050` | `#F8F7F4` | page background |
| `--paper-000` | `#FFFFFF` | reading surfaces |
| `--line-200` | `#D9DCD8` | dividers and input borders |
| `--signal-600` | `#B6462F` | primary action and urgent state |
| `--signal-050` | `#F6E9E5` | urgent state background |
| `--success-700` | `#276749` | confirmed state |
| `--success-050` | `#EAF4EE` | confirmed state background |
| `--focus-600` | `#2457A6` | keyboard focus only |

The accent is electric lime, used sparingly for action and urgency. Success is
paired with text and an icon; color is never the sole state signal. Focus uses a
visible two-pixel outline with sufficient contrast.

### Typography

Use **DM Sans** as the primary family and **Space Grotesk** for display. They give
the discovery view a contemporary event-poster voice while keeping operational
numbers in IBM Plex Mono. Use **IBM Plex Mono** only for queue positions,
reservation references, prices and tabular inventory values where alignment
matters.

```css
--font-sans: "IBM Plex Sans", "Segoe UI", sans-serif;
--font-mono: "IBM Plex Mono", "Cascadia Mono", monospace;
```

| Role | Size / line height | Weight | Use |
|---|---:|---:|---|
| Display | `clamp(2.75rem, 8vw, 6rem) / 0.98` | 600 | event title, one per screen |
| Heading 1 | `clamp(2rem, 4vw, 3.5rem) / 1.05` | 600 | page heading |
| Heading 2 | `1.5rem / 1.2` | 600 | state heading |
| Body large | `1.125rem / 1.55` | 400 | event description and trust copy |
| Body | `1rem / 1.5` | 400 | default reading text |
| Label | `0.8125rem / 1.3` | 600 | uppercase only for short metadata |
| Mono data | `1rem / 1.4` | 500 | queue, count and reference |

Do not use all-caps for sentences. Body measure is 36rem maximum; display measure
is 14ch maximum. Font files must be self-hosted or loaded with a stable fallback;
layout must not jump when the font arrives.

### Spacing, shape and layout

Use an 8px base grid. The core scale is `4, 8, 16, 24, 32, 48, 64, 96` pixels.
Prefer the smallest value that preserves grouping. Use a 1px line and no default
shadow. Radius is restrained: `0` for editorial blocks, `4px` for controls and
`8px` only for a status panel that needs separation.

```css
--content-max: 72rem;
--reading-max: 36rem;
--gutter: clamp(1rem, 4vw, 4rem);
--space-1: 0.25rem;
--space-2: 0.5rem;
--space-3: 1rem;
--space-4: 1.5rem;
--space-5: 2rem;
--space-6: 3rem;
--space-7: 4rem;
--space-8: 6rem;
--radius-control: 0.25rem;
--radius-panel: 0.5rem;
```

Breakpoints are content-driven: base mobile at `320px`, a two-column detail
composition from `768px`, and the wide editorial layout from `1200px`. The mobile
layout remains the canonical reading order. Never make a desktop-only sidebar
essential to the flow.

## Component rules

- **Primary button:** solid terracotta, 48px minimum height, sentence case, one
  verb. A disabled button explains why rather than reducing contrast into silence.
- **Secondary action:** text link with an underline on hover and a visible focus
  ring. Do not create a second competing button.
- **Status block:** a thin ruled panel with a label, state heading, one sentence,
  and the next action. Status blocks are not cards in a grid.
- **Countdown:** large mono numerals plus a plain-language date and sale status.
  It must remain meaningful when JavaScript is unavailable.
- **Availability:** write “18 of 240 places remaining” or “Sold out”; do not show a
  progress bar without its number and label.
- **Queue position:** show “Position 184” and “You are waiting for admission.”
  Estimated time is explicitly labelled as an estimate and never presented as a
  promise.
- **Motion:** 160–220ms ease-out for local feedback; 300ms maximum for state
  transitions. Respect `prefers-reduced-motion: reduce` by removing movement and
  preserving only opacity or instant state changes.

## Screen previews

These are composition previews, not final copy or implementation markup.

### 1. Discovery / event detail

```text
NIGHT SIGNALS                                      My reservation

NIGHT SIGNALS
An evening built for the in-between hours.

[ editorial venue image / quiet charcoal fallback ]     14 SEP 2027
                                                        THE FOUNDRY · MUMBAI
                                                        ₹1,499
                                                        18 of 240 places remaining
                                                        Sale opens in 02:14:08
                                                        [ Join the waiting room ]

Electronic music, considered light, and a room that stays with you.
Doors 19:30 · 18+ · Final line-up announced soon
```

### 2. Waiting room

```text
NIGHT SIGNALS  /  WAITING ROOM

You are in line.
Position 184

The room opens fairly for everyone at the same time. Keep this page open;
we will tell you when it is your turn.

Sale starts at 20:00 IST                         Updated just now
                                                   [ Leave waiting room ]
```

### 3. Reservation status

```text
NIGHT SIGNALS  /  RESERVATION

Your place is held.
Complete payment before 09:42 to keep it.

2 places · ₹2,998                           Reservation R-7F21

[ Continue to payment ]
Your reservation is held while payment is verified. Do not refresh to retry.
```

## Review gate

This foundation is intentionally separate from implementation. Before adding
routes or components, run `/plan-design-review` against this document and resolve
any information-architecture or typography gaps. Then use `/design-html` for the
first storefront implementation and `/design-review` at mobile and desktop widths.

Current review status: pending.
