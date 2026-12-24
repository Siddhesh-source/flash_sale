package booking

import (
	"math/bits"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/google/uuid"
)

// firstFit takes the lowest berth numbers that are free, for comparison.
func firstFit(berths []berth, from, to, _, n int) []berth {
	var chosen []berth
	for _, b := range berths {
		if b.taken&legMask(from, to) == 0 {
			if chosen = append(chosen, b); len(chosen) == n {
				return chosen
			}
		}
	}
	return nil
}

// BenchmarkBerthChoice sells one coach of six legs to random parties. Both ways
// of choosing get the same trains and the same requests. One iteration is one
// train; seat-legs-% is how much of it is sold.
func BenchmarkBerthChoice(b *testing.B) {
	for _, crowd := range []struct {
		name            string
		parties, leaves int // one in leaves gives its berths back
	}{{"150 parties", 150, 0}, {"1000 parties", 1000, 0}, {"1000 parties, 1 in 5 leaves", 1000, 5}} {
		for _, choice := range []struct {
			name   string
			choose func([]berth, int, int, int, int) []berth
		}{{"best fit", chooseBerths}, {"first fit", firstFit}} {
			b.Run(crowd.name+"/"+choice.name, func(b *testing.B) {
				sold, long, longAsked, groups, together := 0, 0, 0, 0, 0
				for train := range b.N {
					rng := rand.New(rand.NewPCG(uint64(train), 1))
					berths := make([]berth, berthsPerCoach)
					at := map[uuid.UUID]int{}
					for i := range berths {
						berths[i] = berth{id: uuid.New(), coach: "B1", number: i + 1, bay: i/8 + 1}
						at[berths[i].id] = i
					}
					type leaver struct {
						i    int
						mask uint64
					}
					var leaving []leaver
					for party := range crowd.parties {
						if party%50 == 49 { // some give their berths back, now and then
							for _, l := range leaving {
								berths[l.i].taken &^= l.mask
							}
							leaving = nil
						}
						from := rng.IntN(6)
						to, n := from+1+rng.IntN(6-from), 1+rng.IntN(4)
						leaves := crowd.leaves > 0 && rng.IntN(crowd.leaves) == 0
						chosen := choice.choose(berths, from, to, 6, n)
						if to-from >= 4 {
							longAsked++
							if chosen != nil {
								long++
							}
						}
						if n > 1 && chosen != nil {
							groups++
							if !slices.ContainsFunc(chosen, func(c berth) bool { return c.bay != chosen[0].bay }) {
								together++
							}
						}
						for _, c := range chosen {
							berths[at[c.id]].taken |= legMask(from, to)
							if leaves {
								leaving = append(leaving, leaver{at[c.id], legMask(from, to)})
							}
						}
					}
					for _, x := range berths {
						sold += bits.OnesCount64(x.taken)
					}
				}
				b.ReportMetric(100*float64(sold)/float64(b.N*berthsPerCoach*6), "seat-legs-%")
				b.ReportMetric(100*float64(long)/float64(longAsked), "long-journeys-served-%")
				b.ReportMetric(100*float64(together)/float64(groups), "groups-in-one-bay-%")
			})
		}
	}
}
