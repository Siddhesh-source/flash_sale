// Command load sends a crowd through a running server as browsers would: open
// an account, solve the proof, join, wait, check the code, book and pay. Then
// it checks the database and prints each target with what was measured.
//
// It also stands in for the CDN: a few edges keep the public status for one
// second, so most looks at it never reach the server. Every visitor names their
// own address in X-Forwarded-For, so the server must trust this machine with
// TRUSTED_PROXIES. It must use fakepay, with RUSH_BOTS=0.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type options struct {
	server, metrics, bank string
	people, bots          int
	botAddresses          int
	over                  time.Duration
	before                float64
	edges                 int
	coaches               int
	patience              time.Duration
	out, note             string
}

func main() {
	log.SetFlags(0)
	var o options
	flag.StringVar(&o.server, "server", "http://127.0.0.1:8080", "the API")
	flag.StringVar(&o.metrics, "metrics", "http://127.0.0.1:9091/metrics", "its metrics page")
	flag.StringVar(&o.bank, "fakepay", "http://127.0.0.1:8090", "the pretend payment provider")
	flag.IntVar(&o.people, "people", 9000, "people, each with one account and one address")
	flag.IntVar(&o.bots, "bots", 1000, "bot accounts wanted")
	flag.IntVar(&o.botAddresses, "bot-addresses", 20, "addresses the bots share")
	flag.DurationVar(&o.over, "over", 10*time.Second, "time over which the people arrive")
	flag.Float64Var(&o.before, "before", 0.9, "share of that time before booking opens")
	flag.IntVar(&o.edges, "edges", 20, "places of the CDN that each keep their own copy of the status")
	flag.IntVar(&o.coaches, "coaches", 1, "coaches in the run, 72 berths each")
	flag.DurationVar(&o.patience, "patience", 5*time.Minute, "how long a client keeps trying")
	flag.StringVar(&o.out, "out", "", "also save the result as JSON here")
	flag.StringVar(&o.note, "note", "", "what to remember about this run, saved with the result")
	flag.Parse()
	if err := run(context.Background(), o); err != nil {
		log.Fatal(err)
	}
}

// Result is one run of the load test.
type Result struct {
	At       time.Time `json:"at"`
	Note     string    `json:"note,omitempty"`
	People   int       `json:"people"`
	Bots     int       `json:"bots"`
	Coaches  int       `json:"coaches"`
	Seconds  float64   `json:"seconds"`
	Requests int64     `json:"requests"`
	Failed   int64     `json:"failed"` // no answer, or a 5xx
	Problems []string  `json:"problems,omitempty"`

	SoldOutAfter float64        `json:"sold_out_after_seconds"` // from opening to the first refusal
	Ends         map[string]int `json:"ends"`                   // how each client's visit ended
	PeopleHeld   int            `json:"people_with_berths"`
	BotsHeld     int            `json:"bots_with_berths"`

	Tickets       int   `json:"tickets"`        // in the queue
	BotTickets    int   `json:"bot_tickets"`    // that the limits let them get
	Early         int   `json:"early_tickets"`  // given out before opening
	Looks         int64 `json:"looks"`          // at the public status
	StatusFetches int64 `json:"status_fetches"` // looks that reached the server

	Join       Times   `json:"join"`              // open an account and join
	Hold       Times   `json:"hold"`              // the request that got berths
	Refusal    Times   `json:"refusal"`           // the request that found none
	Status     Times   `json:"status"`            // reading the public status from the server
	Ticket     Times   `json:"capture_to_ticket"` // money accepted to ticket saved
	Release    Times   `json:"deadline_to_free"`  // hold ended to berth free
	WebhookP99 float64 `json:"webhook_p99_at_most_ms"`
	Webhooks   float64 `json:"webhooks"`

	Paid     int           `json:"paid"` // payments the provider accepted
	Unplaced int           `json:"payments_without_a_place"`
	Audit    booking.Audit `json:"audit"`
}

