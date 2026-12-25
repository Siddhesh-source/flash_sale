package booking

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The cities with the most people, of those in the timetable.
var biggest = []string{"BCT", "NDLS", "SBC", "SC", "ADI", "MAS", "HWH", "ST", "PUNE", "JP"}

func TestTimetableIsSound(t *testing.T) {
	require.Len(t, timetable.trains, 100)
	names := map[string]bool{}
	for _, c := range timetable.cities {
		assert.False(t, names[c.Code] || names[c.Name] || c.Name == "", "city %v", c)
		names[c.Code], names[c.Name] = true, true
	}
	numbers := map[string]bool{"F101": true}
	direct := map[[2]string]int{}
	for _, tr := range timetable.trains {
		assert.False(t, numbers[tr.number], "number %s", tr.number)
		numbers[tr.number] = true
		assert.NotEmpty(t, tr.name)
		require.GreaterOrEqual(t, len(tr.stops), 2)
		require.LessOrEqual(t, len(tr.stops)-1, 62, "legs of %s", tr.number)
		assert.Equal(t, 0, tr.stops[0].km)
		assert.Less(t, tr.stops[0].departs, 24*60, "the origin is on day one")
		seen := map[string]bool{}
		for i, s := range tr.stops {
			assert.True(t, names[s.code], "%s stops at unknown %s", tr.number, s.code)
			assert.False(t, seen[s.code], "%s stops at %s twice", tr.number, s.code)
			seen[s.code] = true
			assert.LessOrEqual(t, s.arrives, s.departs)
			if i > 0 {
				before := tr.stops[i-1]
				assert.Greater(t, s.km, before.km, "%s at %s", tr.number, s.code)
				require.Greater(t, s.arrives, before.departs, "%s at %s", tr.number, s.code)
				speed := float64(s.km-before.km) / float64(s.arrives-before.departs) * 60
				assert.True(t, speed > 30 && speed < 110, "%s reaches %s at %.0f km/h", tr.number, s.code, speed)
			}
			for _, later := range tr.stops[i+1:] {
				direct[[2]string{s.code, later.code}]++
			}
		}
	}
	for name, corridor := range timetable.corridors {
		for _, a := range biggest {
			for _, b := range biggest {
				if a != b && slices.Contains(corridor, a) && slices.Contains(corridor, b) {
					assert.GreaterOrEqual(t, direct[[2]string{a, b}], 3, "trains from %s to %s along %s", a, b, name)
				}
			}
		}
	}
}

func TestParseTimetableRefusesNonsense(t *testing.T) {
	for _, bad := range []string{"bus 1", "train F1 A: ST 0 10:00", "train F1 A: ST x 10:00 10:00", "train F1 A: ST 0 25:00 10:00", "train F1 A: ST 0 10:00 x+10:00"} {
		_, err := parseTimetable(bad)
		assert.Error(t, err, bad)
	}
}

// Every date opens one run each 15 minutes, and the rest at 10:00 and 11:00.
func TestOpeningsAreSpreadOverTheDay(t *testing.T) {
	for d := range 5 {
		date := time.Date(2026, 12, 29+d, 0, 0, 0, 0, IST)
		midnight := date.AddDate(0, 0, -daysAhead)
		featured := map[time.Duration]int{}
		for nth := range timetable.trains {
			for _, class := range []Class{ThreeAC, Sleeper} {
				at := opensAt(nth, class, date).Sub(midnight)
				assert.True(t, at >= 0 && at < 24*time.Hour)
				if usual := map[Class]time.Duration{ThreeAC: 10 * time.Hour, Sleeper: 11 * time.Hour}[class]; at != usual {
					featured[at]++
				}
			}
		}
		for slot := range 24 * 4 {
			at := time.Duration(slot) * 15 * time.Minute
			if at != 10*time.Hour && at != 11*time.Hour {
				assert.Equal(t, 1, featured[at], "openings at %v", at)
			}
		}
	}
}

// onSale makes the runs of the timetable, once for all tests.
func onSale(t *testing.T, s *Store) {
	t.Helper()
	require.NoError(t, s.KeepOnSale(t.Context(), "fakepay"))
}

