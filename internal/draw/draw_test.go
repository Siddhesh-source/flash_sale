package draw

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedOf(n int) []byte {
	s := sha256.Sum256(binary.BigEndian.AppendUint64(nil, uint64(n)))
	return s[:]
}

func TestTicketsCannotBeForged(t *testing.T) {
	key := []byte("key")
	ticket := Ticket{Run: uuid.New(), User: uuid.New(), Lane: Back, Epoch: 7, Late: 9}
	text := ticket.Sign(key)
	got, err := Open(key, text)
	require.NoError(t, err)
	assert.Equal(t, ticket, got)
	_, err = Open([]byte("other"), text)
	assert.ErrorIs(t, err, ErrBadTicket)
	front := ticket
	front.Lane = Front
	forged := front.Sign([]byte("guess"))
	for _, bad := range []string{"", "x", text[:len(text)-2], text + "AA", forged} {
		_, err := Open(key, bad)
		assert.ErrorIs(t, err, ErrBadTicket, bad)
	}
}

func TestLateArrivalsComeAfterTheDraw(t *testing.T) {
	run := uuid.New()
	for range 10_000 {
		assert.Less(t, Ticket{Run: run, User: uuid.New()}.Place(seedOf(1), 1000), uint64(1000))
	}
	assert.EqualValues(t, 1000, Ticket{Run: run, User: uuid.New(), Late: 1}.Place(seedOf(1), 1000))
	assert.EqualValues(t, 1001, Ticket{Run: run, User: uuid.New(), Late: 2}.Place(seedOf(1), 1000))
}

// crowd makes visitors: a tenth are bots. A twentieth of the people
// share an address with 19 others, as on a mobile network.
type visitor struct {
	ticket      Ticket
	bot, shared bool
}

func crowd(run uuid.UUID, visitors, botAddresses int, perAddress int64) (all []visitor, front uint64) {
	bots := visitors / 10
	sharing := (visitors - bots) / 20
	all = make([]visitor, visitors)
	for i := range all {
		v := &all[i]
		nth := int64(1)
		switch {
		case i < bots:
			v.bot, nth = true, int64(i/botAddresses)+1
		case i < bots+sharing:
			v.shared, nth = true, int64((i-bots)%20)+1
		}
		id := sha256.Sum256(binary.BigEndian.AppendUint64([]byte("visitor"), uint64(i)))
		v.ticket = Ticket{Run: run, User: uuid.UUID(id[:16])}
		if nth > perAddress {
			v.ticket.Lane = Middle
		}
		if v.ticket.Lane == Front {
			front++
		}
	}
	return all, front
}

// parallel calls fn for parts of n items on every processor.
func parallel(n int, fn func(from, to int)) {
	parts := runtime.GOMAXPROCS(0)
	var wg sync.WaitGroup
	for p := range parts {
		wg.Go(func() { fn(p*n/parts, (p+1)*n/parts) })
	}
	wg.Wait()
}

// The places of a million tickets must be spread evenly.
func TestAMillionPlacesAreEven(t *testing.T) {
	const visitors, bins = 1_000_000, 1000
	all, front := crowd(uuid.New(), visitors, visitors, math.MaxInt64)
	places := make([]uint64, visitors)
	parallel(visitors, func(from, to int) {
		for i := from; i < to; i++ {
			places[i] = all[i].ticket.Place(seedOf(7), front)
		}
	})
	var count [bins]float64
	for _, p := range places {
		count[p*bins/visitors]++
	}
	chi := 0.0
	for _, n := range count {
		chi += (n - visitors/bins) * (n - visitors/bins) / (visitors / bins)
	}
	// With 999 degrees of freedom a fair draw stays below 1,143 in 999 of 1,000 cases.
	t.Logf("chi-squared %.0f", chi)
	assert.Less(t, chi, 1143.0)
}

// About 300 people have had their turn when a train of one coach is full, so
// only the first places matter. Bots must not win more than their addresses.
func TestBotsNeedAddresses(t *testing.T) {
	const visitors, winners, draws, perAddress = 1_000_000, 300, 10, 4
	for _, tc := range []struct {
		addresses int
		limit     int64
		most      float64 // percent of the first places
	}{
		{20, math.MaxInt64, 12}, // the rule off
		{20, perAddress, 0.5},
		{1_000, perAddress, 2},
		{10_000, perAddress, 6},
		{100_000, perAddress, 13},
	} {
		name := fmt.Sprintf("%d addresses, limit %d", tc.addresses, tc.limit)
		run := uuid.New()
		all, front := crowd(run, visitors, tc.addresses, tc.limit)
		var mu sync.Mutex
		won, bots, shared := 0, 0, 0
		for d := range draws {
			seed := seedOf(d)
			parallel(visitors, func(from, to int) {
				w, b, s := 0, 0, 0
				for _, v := range all[from:to] {
					if v.ticket.Lane == Front && v.ticket.Place(seed, front) < winners {
						w++
						if v.bot {
							b++
						}
						if v.shared {
							s++
						}
					}
				}
				mu.Lock()
				defer mu.Unlock()
				won, bots, shared = won+w, bots+b, shared+s
			})
		}
		share := 100 * float64(bots) / float64(won)
		t.Logf("%-40s bots won %.2f%%, people on shared addresses %.2f%%", name, share, 100*float64(shared)/float64(won))
		// The number of winners is random too, with a deviation of about 55. This is five of them.
		assert.InDelta(t, winners*draws, won, 275, name)
		assert.LessOrEqual(t, share, tc.most, name)
	}
}

func BenchmarkSign(b *testing.B) {
	key, t := []byte("key"), Ticket{Run: uuid.New(), User: uuid.New()}
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			t.Sign(key)
		}
	})
}

func BenchmarkOpenAndPlace(b *testing.B) {
	key := []byte("key")
	text := Ticket{Run: uuid.New(), User: uuid.New()}.Sign(key)
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			t, err := Open(key, text)
			if err != nil {
				b.Fatal(err)
			}
			t.Place(key, 1_000_000)
		}
	})
}