func run(ctx context.Context, o options) error {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("DATABASE_URL must be set, to the server's database")
	}
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return err
	}
	defer db.Close()
	store := booking.New(db, booking.DefaultRules())

	before, err := webhookTimes(ctx, o.metrics)
	if err != nil {
		return err
	}
	start := time.Now().Add(time.Second)
	opens := start.Add(time.Duration(float64(o.over) * o.before))
	id, err := store.CreateRun(ctx, booking.NewRun{OriginDate: opens.Add(32 * time.Hour).In(booking.IST), Class: booking.ThreeAC,
		Provider: "fakepay", Coaches: o.coaches, OpensAt: opens, ChartAt: opens.Add(24 * time.Hour)})
	if err != nil {
		return err
	}
	log.Printf("run %s: %d berths, %d people over %s and %d bots", id, 72*o.coaches, o.people, o.over, o.bots)
	c := newCrowd(o, id, start, opens)
	c.visit(ctx)

	r := c.result()
	r.At, r.Note, r.Seconds = start, o.note, time.Since(start).Seconds()
	after, err := webhookTimes(ctx, o.metrics)
	if err != nil {
		return err
	}
	r.WebhookP99, r.Webhooks = after.since(before)

	// What the clients know they paid is held against our records.
	paid := make([]string, 0, len(c.paid))
	for payment := range c.paid {
		paid = append(paid, payment)
	}
	// A webhook may still be on its way for the last ones.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		lost, err := store.Unplaced(ctx, "fakepay", paid)
		if err != nil {
			return err
		}
		if r.Unplaced = len(lost); r.Unplaced == 0 || time.Now().After(deadline) {
			break
		}
	}
	r.Paid = len(paid)
	if r.Ticket, err = ticketTimes(ctx, db, c.paid); err != nil {
		return err
	}
	if r.Audit, err = store.Audit(ctx, id); err != nil {
		return err
	}
	if r.Release, err = releaseTimes(ctx, db, store); err != nil {
		return err
	}
	r.print(os.Stdout)
	if o.out != "" {
		body, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(o.out, append(body, '\n'), 0o644); err != nil {
			return err
		}
	}
	if r.Audit != (booking.Audit{}) || r.Unplaced > 0 {
		return errors.New("the run is not sound")
	}
	if r.Hold.N == 0 || r.Paid == 0 {
		return errors.New("nothing was sold, so this run proves nothing")
	}
	return nil
}

// ticketTimes measures from the provider's yes to the event that made the
// booking a ticket or gave it a place on the waitlist.
func ticketTimes(ctx context.Context, db *pgxpool.Pool, paid map[string]time.Time) (Times, error) {
	ids := make([]string, 0, len(paid))
	for id := range paid {
		ids = append(ids, id)
	}
	rows, err := db.Query(ctx, `
		SELECT p.provider_payment_id, min(e.occurred_at)
		FROM payments p JOIN bookings k ON k.id = p.booking_id
		JOIN run_events e ON e.run_id = k.run_id
		JOIN LATERAL jsonb_array_elements(e.changes) c ON (c->>'booking_id')::uuid = k.id AND c->>'kind' IN ('booked', 'waitlisted')
		WHERE p.provider = 'fakepay' AND p.provider_payment_id = ANY ($1) AND p.disposition = 'ticket' GROUP BY 1`, ids)
	if err != nil {
		return Times{}, fmt.Errorf("read ticket times: %w", err)
	}
	var took []time.Duration
	var id string
	var at time.Time
	if _, err := pgx.ForEachRow(rows, []any{&id, &at}, func() error {
		took = append(took, max(0, at.Sub(paid[id])))
		return nil
	}); err != nil {
		return Times{}, fmt.Errorf("read ticket times: %w", err)
	}
	return summary(took), nil
}

// releaseTimes lets 300 holds on a run of their own end at different moments,
// while the server's sweeper works, and measures how late each berth was freed.
func releaseTimes(ctx context.Context, db *pgxpool.Pool, store *booking.Store) (Times, error) {
	now := time.Now()
	id, err := store.CreateRun(ctx, booking.NewRun{Kind: booking.Rush, OriginDate: now, Class: booking.ThreeAC, Provider: "fakepay", Coaches: 5,
		OpensAt: now.Add(-time.Minute), ChartAt: now.Add(time.Hour)})
	if err != nil {
		return Times{}, err
	}
	users, err := store.Bots(ctx, 300)
	if err != nil {
		return Times{}, err
	}
	for _, user := range users {
		if _, err := store.Hold(ctx, booking.HoldRequest{RunID: id, UserID: user, To: 6, IdempotencyKey: uuid.NewString(), Simulated: true,
			Passengers: []booking.Passenger{{Name: "Simulated", Age: 30, Gender: "X"}}}); err != nil {
			return Times{}, err
		}
	}
	if _, err := db.Exec(ctx, `WITH due AS (SELECT id, clock_timestamp() + random() * interval '10 seconds' AS at FROM bookings WHERE run_id = $1)
		UPDATE bookings k SET pay_by = due.at, hold_expires_at = due.at FROM due WHERE k.id = due.id`, id); err != nil {
		return Times{}, fmt.Errorf("set deadlines: %w", err)
	}
	time.Sleep(16 * time.Second)
	rows, err := db.Query(ctx, `
		SELECT extract(epoch FROM e.occurred_at - k.hold_expires_at)::float8
		FROM run_events e JOIN LATERAL jsonb_array_elements(e.changes) c ON c->>'kind' = 'expired'
		JOIN bookings k ON k.id = (c->>'booking_id')::uuid WHERE e.run_id = $1`, id)
	if err != nil {
		return Times{}, fmt.Errorf("read expiry times: %w", err)
	}
	seconds, err := pgx.CollectRows(rows, pgx.RowTo[float64])
	if err != nil {
		return Times{}, fmt.Errorf("read expiry times: %w", err)
	}
	if len(seconds) != len(users) {
		return Times{}, fmt.Errorf("%d of %d holds ended in time", len(seconds), len(users))
	}
	took := make([]time.Duration, len(seconds))
	for i, s := range seconds {
		took[i] = time.Duration(s * float64(time.Second))
	}
	return summary(took), nil
}
