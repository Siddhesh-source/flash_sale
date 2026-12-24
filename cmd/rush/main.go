// Command rush opens a new run and sends simulated clients at it, then checks
// that no berth was sold twice. It talks to Postgres directly, with no waiting
// room in front, so it shows what the engine does with the full crowd.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/booking"
	"github.com/Siddhesh-source/flash-sale/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

func main() {
	log.SetFlags(0)
	clients := flag.Int("clients", 10_000, "simulated clients, one booking attempt each")
	over := flag.Duration("over", 10*time.Second, "time over which the clients arrive")
	coaches := flag.Int("coaches", 1, "coaches in the run, 72 berths each")
	release := flag.Float64("release", 0.1, "share of successful holds that are given up at once")
	conns := flag.Int("conns", 20, "database connections")
	flag.Parse()
	if err := run(*clients, *over, *coaches, *release, *conns); err != nil {
		log.Fatal(err)
	}
}

type outcome struct {
	latency time.Duration
	err     error
}

func run(clients int, over time.Duration, coaches int, release float64, conns int) error {
	ctx := context.Background()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("DATABASE_URL must be set")
	}
	if clients < 1 || conns < 1 {
		return errors.New("clients and conns must be at least 1")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return err
	}
	cfg.MaxConns = int32(conns)
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	sqlDB := stdlib.OpenDBFromPool(db)
	defer sqlDB.Close()
	if err := migrations.Up(ctx, sqlDB); err != nil {
		return err
	}

	store := booking.New(db, booking.DefaultRules())
	if err := warmUp(ctx, store, conns); err != nil {
		return fmt.Errorf("warm up: %w", err)
	}
	runID, err := openRun(ctx, store, coaches)
	if err != nil {
		return err
	}
	fmt.Printf("run %s: %d berths, 6 legs, %d clients over %s\n", runID, coaches*72, clients, over)

	outcomes := make([]outcome, clients)
	start := time.Now()
	var wg sync.WaitGroup
	for i := range clients {
		wg.Go(func() {
			// Latency counts from when the client meant to arrive, so time
			// spent waiting for a free connection is included.
			arrival := start.Add(time.Duration(float64(over) * float64(i) / float64(clients)))
			time.Sleep(time.Until(arrival))
			req := randomRequest(runID)
			b, err := store.Hold(ctx, req)
			outcomes[i] = outcome{time.Since(arrival), err}
			if err == nil && rand.Float64() < release {
				if _, err := store.Release(ctx, b.ID, req.UserID); err != nil {
					log.Printf("release: %v", err)
				}
			}
		})
	}
	wg.Wait()
	elapsed := time.Since(start)

	var held, refused, fragmented, failed int
	var holdTimes, refusalTimes []time.Duration
	for _, o := range outcomes {
		switch {
		case o.err == nil:
			held++
			holdTimes = append(holdTimes, o.latency)
		case errors.Is(o.err, booking.ErrNoBerths):
			refused++
			refusalTimes = append(refusalTimes, o.latency)
			if errors.Is(o.err, booking.ErrFragmented) {
				fragmented++
			}
		default:
			if failed++; failed == 1 {
				log.Printf("first failure: %v", o.err)
			}
		}
	}
	audit, err := store.Audit(ctx, runID)
	if err != nil {
		return err
	}
	fmt.Printf("finished in %s, %.0f attempts/s\n", elapsed.Round(time.Millisecond), float64(clients)/elapsed.Seconds())
	fmt.Printf("held      %6d   %s\n", held, percentiles(holdTimes))
	fmt.Printf("refused   %6d   %s\n", refused, percentiles(refusalTimes))
	fmt.Printf("          %6d   of those had room on every leg, on different berths\n", fragmented)
	fmt.Printf("failed    %6d\n", failed)
	fmt.Printf("double-sold berths: %d, bookings without their berths: %d\n", audit.DoubleSold, audit.WithoutBerths)
	if audit != (booking.Audit{}) || failed > 0 {
		return errors.New("the run is not sound")
	}
	if held == 0 {
		return errors.New("nothing was sold, so this run proves nothing")
	}
	return nil
}

func openRun(ctx context.Context, store *booking.Store, coaches int) (uuid.UUID, error) {
	now := time.Now()
	return store.CreateRun(ctx, booking.NewRun{
		OriginDate: now, Class: booking.ThreeAC, Coaches: coaches,
		OpensAt: now.Add(-time.Minute), ChartAt: now.Add(time.Hour),
	})
}

// warmUp makes every connection plan the engine's queries before the crowd
// arrives. A cold connection plans them while it holds the run lock, which
// makes everyone else wait. Each connection gets a run of its own, so all of
// them are busy at once and none is reused while another stays cold.
func warmUp(ctx context.Context, store *booking.Store, conns int) error {
	errs := make([]error, conns)
	var wg sync.WaitGroup
	for i := range conns {
		wg.Go(func() {
			runID, err := openRun(ctx, store, 1)
			// Postgres settles on a reusable plan after five executions.
			for n := 0; n < 10 && err == nil; n++ {
				req := randomRequest(runID)
				var b booking.Booking
				if b, err = store.Hold(ctx, req); err == nil {
					_, err = store.Release(ctx, b.ID, req.UserID)
				}
			}
			errs[i] = err
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func randomRequest(runID uuid.UUID) booking.HoldRequest {
	from := rand.IntN(6)
	req := booking.HoldRequest{
		RunID: runID, UserID: uuid.New(), IdempotencyKey: uuid.NewString(),
		From: from, To: from + 1 + rand.IntN(6-from),
	}
	for range 1 + rand.IntN(4) {
		req.Passengers = append(req.Passengers, booking.Passenger{Name: "Simulated", Age: 30, Gender: "X"})
	}
	return req
}

func percentiles(d []time.Duration) string {
	if len(d) == 0 {
		return "no samples"
	}
	slices.Sort(d)
	at := func(p float64) time.Duration { return d[int(p*float64(len(d)-1))].Round(10 * time.Microsecond) }
	return fmt.Sprintf("p50 %s  p99 %s  max %s", at(0.50), at(0.99), at(1))
}