func TestServersMakeOneSetOfRuns(t *testing.T) {
	s := newStore(t)
	count := func() (runs, berths int) {
		require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*), (SELECT count(*) FROM berths b JOIN runs r ON r.id = b.run_id WHERE r.timetabled AND r.provider = 'fakepay')
			FROM runs WHERE timetabled AND provider = 'fakepay'`).Scan(&runs, &berths))
		return runs, berths
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { assert.NoError(t, s.KeepOnSale(context.Background(), "fakepay")) })
	}
	wg.Wait()
	runs, berths := count()
	assert.GreaterOrEqual(t, runs, 3*200, "the next three dates, and the one that opens tomorrow")
	onSale(t, s)
	again, sameBerths := count()
	assert.Equal(t, runs, again)
	assert.Equal(t, berths, sameBerths)
	_, err := db.Exec(t.Context(), `INSERT INTO runs SELECT (jsonb_populate_record(r, jsonb_build_object('id', gen_random_uuid()))).* FROM runs r
		WHERE r.timetabled AND r.provider = 'fakepay' LIMIT 1`)
	assert.ErrorContains(t, err, "runs_one_per_date")

	var wrong int
	require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*) FROM runs r WHERE r.timetabled AND r.provider = 'fakepay'
		AND (SELECT count(*) FROM berths WHERE run_id = r.id) <> CASE WHEN r.has_berths THEN 144 ELSE 0 END`).Scan(&wrong))
	assert.Zero(t, wrong, "two coaches, or none before the run opens")
	require.NoError(t, db.QueryRow(t.Context(), `SELECT count(*) FROM runs WHERE timetabled AND has_berths <> (opens_at <= now() + interval '30 minutes')`).Scan(&wrong))
	assert.Zero(t, wrong)

	var known float64
	require.NoError(t, db.QueryRow(t.Context(), `SELECT reltuples FROM pg_class WHERE oid = 'berths'::regclass`).Scan(&known))
	assert.GreaterOrEqual(t, known, 0.9*float64(berths), "the planner knows about the berths")

	next, err := s.Openings(t.Context(), "fakepay")
	require.NoError(t, err)
	require.NotEmpty(t, next)
	assert.WithinDuration(t, time.Now(), next[0].OpensAt, 15*time.Minute, "there is always an opening to wait for")
}

func TestNothingIsSoldBeforeTheBerthsAreThere(t *testing.T) {
	s := newStore(t)
	run := newRun(t, s)
	_, err := db.Exec(t.Context(), `UPDATE runs SET has_berths = false WHERE id = $1`, run)
	require.NoError(t, err)
	_, err = s.Hold(t.Context(), request(run, 0, 1, 1))
	assert.ErrorIs(t, err, ErrNotOpen)
	r, err := s.GetRun(t.Context(), run)
	require.NoError(t, err)
	assert.Equal(t, "scheduled", r.Status)
}

// Search and summaries must agree with a slow query that uses neither.
func TestSearchMatchesASlowQuery(t *testing.T) {
	s := newStore(t)
	onSale(t, s)
	sell(t, s, 300)
	summaries := NewSummaries(s)
	found := 0
	for range 150 {
		tr := timetable.trains[rand.IntN(100)]
		i, j := rand.IntN(len(tr.stops)), rand.IntN(len(tr.stops))
		from, to := tr.stops[i].code, tr.stops[j].code
		if rand.IntN(5) == 0 {
			to = timetable.cities[rand.IntN(len(timetable.cities))].Code
		}
		date := time.Now().In(IST).AddDate(0, 0, rand.IntN(6))
		departures, err := s.Departures(t.Context(), "fakepay", from, to, date)
		require.NoError(t, err)
		got := []string{}
		for _, d := range departures {
			all, err := summaries.Of(t.Context(), d.RunID)
			require.NoError(t, err)
			v, ok := all[d.RunID].Vacancy(d.From, d.To)
			require.True(t, ok)
			got = append(got, fmt.Sprint(d.RunID, d.DepartsAt.Unix(), d.ArrivesAt.Unix(), v.FreeBerths, v.FarePaise))
		}
		rows, err := db.Query(t.Context(), `
			SELECT r.id, r.class,
			       extract(epoch FROM (r.origin_date + a.departs_min * interval '1 minute') AT TIME ZONE 'Asia/Kolkata')::bigint,
			       extract(epoch FROM (r.origin_date + b.arrives_min * interval '1 minute') AT TIME ZONE 'Asia/Kolkata')::bigint,
			       (SELECT count(*) FROM berths x WHERE x.run_id = r.id AND NOT EXISTS (SELECT 1 FROM allocations l
			            WHERE l.berth_id = x.id AND l.active AND l.legs && int4range(a.position, b.position))),
			       b.distance_km - a.distance_km
			FROM runs r, stations a, stations b
			WHERE a.train_id = r.train_id AND b.train_id = r.train_id AND a.code = $1 AND b.code = $2 AND a.position < b.position
			  AND r.timetabled AND r.provider = 'fakepay' AND r.closes_at > now() AND r.charted_at IS NULL
			  AND to_char(r.origin_date + a.departs_min * interval '1 minute', 'YYYY-MM-DD') = $3`, from, to, date.Format(time.DateOnly))
		require.NoError(t, err)
		want, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) {
			var id uuid.UUID
			var class Class
			var departs, arrives int64
			var free, km int
			err := row.Scan(&id, &class, &departs, &arrives, &free, &km)
			return fmt.Sprint(id, departs, arrives, free, s.rules.Tariffs[class].Fare(km, 1)), err
		})
		require.NoError(t, err)
		require.ElementsMatch(t, want, got, "%s to %s on %s", from, to, date.Format(time.DateOnly))
		found += len(got)
	}
	assert.Greater(t, found, 100, "the routes tried must have trains")
}

