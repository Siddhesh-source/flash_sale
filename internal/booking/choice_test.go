package booking

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// randomPassengers has people of all ages who ask for all sorts of things.
func randomPassengers(rng *rand.Rand) []Passenger {
	party := make([]Passenger, 1+rng.IntN(4))
	for i := range party {
		party[i] = Passenger{Name: "P", Age: rng.IntN(90), Gender: []string{"F", "M", "X"}[rng.IntN(3)],
			NeedsLower: rng.IntN(8) == 0, Wish: []string{"", "lower", "upper", "side"}[rng.IntN(4)]}
	}
	return party
}

// Every reason is held against the berths that were given and those left over.
func TestReasonsAreTrue(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	kinds := map[string][]string{"lower": {"LB", "SL"}, "upper": {"UB", "SU"}, "side": {"SL", "SU"}}
	told := map[string]int{}
	for range 5000 {
		train := randomTrain(rng, 1+rng.IntN(2), 6, 0.3+rng.Float64()*0.6)
		from, to := anyTrip(rng)
		passengers := randomPassengers(rng)
		chosen := chooseBerths(train, from, to, 6, partyOf(passengers))
		if chosen == nil {
			continue
		}
		seating, reasons := explain(train, from, to, passengers, chosen, false)
		bays := map[string]bool{}
		left := map[string]bool{} // kinds that are still free
		for _, b := range chosen {
			bays[b.coach+strings.Repeat("|", b.bay)] = true
		}
		for _, b := range train {
			if b.taken&legMask(from, to) == 0 && !slices.Contains(chosen, b) {
				left[b.kind] = true
			}
		}
		assert.Equal(t, map[bool]string{true: "split", false: "together"}[len(bays) > 1], seatingOr(seating, len(chosen)))
		told[seating]++
		for i, p := range passengers {
			reason := reasons[i]
			told[reason]++
			old := p.Age >= 60 || p.Age >= 45 && p.Gender != "M"
			lower := slices.Contains(kinds["lower"], chosen[i].kind)
			anyLeft := func(kinds []string) bool { return slices.ContainsFunc(kinds, func(k string) bool { return left[k] }) }
			true_ := map[string]bool{
				"":                p.Wish == "" && !old && !p.NeedsLower,
				"lower_as_needed": p.NeedsLower && lower,
				"lower_by_age":    old && !p.NeedsLower && lower,
				"lower_not_free":  (old || p.NeedsLower) && !lower && !anyLeft(kinds["lower"]),
				"lower_apart":     (old || p.NeedsLower) && !lower && anyLeft(kinds["lower"]) && len(passengers) > 1,
				"as_wished":       p.Wish != "" && slices.Contains(kinds[p.Wish], chosen[i].kind),
				"wish_not_free":   p.Wish != "" && !slices.Contains(kinds[p.Wish], chosen[i].kind) && !anyLeft(kinds[p.Wish]),
				"wish_apart":      p.Wish != "" && !slices.Contains(kinds[p.Wish], chosen[i].kind) && anyLeft(kinds[p.Wish]) && len(passengers) > 1,
			}
			require.True(t, true_[reason], "%q for %+v on %s %s, party %v", reason, p, chosen[i], chosen[i].kind, chosen)
		}
	}
	for _, reason := range []string{"", "together", "split", "lower_as_needed", "lower_by_age", "lower_not_free", "lower_apart", "as_wished", "wish_not_free", "wish_apart"} {
		assert.NotZero(t, told[reason], "%q never came up", reason)
	}
}

func seatingOr(seating string, people int) string {
	if people == 1 && seating == "" {
		return "together"
	}
	return seating
}

func TestReasonsAreKeptWithTheBooking(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	r := request(run, 0, 6, 3)
	r.Passengers[0].Wish = "upper"
	r.Passengers[1].Age = 70
	r.Passengers[2].NeedsLower = true
	b := hold(t, s, r)
	assert.Equal(t, "together", b.Seating)
	ticket, err := s.Ticket(t.Context(), b.ID, r.UserID)
	require.NoError(t, err)
	assert.Equal(t, b.Seating, ticket.Booking.Seating)
	got := map[string]string{}
	for _, p := range ticket.Seats {
		got[p.Name] = p.Kind + " " + p.Reason
	}
	assert.Equal(t, map[string]string{"Passenger 1": "UB as_wished", "Passenger 2": "LB lower_by_age", "Passenger 3": "LB lower_as_needed"}, got)
}

