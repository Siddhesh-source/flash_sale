package booking

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// berth is one berth and the legs already taken on it: bit i is leg i.
type berth struct {
	id     uuid.UUID
	coach  string
	number int
	bay    int
	kind   string // LB, MB, UB, SL or SU
	taken  uint64
}

func (b berth) String() string { return fmt.Sprintf("%s-%d", b.coach, b.number) }

const selectBerths = `
	SELECT b.id, b.coach, b.number, b.bay, b.kind, coalesce(a.taken, 0)
	FROM berths b LEFT JOIN (
		SELECT berth_id, bit_or((1::bigint << upper(legs)) - (1::bigint << lower(legs))) AS taken
		FROM allocations WHERE run_id = $1 AND active GROUP BY berth_id
	) a ON a.berth_id = b.id
	WHERE b.run_id = $1`

func collectBerths(rows pgx.Rows) ([]berth, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (berth, error) {
		var b berth
		var taken int64
		err := row.Scan(&b.id, &b.coach, &b.number, &b.bay, &b.kind, &taken)
		b.taken = uint64(taken)
		return b, err
	})
}

const insertAllocation = `INSERT INTO allocations (run_id, booking_id, passenger_id, berth_id, legs)
	VALUES ($1, $2, $3, $4, int4range($5, $6))`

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

// person is what matters about a passenger when berths are given out.
type person struct {
	needsLower bool
	wish       string // lower, upper, side or empty
}

func (b berth) lower() bool { return b.kind == "LB" || b.kind == "SL" }

// suits reports whether the berth is what someone wished for.
func (b berth) suits(wish string) bool {
	switch wish {
	case "lower":
		return b.lower()
	case "upper":
		return b.kind == "UB" || b.kind == "SU"
	case "side":
		return b.kind == "SL" || b.kind == "SU"
	}
	return true
}

// lowerByAge says who gets a lower berth without asking: men from 60, everyone
// else from 45.
func (p Passenger) lowerByAge() bool { return p.Age >= 60 || p.Age >= 45 && p.Gender != "M" }

func partyOf(passengers []Passenger) []person {
	party := make([]person, len(passengers))
	for i, p := range passengers {
		party[i] = person{needsLower: p.NeedsLower || p.lowerByAge(), wish: p.Wish}
	}
	return party
}

// labels names berths in the order of the train.
func labels(chosen []berth) []string {
	var names []string
	for _, b := range slices.SortedFunc(slices.Values(chosen), inTrainOrder) {
		names = append(names, b.String())
	}
	return names
}

// cost says how bad a choice is. Each unit outweighs everything below it that
// a party of four can add up to, so comparing two sums compares rule by rule.
type cost int64

const (
	higherNumber cost = 1                  // for each berth before it on the train
	spareLower        = higherNumber << 16 // a lower berth for someone who did not ask
	unusedLeg         = spareLower << 3    // a free leg next to the journey, too short to sell easily
	missedWish        = unusedLeg << 8
	missedNeed        = missedWish << 3 // someone who needs a lower berth has none
	bayApart          = missedNeed << 3 // for each bay between two parts of a party
	anotherBay        = bayApart << 7
	anotherCoach      = anotherBay << 3
	impossible        = anotherCoach << 4
)

// seating is a way to seat some of a party.
type seating struct {
	cost  cost
	berth [4]int16 // by passenger
}

// chooseBerths gives each passenger a berth that is free on every leg of
// [from, to), or returns nil if there are too few. Of all the ways to do it, it
// takes the best one: the party in as few coaches and then bays as possible and
// close together, then lower berths for those who need them, then wishes, then
// the tightest gaps, then the lowest numbers. The same train and party always
// give the same answer.
//
// It goes through the train once, bay by bay. For each part of the party, a set
// of passengers written as bits, it keeps the best seating so far. A party has
// at most four people, so there are at most 16 parts.
func chooseBerths(berths []berth, from, to, legCount int, party []person) []berth {
	n, journey := len(party), legMask(from, to)
	if n < 1 || n > 4 {
		return nil
	}
	var fits []berth
	for _, b := range berths {
		if b.taken&journey != 0 {
			continue
		}
		fits = append(fits, b)
	}
	if len(fits) < n {
		return nil
	}
	slices.SortFunc(fits, inTrainOrder)

	var none, before, coach [16]seating // the best before this bay, and before this coach
	for part := 1; part < 16; part++ {
		none[part].cost = impossible
	}
	before, coach = none, none
	bays := map[int][16]seating{} // the best that end in each bay of this coach
	for i := 0; i < len(fits); {
		first := fits[i]
		if i > 0 && fits[i-1].coach != first.coach {
			coach = before
			clear(bays)
		}
		// The best ways to come to this bay, with its price.
		enter := none
		for part := range enter {
			enter[part] = coach[part]
			enter[part].cost += anotherCoach + anotherBay
			for bay, end := range bays {
				if c := end[part].cost + anotherBay + cost(first.bay-bay)*bayApart; c < enter[part].cost {
					enter[part].cost, enter[part].berth = c, end[part].berth
				}
			}
		}
		here := none
		here[0].cost = impossible
		for ; i < len(fits) && fits[i].coach == first.coach && fits[i].bay == first.bay; i++ {
			b := fits[i]
			base := cost(i)*higherNumber + cost(b.slack(from, to, legCount))*unusedLeg
			for part := 1<<n - 1; part > 0; part-- { // downwards, so that nobody gets this berth twice
				for p, who := range party {
					// Of two alike passengers, the first gets the lower number.
					if part&(1<<p) == 0 || p > 0 && party[p-1] == who && part&(1<<(p-1)) == 0 {
						continue
					}
					rest := part &^ (1 << p)
					way := here[rest]
					if enter[rest].cost < way.cost {
						way = enter[rest]
					}
					way.cost += base + b.price(who)
					if way.cost < here[part].cost {
						way.berth[p] = int16(i)
						here[part] = way
					}
				}
			}
		}
		bays[first.bay] = here
		for part := 1; part < 1<<n; part++ {
			if here[part].cost < before[part].cost {
				before[part] = here[part]
			}
		}
	}
	chosen := make([]berth, n)
	for p, i := range before[1<<n-1].berth[:n] {
		chosen[p] = fits[i]
	}
	return chosen
}

