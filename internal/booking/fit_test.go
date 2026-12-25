package booking

import (
	"cmp"
	"fmt"
	"math"
	"math/bits"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

type chooser func(berths []berth, from, to, legCount int, party []person) []berth

// firstFit takes the lowest berth numbers that are free, for comparison.
func firstFit(berths []berth, from, to, _ int, party []person) []berth {
	var chosen []berth
	for _, b := range berths {
		if b.taken&legMask(from, to) == 0 {
			if chosen = append(chosen, b); len(chosen) == len(party) {
				return chosen
			}
		}
	}
	return nil
}

// tightestFirst is how berths were chosen before: the tightest fit, then bays
// that seat more of the party, then the lowest number, whoever the people are.
func tightestFirst(berths []berth, from, to, legCount int, party []person) []berth {
	n := len(party)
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

func emptyTrain(coaches int) []berth {
	train := make([]berth, 0, coaches*berthsPerCoach)
	for c := range coaches {
		for i := range berthsPerCoach {
			train = append(train, berth{id: uuid.New(), coach: fmt.Sprint("B", c+1), number: i + 1, bay: i/8 + 1, kind: berthKinds[i%8]})
		}
	}
	return train
}

func randomParty(rng *rand.Rand, wishes bool) []person {
	party := make([]person, 1+rng.IntN(4))
	for i := range party {
		party[i].needsLower = rng.IntN(100) < 15
		if wishes {
			party[i].wish = []string{"", "", "lower", "upper", "side"}[rng.IntN(5)]
		}
	}
	return party
}

func anyTrip(rng *rand.Rand) (from, to int) {
	from = rng.IntN(6)
	return from, from + 1 + rng.IntN(6-from)
}

// endToEnd is uneven demand: most trips begin near one end of the route and
// finish near the other.
func endToEnd(rng *rand.Rand) (from, to int) {
	if rng.IntN(10) < 7 {
		return rng.IntN(2), 5 + rng.IntN(2)
	}
	return anyTrip(rng)
}

// BenchmarkBerthChoice sells a train of six legs to random parties. Every way
// of choosing gets the same requests. One iteration is one train.
func BenchmarkBerthChoice(b *testing.B) {
	for _, crowd := range []struct {
		name                     string
		coaches, parties, leaves int // one in leaves gives its berths back
		trip                     func(*rand.Rand) (int, int)
	}{
		{"75 parties", 1, 75, 0, anyTrip},
		{"150 parties", 1, 150, 0, anyTrip},
		{"1000 parties", 1, 1000, 0, anyTrip},
		{"1000 parties, 1 in 5 leaves", 1, 1000, 5, anyTrip},
		{"300 parties, 2 coaches", 2, 300, 0, anyTrip},
		{"50 parties, end to end", 1, 50, 0, endToEnd},
		{"150 parties, end to end", 1, 150, 0, endToEnd},
		{"300 parties, 2 coaches, end to end", 2, 300, 0, endToEnd},
	} {
		for _, choice := range []struct {
			name   string
			choose chooser
		}{{"now", chooseBerths}, {"tightest first", tightestFirst}, {"first fit", firstFit}} {
			b.Run(crowd.name+"/"+choice.name, func(b *testing.B) {
				var sold, long, longAsked, groups, together, needs, met float64
				for train := range b.N {
					rng := rand.New(rand.NewPCG(uint64(train), 1))
					berths := emptyTrain(crowd.coaches)
					at := map[uuid.UUID]int{}
					for i, x := range berths {
						at[x.id] = i
					}
					type leaver struct {
						i    int
						mask uint64
					}
					var leaving []leaver
					for turn := range crowd.parties {
						if turn%50 == 49 { // some give their berths back, now and then
							for _, l := range leaving {
								berths[l.i].taken &^= l.mask
							}
							leaving = nil
						}
						from, to := crowd.trip(rng)
						party := randomParty(rng, false)
						leaves := crowd.leaves > 0 && rng.IntN(crowd.leaves) == 0
						chosen := choice.choose(berths, from, to, 6, party)
						if to-from >= 4 {
							longAsked++
							if chosen != nil {
								long++
							}
						}
						if chosen != nil && len(party) > 1 {
							groups++
							if inOneBay(chosen) {
								together++
							}
						}
						for i, c := range chosen {
							if party[i].needsLower {
								needs++
								if c.lower() {
									met++
								}
							}
							berths[at[c.id]].taken |= legMask(from, to)
							if leaves {
								leaving = append(leaving, leaver{at[c.id], legMask(from, to)})
							}
						}
					}
					for _, x := range berths {
						sold += float64(bits.OnesCount64(x.taken))
					}
				}
				b.ReportMetric(100*sold/float64(b.N*crowd.coaches*berthsPerCoach*6), "seat-legs-%")
				b.ReportMetric(100*long/longAsked, "long-journeys-%")
				b.ReportMetric(100*together/groups, "groups-in-one-bay-%")
				b.ReportMetric(100*met/needs, "lower-when-needed-%")
			})
		}
	}
}

// randomTrain has berths sold to random trips until about full of it is.
func randomTrain(rng *rand.Rand, coaches, legs int, full float64) []berth {
	train := emptyTrain(coaches)
	for i := range train {
		for leg := range legs {
			if rng.Float64() < full {
				train[i].taken |= 1 << leg
			}
		}
	}
	return train
}

// firstRules is how good a choice is on the rules that matter most. Lower is
// better, and the order of the numbers is the order of the rules.
func firstRules(chosen []berth, party []person) [4]int {
	type bay struct {
		coach  string
		number int
	}
	coaches, bays := map[string][2]int{}, map[bay]bool{}
	missed := 0
	for i, b := range chosen {
		ends, seen := coaches[b.coach]
		if !seen {
			ends = [2]int{b.bay, b.bay}
		}
		coaches[b.coach] = [2]int{min(ends[0], b.bay), max(ends[1], b.bay)}
		bays[bay{b.coach, b.bay}] = true
		if party[i].needsLower && !b.lower() {
			missed++
		}
	}
	span := 0
	for _, ends := range coaches {
		span += ends[1] - ends[0]
	}
	return [4]int{len(coaches), len(bays), span, missed}
}

// Every combination of berths is tried, and none may be better.
func TestNoOtherChoiceIsBetter(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	split := 0
	for try := range 3000 {
		train := randomTrain(rng, 1+rng.IntN(3), 6, 0.45+rng.Float64()*0.45)
		from, to := anyTrip(rng)
		party := randomParty(rng, true)
		var free []berth
		for _, b := range train {
			if b.taken&legMask(from, to) == 0 {
				free = append(free, b)
			}
		}
		if len(free) > 16 { // the search below would take too long
			train = slices.DeleteFunc(train, func(b berth) bool {
				return b.taken&legMask(from, to) == 0 && !slices.Contains(free[:16], b)
			})
			free = free[:16]
		}
		best := [4]int{math.MaxInt}
		var search func(chosen []berth)
		search = func(chosen []berth) {
			if len(chosen) == len(party) {
				if r := firstRules(chosen, party); slices.Compare(r[:], best[:]) < 0 {
					best = r
				}
				return
			}
			for _, b := range free {
				if !slices.Contains(chosen, b) {
					search(append(chosen, b))
				}
			}
		}
		search(nil)

		chosen := chooseBerths(train, from, to, 6, party)
		if len(free) < len(party) {
			assert.Nil(t, chosen)
			continue
		}
		if !assert.Equal(t, best, firstRules(chosen, party), "try %d: %v for %v", try, chosen, party) {
			return
		}
		if best[1] > 1 {
			split++
		}
		seen := map[uuid.UUID]bool{}
		for _, b := range chosen {
			assert.Zero(t, b.taken&legMask(from, to))
			assert.False(t, seen[b.id], "one berth for two people")
			seen[b.id] = true
		}
		rng.Shuffle(len(train), func(i, j int) { train[i], train[j] = train[j], train[i] })
		assert.Equal(t, chosen, chooseBerths(train, from, to, 6, party), "the order of the rows must not matter")
	}
	assert.Greater(t, split, 300, "enough parties that no bay can seat")
}

// BenchmarkChooseOnFourCoaches times many different trains, because how long
// it takes depends on what is free. One call is too short for the clock, so
// each train is timed over 50 calls.
func BenchmarkChooseOnFourCoaches(b *testing.B) {
	rng := rand.New(rand.NewPCG(3, 4))
	var took []time.Duration
	for range b.N {
		train := randomTrain(rng, 4, 20, rng.Float64()*0.3)
		party := make([]person, 4)
		for i := range party {
			party[i] = person{needsLower: rng.IntN(4) == 0, wish: []string{"", "lower", "upper", "side"}[rng.IntN(4)]}
		}
		from := rng.IntN(19)
		start := time.Now()
		for range 50 {
			chooseBerths(train, from, from+1, 20, party)
		}
		took = append(took, time.Since(start)/50)
	}
	slices.Sort(took)
	b.ReportMetric(float64(took[len(took)*99/100].Microseconds()), "p99-µs")
}