// saleRuns picks runs of the timetable that are open.
func saleRuns(t *testing.T, n int) (runs []uuid.UUID, legs map[uuid.UUID]int) {
	t.Helper()
	rows, err := db.Query(t.Context(), `SELECT id, leg_count FROM runs WHERE timetabled AND provider = 'fakepay' AND has_berths
		AND opens_at <= now() AND closes_at > now() + interval '5 minutes' ORDER BY random() LIMIT $1`, n)
	require.NoError(t, err)
	legs = map[uuid.UUID]int{}
	var id uuid.UUID
	var count int
	_, err = pgx.ForEachRow(rows, []any{&id, &count}, func() error {
		runs, legs[id] = append(runs, id), count
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, runs)
	return runs, legs
}

// sell makes random bookings on the trains of the timetable.
func sell(t *testing.T, s *Store, bookings int) {
	t.Helper()
	runs, legs := saleRuns(t, 100)
	for range bookings {
		run := runs[rand.IntN(len(runs))]
		from := rand.IntN(legs[run])
		if _, err := s.Hold(t.Context(), request(run, from, from+1+rand.IntN(legs[run]-from), 1+rand.IntN(4))); err != nil {
			require.ErrorIs(t, err, ErrNoBerths)
		}
	}
}

// Few accounts and addresses book on many trains at once, so runs, accounts
// and addresses are locked in every combination.
func TestManyTrainsAtOnce(t *testing.T) {
	s := newStore(t, func(r *Rules) { r.PayWindow, r.SettleGrace = 0, 100*time.Millisecond })
	onSale(t, s)
	runs, legs := saleRuns(t, 40)
	accounts, addresses := make([]uuid.UUID, 60), make([][]byte, 10)
	for i := range accounts {
		accounts[i] = newUser("person")
	}
	for i := range addresses {
		id := uuid.New()
		addresses[i] = id[:]
	}
	stop := make(chan struct{})
	var sweeper, wg sync.WaitGroup
	sweeper.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				_, err := s.ExpireDue(context.Background())
				assert.NoError(t, err)
			}
		}
	})
	results := make([]map[string]int, 16)
	for w := range results {
		results[w] = map[string]int{}
		wg.Go(func() {
			for range 60 {
				run := runs[rand.IntN(len(runs))]
				from := rand.IntN(legs[run])
				r := request(run, from, from+1+rand.IntN(legs[run]-from), 1+rand.IntN(4))
				r.UserID, r.Client = accounts[rand.IntN(len(accounts))], addresses[rand.IntN(len(addresses))]
				b, err := s.Hold(context.Background(), r)
				if code := refusal(err); code != "" {
					results[w][code]++
				} else {
					t.Errorf("hold: %v", err) // a deadlock would end up here
				}
				if err == nil && rand.IntN(2) == 0 {
					_, err := s.Release(context.Background(), b.ID, r.UserID)
					assert.NoError(t, err)
				}
			}
		})
	}
	wg.Wait()
	close(stop)
	sweeper.Wait()
	total := map[string]int{}
	for _, r := range results {
		for code, n := range r {
			total[code] += n
		}
	}
	t.Log(total)
	assert.NotZero(t, total["held"])
	for _, run := range runs {
		assertSound(t, s, run)
	}
}

