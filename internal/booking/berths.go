package booking

import (
	"cmp"
	"slices"

	"github.com/google/uuid"
)

// berth is one berth and the legs already taken on it: bit i is leg i.
type berth struct {
	id     uuid.UUID
	coach  string
	number int
	bay    int
	taken  uint64
}

// legMask has a bit set for every leg of the journey [from, to).
func legMask(from, to int) uint64 { return (1<<to - 1) &^ (1<<from - 1) }

// slack is how many free legs would be left unused around the journey if it
// took this berth. Low slack keeps long stretches free for long journeys.
func (b berth) slack(from, to, legCount int) int {
	free := 0
	for i := from - 1; i >= 0 && b.taken&(1<<i) == 0; i-- {
		free++
	}
	for i := to; i < legCount && b.taken&(1<<i) == 0; i++ {
		free++
	}
	return free
}

// chooseBerths picks n berths that are free on every leg of [from, to), or
// nil if there are fewer than n. It prefers the tightest fit, then bays that
// can seat more of the party together, then the lowest berth number, so the
// same situation always gives the same answer.
func chooseBerths(berths []berth, from, to, legCount, n int) []berth {
	type candidate struct {
		berth
		slack    int
		together int
	}
	type bay struct {
		coach  string
		number int
		slack  int
	}
	journey := legMask(from, to)
	var fits []candidate
	size := map[bay]int{}
	for _, b := range berths {
		if b.taken&journey != 0 {
			continue
		}
		s := b.slack(from, to, legCount)
		fits = append(fits, candidate{berth: b, slack: s})
		size[bay{b.coach, b.bay, s}]++
	}
	if len(fits) < n {
		return nil
	}
	for i, c := range fits {
		// More seats than the party needs is no better than exactly enough.
		fits[i].together = min(size[bay{c.coach, c.bay, c.slack}], n)
	}
	slices.SortFunc(fits, func(a, b candidate) int {
		return cmp.Or(
			cmp.Compare(a.slack, b.slack),
			cmp.Compare(b.together, a.together),
			cmp.Compare(a.coach, b.coach),
			cmp.Compare(a.bay, b.bay),
			cmp.Compare(a.number, b.number),
		)
	})
	chosen := make([]berth, n)
	for i := range chosen {
		chosen[i] = fits[i].berth
	}
	slices.SortFunc(chosen, func(a, b berth) int {
		return cmp.Or(cmp.Compare(a.coach, b.coach), cmp.Compare(a.number, b.number))
	})
	return chosen
}

// everyLegHasRoom reports whether each leg of the journey has n free berths,
// counting different berths on different legs.
func everyLegHasRoom(berths []berth, from, to, n int) bool {
	for leg := from; leg < to; leg++ {
		free := 0
		for _, b := range berths {
			if b.taken&(1<<leg) == 0 {
				free++
			}
		}
		if free < n {
			return false
		}
	}
	return true
}
