# Rail booking UI

Source of truth for the pages in `web/`, which `cmd/api` serves.

## Idea

Indian trains used to carry a printed reservation chart pasted beside the coach
door: wide computer paper with pale green bands, one line per berth. The page is
that chart, filling in live. It suits the product, because the chart is where the
promise shows: **one line, two passengers, never on the same stretch.**

Everything around the chart stays quiet.

## Pages

| Page | Job |
|---|---|
| `/search` | Pick two stations and a day |
| `/trains` | One line per train with times, fares and what is left. Sorting and filters are in the address |
| `/trains/{run}` | Stops and berths of one train |
| `/book/{run}` | Passengers, your turn, pay, ticket, beside the coach |
| `/tickets/{pnr}` | The ticket, your money step by step, what happened. It prints |
| `/trips` | Coming up, refunds under way, earlier, saved passengers |
| `/account` | Sign in, devices, your data |
| `/rush` | Bots rush a train |

## Booking page

```text
┌ Tatkal booking   Trains  My trips  Opening rush        Fictional trains. ┐
├ Demo Express F101   ○──●━━●━━●──○──○   [3A|Sleeper]        Change train ┤
├──────────────────────────────┬──────────────────────────────────────────┤
│ Passengers  Your turn  Pay   │ BERTHS          [Coach plan|By journey]  │
│ One headline: where you are. │ Bay 1         Bay 2         Bay 3        │
│ One sentence: what it means. │ [ 3 ×][ 6  ]  [11  ][14  ]  [19 ×][22 ×] │
│ One main action.             │ [ 2 ×][ 5  ]  [10 ✓][13  ]  [18 ×][21  ] │
└──────────────────────────────┴──────────────────────────────────────────┘
```

- **The coach plan shows space:** is this berth free on my stretch? Each berth
  is a button of at least 44px. The thin line inside it is the whole route with
  the taken parts filled, so a berth can be free for you and still carry someone.
- **The chart by journey shows time.** It is one click away.

Below 900px the berths follow the panel. At 320px the chart keeps its columns and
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
  yours has a tick or an outline, and a label. Each line also has a text description.
- The headline is announced when it changes. The countdown is announced at 5 min,
  2 min and 30 s only.
- A disabled action says why. An error says what to do next.
- Simulated things say so where they appear: the one-time code, the train and
  the payment provider.
- When the server cannot be reached, the last screen stays, and says how old it is.
- What a button shows is how it is announced, so voice control can press it.
- Cancelling takes two steps, and the second states the refund.
- News about a booking that is not on screen is a strip under the header.

## Rush screen (`/rush`, and the static site)

A stranger should understand the promise in 30 seconds, so the page leads with
the claim, an example taken from the chart below it, and the counts that must
stay zero.

- Every zero stands beside its volume: "in 476 attempts", "of 117 payments". A
  count we could not read says "Unknown", never 0.
- Two tickets on one berth have a gap between them on the chart. Without it, a
  shared berth looks like one long ticket.
- The example berth is outlined on the chart. It changes only when it no longer
  carries two tickets.
- The live list can be paused, and screen readers are not told about each line.
- Switched-on faults are named for everyone, not only for the operator.
- A recording says so above everything else, with its date and code version.
