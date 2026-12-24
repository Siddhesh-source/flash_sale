package booking

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func permutations(items []string) [][]string {
	if len(items) < 2 {
		return [][]string{items}
	}
	var out [][]string
	for i, first := range items {
		rest := append(append([]string{}, items[:i]...), items[i+1:]...)
		for _, p := range permutations(rest) {
			out = append(out, append([]string{first}, p...))
		}
	}
	return out
}

// Five events arrive in all 120 orders, for a hold and for a waitlist offer.
// Whichever of capture, deadline and cancellation comes first decides the end,
// as in docs/RAIL.md §5. The other two events must never matter.
func TestEveryOrderOfEvents(t *testing.T) {
	s := newStore(t)
	for _, start := range []Status{Held, Offered} {
		t.Run(string(start), func(t *testing.T) {
			run := newRun(t, s)
			keepBerths(t, run, 1)
			if start == Offered {
				hold(t, s, request(run, 0, 6, 1)) // keeps the only berth throughout
			}
			ends := map[Status]int{}
			for _, order := range permutations([]string{"captured", "duplicate", "failed", "deadline", "cancel"}) {
				r := request(run, 0, 6, 1)
				r.Waitlist = start == Offered
				b := hold(t, s, r)
				o := orderOf(t, s, b)
				paid, attempt := paymentFor(o), paymentFor(o)

				var want Status // set by the first event that ends or pays for the booking
				var back int64  // what must be refunded in the end
				for _, event := range order {
					switch event {
					case "captured", "duplicate":
						require.NoError(t, s.Settle(t.Context(), paid))
						switch want {
						case "":
							want = map[Status]Status{Held: Booked, Offered: Waitlisted}[start]
						case Expired, Released:
							back = b.FarePaise
						}
					case "failed":
						require.NoError(t, s.PaymentFailed(t.Context(), attempt))
					case "deadline":
						_, err := db.Exec(t.Context(), `UPDATE bookings SET pay_by = now(), hold_expires_at = now() WHERE id = $1`, b.ID)
						require.NoError(t, err)
						_, err = s.ExpireDue(t.Context())
						require.NoError(t, err)
						if want == "" {
							want = Expired
						}
					case "cancel":
						// The page releases what is unpaid and cancels what is paid.
						if now := statusOf(t, s, b); now.Status == Booked || now.Status == Waitlisted {
							cancel(t, s, b)
						} else {
							_, err := s.Release(t.Context(), b.ID, b.UserID)
							require.NoError(t, err)
						}
						switch want {
						case "":
							want = Released
						case Waitlisted:
							want, back = Cancelled, b.FarePaise-60_00
						case Booked:
							want = Cancelled
						}
					}
					require.Equal(t, want == "", statusOf(t, s, b).Status == start, "%v at %s", order, event)
				}
				got := statusOf(t, s, b)
				require.Equal(t, want, got.Status, "%v", order)
				require.Empty(t, got.Berths, "%v", order)
				var refunds int
				var refunded int64
				require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*), coalesce(sum(r.amount_paise), 0)
					FROM refunds r JOIN payments p ON p.id = r.payment_id WHERE p.booking_id = $1`, b.ID).Scan(&refunds, &refunded))
				require.LessOrEqual(t, refunds, 1, "%v", order)
				require.Equal(t, back, refunded, "%v", order)
				ends[want]++
			}
			t.Log(ends)
			assert.Len(t, ends, 3, "each end must be reached")
			assertSound(t, s, run)
		})
	}
}

// With the sweeper paused, the berth is still kept after the deadline, so
// money that arrives then buys it. The sweep ends only what is due, and money
// after the sweep goes back.
func TestDeadlineIsExact(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	endsIn := func(b Booking, left time.Duration) {
		_, err := db.Exec(t.Context(), `UPDATE bookings SET pay_by = clock_timestamp() + make_interval(secs => $2),
			hold_expires_at = clock_timestamp() + make_interval(secs => $2) WHERE id = $1`, b.ID, left.Seconds())
		require.NoError(t, err)
	}
	before, beforeOrder := ordered(t, s, run)
	after, afterOrder := ordered(t, s, run)
	swept, sweptOrder := ordered(t, s, run)
	later, _ := ordered(t, s, run)

	endsIn(before, 2*time.Second)
	require.NoError(t, s.Settle(t.Context(), paymentFor(beforeOrder)))
	endsIn(after, -time.Millisecond)
	require.NoError(t, s.Settle(t.Context(), paymentFor(afterOrder)))
	assert.Equal(t, Booked, statusOf(t, s, before).Status)
	assert.Equal(t, Booked, statusOf(t, s, after).Status, "nobody else has the berth yet")

	endsIn(swept, -time.Millisecond)
	endsIn(later, time.Minute)
	_, err := s.ExpireDue(t.Context())
	require.NoError(t, err)
	assert.Equal(t, Expired, statusOf(t, s, swept).Status)
	assert.Equal(t, Held, statusOf(t, s, later).Status, "a neighbour that is not due stays")
	assert.Equal(t, Booked, statusOf(t, s, after).Status, "a ticket has no deadline")
	require.NoError(t, s.Settle(t.Context(), paymentFor(sweptOrder)))
	assert.Equal(t, Expired, statusOf(t, s, swept).Status)
	assert.Equal(t, "refunding", moneyOf(t, s, swept).State)
	assertSound(t, s, run)
}