// price is what this berth costs one passenger.
func (b berth) price(who person) cost {
	c := cost(0)
	if who.needsLower && !b.lower() {
		c += missedNeed
	}
	if !b.suits(who.wish) {
		c += missedWish
	}
	if b.lower() && !who.needsLower && who.wish != "lower" {
		c += spareLower
	}
	return c
}

func inTrainOrder(a, b berth) int {
	return cmp.Or(cmp.Compare(a.coach, b.coach), cmp.Compare(a.number, b.number))
}

// explain says why a party got these berths, as codes: one for the party and
// one for each passenger. Berths are as they were before this party. Each
// reason must be true of the berths, so a refusal says whether another such
// berth was free anywhere, or only away from the rest of the party.
func explain(berths []berth, from, to int, passengers []Passenger, chosen []berth, picked bool) (seating string, reasons []string) {
	switch {
	case picked:
		seating = "picked"
	case len(chosen) > 1 && inOneBay(chosen):
		seating = "together"
	case len(chosen) > 1:
		seating = "split"
	}
	refusal := func(of string, wanted func(berth) bool) string {
		if picked {
			return ""
		}
		for _, b := range berths {
			if b.taken&legMask(from, to) == 0 && wanted(b) && !slices.ContainsFunc(chosen, func(c berth) bool { return c.id == b.id }) {
				return of + "_apart"
			}
		}
		return of + "_not_free"
	}
	for i, p := range passengers {
		got, reason := chosen[i], ""
		switch {
		case p.NeedsLower && got.lower():
			reason = "lower_as_needed"
		case p.lowerByAge() && got.lower():
			reason = "lower_by_age"
		case p.NeedsLower || p.lowerByAge():
			reason = refusal("lower", berth.lower)
		case p.Wish == "":
		case got.suits(p.Wish):
			reason = "as_wished"
		default:
			reason = refusal("wish", func(b berth) bool { return b.suits(p.Wish) })
		}
		reasons = append(reasons, reason)
	}
	return seating, reasons
}

// TakenError refuses picked berths of which some are gone. Nothing is held.
type TakenError struct {
	Offer []string // the picked berths, with near ones for those that are gone; empty if too few are left
}

func (TakenError) Error() string { return "a picked berth is taken" }

// pickBerths finds the berths a passenger picked by name and gives each to
// the member of the party it suits best.
func pickBerths(berths []berth, from, to, legCount int, party []person, names []string) ([]berth, error) {
	var free, gone []berth
	for _, name := range names {
		i := slices.IndexFunc(berths, func(b berth) bool { return b.String() == name })
		switch {
		case i < 0:
			return nil, fmt.Errorf("%w: there is no berth %q on this run", ErrInvalid, name)
		case berths[i].taken&legMask(from, to) == 0:
			free = append(free, berths[i])
		default:
			gone = append(gone, berths[i])
		}
	}
	if len(gone) == 0 {
		return chooseBerths(free, from, to, legCount, party), nil
	}
	for _, g := range gone {
		best, least := -1, 0
		for i, b := range berths {
			if b.taken&legMask(from, to) != 0 || slices.ContainsFunc(free, func(f berth) bool { return f.id == b.id }) {
				continue
			}
			if away := g.distance(b); best < 0 || away < least {
				best, least = i, away
			}
		}
		if best < 0 {
			return nil, TakenError{}
		}
		free = append(free, berths[best])
	}
	return nil, TakenError{Offer: labels(free)}
}

// distance orders berths by how well they replace this one: the same coach,
// then a near bay, then a lower berth for a lower one, then a near number.
func (b berth) distance(other berth) int {
	abs := func(n int) int { return max(n, -n) }
	d := abs(b.bay-other.bay)*1000 + abs(b.number-other.number)
	if b.lower() != other.lower() {
		d += 500
	}
	if b.coach != other.coach {
		d += 1_000_000
	}
	return d
}

// inOneBay reports whether a party sits together.
func inOneBay(chosen []berth) bool {
	return !slices.ContainsFunc(chosen, func(b berth) bool { return b.coach != chosen[0].coach || b.bay != chosen[0].bay })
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