func refusal(err error) string {
	for code, known := range map[string]error{"held": nil, "no berths": ErrNoBerths, "already": ErrAlreadyBooked, "account": ErrAccountLimit, "address": ErrTooManyHolds} {
		if known == nil && err == nil || known != nil && errors.Is(err, known) {
			return code
		}
	}
	return ""
}

func TestSummariesAreRebuiltOnlyWhenSomethingChanged(t *testing.T) {
	s := newStore(t)
	run, other := newRun(t, s), newRun(t, s)
	summaries := NewSummaries(s)
	assert.Zero(t, summaries.rebuilt.Load(), "nobody asked yet")
	free := func() int {
		all, err := summaries.Of(t.Context(), run, other, uuid.New())
		require.NoError(t, err)
		require.Len(t, all, 2)
		v, ok := all[run].Vacancy(0, 6)
		require.True(t, ok)
		return v.FreeBerths
	}
	for range 5 {
		assert.Equal(t, 72, free())
	}
	assert.EqualValues(t, 2, summaries.rebuilt.Load(), "once for each run")
	hold(t, s, request(run, 2, 4, 3))
	for range 5 {
		assert.Equal(t, 69, free())
	}
	assert.EqualValues(t, 3, summaries.rebuilt.Load(), "only the run that changed")
	_, ok := summaries.runs[run].Vacancy(0, 7)
	assert.False(t, ok, "beyond the route")
}

// Someone holds the lock of one run for long. Hundreds of others must not wait.
func TestOneSlowRunDoesNotHoldUpExpiry(t *testing.T) {
	s := newStore(t, func(r *Rules) { r.PayWindow, r.SettleGrace = 0, 0 })
	runs := make([]uuid.UUID, 12)
	for i := range runs {
		runs[i] = newRun(t, s)
		hold(t, s, request(runs[i], 0, 1, 1))
	}
	tx, err := db.Begin(t.Context())
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = tx.Exec(t.Context(), `SELECT 1 FROM runs WHERE id = $1 FOR UPDATE`, runs[5])
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.ExpireDue(context.Background())
	}()
	assert.Eventually(t, func() bool {
		var held int
		err := db.QueryRow(context.Background(), `SELECT count(*) FROM bookings WHERE run_id = ANY ($1) AND status = 'held'`, runs).Scan(&held)
		return err == nil && held == 1
	}, 3*time.Second, 20*time.Millisecond)
	require.NoError(t, tx.Rollback(t.Context()))
	<-done
}

// How many holds a second one server and its database manage, when everyone
// wants one train and when they want a hundred. The budget of the queue must
// stay well below the smaller number.
func BenchmarkHolds(b *testing.B) {
	s := newStore(b)
	for _, trains := range []int{1, 100} {
		b.Run(fmt.Sprintf("trains=%d", trains), func(b *testing.B) {
			runs := make([]uuid.UUID, trains)
			for i := range runs {
				runs[i] = newRun(b, s)
			}
			if _, err := db.Exec(b.Context(), `ANALYZE`); err != nil {
				b.Fatal(err)
			}
			var took []time.Duration
			var mu sync.Mutex
			b.SetParallelism(2)
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				var mine []time.Duration
				for pb.Next() {
					from := rand.IntN(6)
					r := request(runs[rand.IntN(trains)], from, from+1+rand.IntN(6-from), 1+rand.IntN(4))
					start := time.Now()
					held, err := s.Hold(context.Background(), r)
					mine = append(mine, time.Since(start))
					if errors.Is(err, ErrNoBerths) || errors.Is(err, ErrFragmented) {
						continue
					}
					if err != nil {
						b.Error(err)
						return
					}
					if _, err := s.Release(context.Background(), held.ID, r.UserID); err != nil {
						b.Error(err)
						return
					}
				}
				mu.Lock()
				took = append(took, mine...)
				mu.Unlock()
			})
			b.StopTimer()
			slices.Sort(took)
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "holds/s")
			b.ReportMetric(float64(took[len(took)*99/100].Microseconds())/1000, "p99-ms")
		})
	}
}