// A party that waits gets berths by the same rules when some come free.
func TestPromotionRemembersWhatWasAsked(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	keepBerths(t, run, 3) // lower, middle and upper
	first := hold(t, s, request(run, 0, 6, 3))
	r := request(run, 0, 6, 2)
	r.Waitlist = true
	r.Passengers[1].NeedsLower = true
	r.Passengers[0].Wish = "side"
	waits := buy(t, s, hold(t, s, r))
	require.Equal(t, Waitlisted, waits.Status)
	assert.Empty(t, waits.Seating)
	_, err := s.Release(t.Context(), first.ID, first.UserID)
	require.NoError(t, err)
	ticket, err := s.Ticket(t.Context(), waits.ID, r.UserID)
	require.NoError(t, err)
	assert.Equal(t, Booked, ticket.Booking.Status)
	assert.Equal(t, "together", ticket.Booking.Seating)
	for _, p := range ticket.Seats {
		if p.NeedsLower {
			assert.Equal(t, "LB lower_as_needed", p.Kind+" "+p.Reason)
		} else {
			assert.Equal(t, "wish_not_free", p.Reason)
		}
	}
}

func TestPickedBerthsAreHeldOrOthersOffered(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	r := request(run, 0, 3, 2)
	r.Berths = []string{"B1-18", "B1-17"} // a middle and a lower berth
	r.Passengers[0].NeedsLower = true
	b := hold(t, s, r)
	assert.Equal(t, []string{"B1-17", "B1-18"}, b.Berths)
	assert.Equal(t, "picked", b.Seating)
	ticket, err := s.Ticket(t.Context(), b.ID, r.UserID)
	require.NoError(t, err)
	for _, p := range ticket.Seats {
		assert.Equal(t, p.NeedsLower, p.Berth == "B1-17", "each berth goes to whom it suits")
	}
	again, err := s.Hold(t.Context(), r)
	require.NoError(t, err)
	assert.Equal(t, b.ID, again.ID, "a retry")

	late := request(run, 2, 4, 2)
	late.Berths = []string{"B1-17", "B1-20"}
	_, err = s.Hold(t.Context(), late)
	var taken TakenError
	require.ErrorAs(t, err, &taken)
	assert.Contains(t, taken.Offer, "B1-20", "what is still free stays in the offer")
	assert.Len(t, taken.Offer, 2)
	late.Berths, late.IdempotencyKey = taken.Offer, "second"
	assert.Equal(t, taken.Offer, hold(t, s, late).Berths, "the offer can be held")

	after := request(run, 3, 6, 1)
	after.Berths = []string{"B1-17"}
	hold(t, s, after) // the stretch after the first party

	for _, bad := range [][]string{{"B1-1"}, {"B1-1", "B1-1"}, {"B1-1", "B9-1"}, {"B1-1", "nonsense"}} {
		r := request(run, 0, 1, 2)
		r.Berths = bad
		_, err := s.Hold(t.Context(), r)
		assert.ErrorIs(t, err, ErrInvalid, "%v", bad)
	}
	assertSound(t, s, run)
}

func TestManyPeoplePickOneBerth(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	var held, offered atomic.Int64
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			r := request(run, 0, 6, 1)
			r.Berths = []string{"B1-1"}
			_, err := s.Hold(context.Background(), r)
			var taken TakenError
			switch {
			case err == nil:
				held.Add(1)
			case errors.As(err, &taken) && len(taken.Offer) == 1 && taken.Offer[0] != "B1-1":
				offered.Add(1)
			default:
				t.Errorf("hold: %v", err)
			}
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, held.Load())
	assert.EqualValues(t, 199, offered.Load())
	assertSound(t, s, run)
}
