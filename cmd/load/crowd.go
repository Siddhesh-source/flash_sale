package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/admission"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/cashier"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/draw"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakepay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
	"github.com/google/uuid"
)

// crowd is everyone who tries to book on one run, and what they saw.
type crowd struct {
	options
	run          uuid.UUID
	start, opens time.Time
	http         *http.Client
	edges        []edge
	joined       chan *visitor // to the ones who wait
	busy         atomic.Int64  // visitors who are arriving or have their turn

	requests, failed atomic.Int64 // to our server or the bank
	polls, fetches   atomic.Int64 // looks at the status, and those that reached our server

	mu                   sync.Mutex
	joins, looks         []time.Duration
	holds, refusals      []time.Duration
	ends                 map[string]int
	problems             map[string]int
	paid                 map[string]time.Time // when the provider said yes, by payment ID
	peopleHeld, botsHeld int
	tickets, botTickets  int
	early                int // tickets given out before opening
	soldOut              time.Time
}

func newCrowd(o options, run uuid.UUID, start, opens time.Time) *crowd {
	c := &crowd{options: o, run: run, start: start, opens: opens, edges: make([]edge, o.edges), joined: make(chan *visitor, 10_000),
		ends: map[string]int{}, problems: map[string]int{}, paid: map[string]time.Time{},
		http: &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
			MaxConnsPerHost: 256, MaxIdleConnsPerHost: 256, IdleConnTimeout: 30 * time.Second}}}
	return c
}

// status is what the page of someone who waits reads.
type status struct {
	State     string           `json:"state"`
	ProofBits int              `json:"proof_bits"`
	Queue     waitingroom.Line `json:"queue"`
	booking.Vacancy
	seed []byte
}

// edge is one place of a CDN. It keeps the status of each journey for the
// second that the server allows, and asks for a new one only when somebody
// wants it.
type edge [6][7]struct { // by from and to
	mu     sync.Mutex
	status status
	read   time.Time
}

func (v *visitor) look(ctx context.Context) (status, error) {
	v.polls.Add(1)
	e := &v.edges[v.number%len(v.edges)][v.from][v.to]
	e.mu.Lock()
	defer e.mu.Unlock()
	if time.Since(e.read) < time.Second {
		return e.status, nil
	}
	v.fetches.Add(1)
	var s status
	took, err := v.call(ctx, "GET", fmt.Sprintf("%s/api/runs/%s/status?from=%d&to=%d", v.server, v.run, v.from, v.to), nil, &s, "")
	if err != nil {
		return status{}, err
	}
	if s.seed, err = hex.DecodeString(s.Queue.Seed); err != nil {
		return status{}, err
	}
	e.status, e.read = s, time.Now()
	v.mu.Lock()
	v.looks = append(v.looks, took)
	v.mu.Unlock()
	return s, nil
}

// visitor is a person or a bot. It is small, because there may be a million.
type visitor struct {
	*crowd
	number          int
	address         string
	cookie, ticket  string
	next            time.Time // when to look at the status again
	place           uint64    // in its lane, once the draw is known
	lane            draw.Lane
	placed, bot     bool
	waits           bool // would take a waitlist place
	from, to, party uint8
}

func (c *crowd) visitor(number int, address string, bot bool) *visitor {
	from := rand.IntN(6)
	return &visitor{crowd: c, number: number, address: address, bot: bot, waits: !bot && rand.IntN(4) == 0,
		from: uint8(from), to: uint8(from + 1 + rand.IntN(6-from)), party: uint8(1 + rand.IntN(4))}
}

func (v *visitor) fits(s status) bool {
	return s.FreeBerths >= int(v.party)
}

// arrivers is how many visitors can be joining at the same moment.
const arrivers = 256

func (c *crowd) visit(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, c.patience)
	defer cancel()
	defer c.http.CloseIdleConnections()

	c.busy.Add(1) // until everyone has arrived
	var arriving sync.WaitGroup
	arrivals := make(chan *visitor, arrivers)
	for range arrivers {
		arriving.Go(func() {
			for v := range arrivals {
				v.finish(ctx, v.arrive)
			}
		})
	}
	arriving.Go(func() {
		defer close(arrivals)
		for i := range c.people {
			if pause(ctx, time.Until(c.start.Add(time.Duration(float64(c.over)*float64(i)/float64(c.people))))) != nil {
				return
			}
			c.busy.Add(1)
			arrivals <- c.visitor(i, fmt.Sprintf("10.%d.%d.%d", i>>16, i>>8&255, i&255), false)
		}
	})
	// Bots start at the first moment and open accounts as fast as the limits
	// let them, until booking opens.
	var left atomic.Int64
	left.Store(int64(c.bots))
	for i := range min(2*c.botAddresses, c.bots) {
		arriving.Go(func() {
			address := fmt.Sprintf("192.168.%d.%d", i%c.botAddresses>>8, i%c.botAddresses&255)
			for time.Now().Before(c.opens) && left.Add(-1) >= 0 {
				c.busy.Add(1)
				v := c.visitor(i, address, true)
				v.finish(ctx, v.arrive)
			}
		})
	}
	go func() { arriving.Wait(); c.busy.Add(-1) }()
	c.wait(ctx)
}

// finish runs one part of a visit, and counts how the visit ended if it did.
func (v *visitor) finish(ctx context.Context, part func(context.Context) (string, error)) {
	defer v.busy.Add(-1)
	end, err := part(ctx)
	if err == nil && end == "" {
		return // now waiting
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err != nil {
		if end = "ran out of time"; ctx.Err() == nil {
			end = "failed"
			v.problems[err.Error()]++
		}
	}
	v.count(end)
}

// count needs the lock.
func (v *visitor) count(end string) {
	if v.bot {
		end = "bot: " + end
	}
	v.ends[end]++
}

// wait keeps those who wait, who are only data, and looks at the status for
// each of them as often as the page would.
func (c *crowd) wait(ctx context.Context) {
	var all []*visitor
	keep := func(v *visitor) {
		v.next = time.Now().Add(spread(v.delay(status{}, 0)))
		all = append(all, v)
	}
	tick, report := time.NewTicker(100*time.Millisecond), time.NewTicker(10*time.Second)
	defer tick.Stop()
	defer report.Stop()
	for {
		select {
		case v := <-c.joined:
			keep(v)
			continue
		case <-report.C:
			c.mu.Lock()
			fmt.Printf("%4.0f s  %d waiting, %d requests, %d failed, %d looks at the edge, %d held, %d found no berth\n", time.Since(c.start).Seconds(),
				len(all), c.requests.Load(), c.failed.Load(), c.polls.Load(), len(c.holds), len(c.refusals))
			c.mu.Unlock()
			continue
		case <-tick.C:
		}
		now := time.Now()
		stay := all[:0]
		for _, v := range all {
			if now.Before(v.next) || !v.decide(ctx, now) {
				stay = append(stay, v)
			}
		}
		clear(all[len(stay):])
		all = stay
		// busy is read first: a visitor is in the channel before it is not busy.
		if (len(all) == 0 && c.busy.Load() == 0 && len(c.joined) == 0) || ctx.Err() != nil {
			c.mu.Lock()
			for _, v := range all {
				v.count("still waiting at the end")
			}
			c.mu.Unlock()
			for c.busy.Load() > 0 {
				select {
				case <-c.joined:
				case <-time.After(10 * time.Millisecond):
				}
			}
			return
		}
	}
}

// decide looks at the status and reports whether the visitor stops waiting.
func (v *visitor) decide(ctx context.Context, now time.Time) bool {
	s, err := v.look(ctx)
	if err != nil {
		v.next = now.Add(spread(2500 * time.Millisecond))
		return false
	}
	if len(s.seed) == 0 {
		v.next = now.Add(spread(v.delay(s, 0)))
		return false
	}
	if !v.fits(s) && (s.WaitlistPlaces == 0 || !v.waits) {
		v.mu.Lock()
		v.count("left when the status said full")
		v.mu.Unlock()
		return true
	}
	lane := s.Queue.Lanes
	if !v.placed {
		t, err := draw.Read(v.ticket)
		if err != nil {
			panic(err) // it was read when it was given out
		}
		v.place, v.lane, v.placed = t.Place(s.seed, lane[t.Lane].Drawn), t.Lane, true
	}
	if v.place < lane[v.lane].Line {
		v.busy.Add(1)
		go v.finish(ctx, v.book)
		return true
	}
	ahead := v.place - lane[v.lane].Line
	for _, before := range lane[:v.lane] {
		ahead += before.Drawn + before.Late - before.Line
	}
	v.next = now.Add(spread(v.delay(s, ahead)))
	return false
}

// delay is how long the page would wait before it looks again.
func (v *visitor) delay(s status, ahead uint64) time.Duration {
	switch untilOpen := time.Until(v.opens); {
	case untilOpen > 0 && v.bot:
		return min(20*time.Second, untilOpen)
	case untilOpen > 0:
		return min(20*time.Second, untilOpen+rand.N(3*time.Second))
	case v.bot:
		return 500 * time.Millisecond
	case s.Queue.PerSecond == 0:
		return 2500 * time.Millisecond
	case time.Duration(ahead)*time.Second < 3*time.Second*time.Duration(s.Queue.PerSecond):
		return time.Second*time.Duration(ahead)/time.Duration(s.Queue.PerSecond) + 300*time.Millisecond + rand.N(300*time.Millisecond)
	default:
		return min(max(100*time.Millisecond*time.Duration(ahead)/time.Duration(s.Queue.PerSecond), 2500*time.Millisecond), 30*time.Second)
	}
}

func spread(d time.Duration) time.Duration {
	return time.Duration(float64(d) * (0.75 + rand.Float64()/2))
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func between(low, high time.Duration) time.Duration { return low + rand.N(high-low) }

// refusal is an answer that says no, such as no_berths or rate_limited.
type refusal struct {
	status int
	Code   string `json:"code"`
}

func (r refusal) Error() string { return fmt.Sprintf("%d %s", r.status, r.Code) }

func refusedWith(err error, code string) bool {
	var r refusal
	return errors.As(err, &r) && r.Code == code
}

// call makes one request. When told to slow down, or when our server fails, it
// waits and tries again, as the page does. Every failure is counted.
func (v *visitor) call(ctx context.Context, method, url string, body, into any, key string, ticket ...string) (time.Duration, error) {
	at := strings.Join(ticket, "")
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	for {
		req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(raw))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", v.address) // as a CDN would
		if at != "" {
			req.Header.Set("Queue-Ticket", at)
		}
		if v.cookie != "" && strings.HasPrefix(url, v.server) {
			req.Header.Set("Cookie", v.cookie)
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		sent := time.Now()
		v.requests.Add(1)
		res, err := v.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			if again, err := v.trouble(ctx, url, "no answer: "+innermost(err).Error()); !again {
				return 0, err
			}
			continue
		}
		answer, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		took := time.Since(sent)
		switch {
		case err != nil:
			if again, err := v.trouble(ctx, url, "answer cut short"); !again {
				return took, err
			}
			continue
		case res.StatusCode == http.StatusTooManyRequests:
			no := refusal{status: res.StatusCode}
			_ = json.Unmarshal(answer, &no)
			if no.Code != "rate_limited" {
				return took, no
			}
			if err := pause(ctx, between(time.Second, 3*time.Second)); err != nil {
				return took, err
			}
			continue
		case res.StatusCode >= 400:
			no := refusal{status: res.StatusCode}
			_ = json.Unmarshal(answer, &no)
			if res.StatusCode < 500 {
				return took, no
			}
			if again, err := v.trouble(ctx, url, no.Error()); !again {
				return took, err
			}
			continue
		}
		for _, c := range res.Cookies() {
			if c.Name == "__Host-session" {
				v.cookie = c.Name + "=" + c.Value
			}
		}
		if into == nil || len(answer) == 0 {
			return took, nil
		}
		return took, json.Unmarshal(answer, into)
	}
}

// trouble counts a failed request and waits before the next try. A payment is
// never sent twice, because we could not tell which one was accepted.
func (v *visitor) trouble(ctx context.Context, url, what string) (again bool, err error) {
	v.failed.Add(1)
	v.mu.Lock()
	v.problems[what]++
	v.mu.Unlock()
	if strings.HasPrefix(url, v.bank) {
		return false, errors.New(what)
	}
	if err := pause(ctx, between(2*time.Second, 4*time.Second)); err != nil {
		return false, err
	}
	return true, nil
}

// innermost drops the parts of a network error that name the client's address,
// so that equal failures are counted together.
func innermost(err error) error {
	for errors.Unwrap(err) != nil {
		err = errors.Unwrap(err)
	}
	return err
}

// arrive looks at the status, opens an account and joins the queue.
func (v *visitor) arrive(ctx context.Context) (string, error) {
	s, err := v.look(ctx)
	if err != nil {
		return "", err
	}
	if !time.Now().Before(v.opens) && !v.fits(s) && (s.WaitlistPlaces == 0 || !v.waits) {
		return "did not join, the status said full", nil
	}
	var account struct {
		User string `json:"user_id"`
	}
	opened, err := v.call(ctx, "POST", v.server+"/auth/guest", map[string]string{"display_name": "Simulated"}, &account, "")
	if err != nil {
		return "", err
	}
	proof := admission.Solve(v.run.String()+"."+account.User, s.ProofBits)
	var at struct {
		State  string `json:"state"`
		Ticket string `json:"ticket"`
	}
	took, err := v.call(ctx, "POST", v.server+"/api/runs/"+v.run.String()+"/queue", map[string]string{"proof": proof}, &at, "")
	if err != nil {
		return "", err
	}
	if _, err := draw.Read(at.Ticket); err != nil {
		return "", err
	}
	v.ticket = at.Ticket
	v.mu.Lock()
	v.joins = append(v.joins, opened+took)
	v.tickets++
	if v.bot {
		v.botTickets++
	}
	if at.State == "waiting" {
		v.early++
	}
	v.mu.Unlock()
	select {
	case v.joined <- v:
		return "", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// book takes the turn, from the one-time code to a ticket or a no.
func (v *visitor) book(ctx context.Context) (string, error) {
	run := v.server + "/api/runs/" + v.run.String()
	var at struct {
		State     string    `json:"state"`
		BooksFrom time.Time `json:"books_from"`
	}
	for at.State != "admitted" {
		if at.State != "" {
			if err := pause(ctx, spread(2500*time.Millisecond)); err != nil {
				return "", err
			}
		}
		if _, err := v.call(ctx, "GET", run+"/queue", nil, &at, "", v.ticket); err != nil {
			return "", err
		}
		if at.State != "queued" && at.State != "admitted" {
			return "", errors.New("the server says " + at.State + " when a turn was due")
		}
	}
	for checked := false; !checked; {
		var code struct {
			Code string `json:"code"`
		}
		if _, err := v.call(ctx, "POST", run+"/otp", nil, &code, ""); err != nil {
			return "", err
		}
		_, err := v.call(ctx, "POST", run+"/otp/verify", code, nil, "")
		if err != nil && !refusedWith(err, "code_expired") { // used, but the reply was lost
			return "", err
		}
		checked = err == nil
	}
	// People read the page, then press the button a moment after it works.
	if !v.bot {
		if err := pause(ctx, between(time.Second, 5*time.Second)); err != nil {
			return "", err
		}
	}
	if soon := time.Until(at.BooksFrom); soon > 0 {
		if !v.bot {
			soon += between(200*time.Millisecond, 1500*time.Millisecond)
		}
		if err := pause(ctx, soon); err != nil {
			return "", err
		}
	}
	return v.choose(ctx, run)
}

func (v *visitor) choose(ctx context.Context, run string) (string, error) {
	ask := map[string]any{"from": v.from, "to": v.to}
	var party []booking.Passenger
	for range v.party {
		party = append(party, booking.Passenger{Name: "Simulated", Age: 30, Gender: "X"})
	}
	ask["passengers"] = party

	var b struct {
		ID     uuid.UUID      `json:"id"`
		Status booking.Status `json:"status"`
	}
	took, err := v.call(ctx, "POST", run+"/bookings", ask, &b, uuid.NewString())
	switch {
	case err == nil:
		v.mu.Lock()
		v.holds = append(v.holds, took)
		if v.bot {
			v.botsHeld++
		} else {
			v.peopleHeld++
		}
		v.mu.Unlock()
	case refusedWith(err, "no_berths"), refusedWith(err, "fragmented"):
		v.mu.Lock()
		v.refusals = append(v.refusals, took)
		if v.soldOut.IsZero() {
			v.soldOut = time.Now()
		}
		v.mu.Unlock()
		if !v.waits {
			return "no berth", nil
		}
		if _, err := v.call(ctx, "POST", run+"/waitlist", ask, &b, uuid.NewString()); err != nil {
			var no refusal
			if errors.As(err, &no) && no.status < 500 {
				return no.Code, nil
			}
			return "", err
		}
	case refusedWith(err, "hold_limit"):
		return "too many bookings from this address", nil
	default:
		return "", err
	}
	return v.pay(ctx, b.ID)
}

func (v *visitor) pay(ctx context.Context, id uuid.UUID) (string, error) {
	if !v.bot {
		if rand.IntN(10) == 0 {
			return "never paid", nil
		}
		if err := pause(ctx, between(3*time.Second, 15*time.Second)); err != nil {
			return "", err
		}
	}
	mine := v.server + "/api/bookings/" + id.String()
	var checkout cashier.Checkout
	if _, err := v.call(ctx, "POST", mine+"/payment", map[string]string{"terms_version": booking.TermsVersion}, &checkout, ""); err != nil {
		return "", err
	}
	var receipt fakepay.Receipt
	if _, err := v.call(ctx, "POST", v.bank+"/pay", map[string]any{"key_id": checkout.KeyID, "order_id": checkout.OrderID, "succeed": true}, &receipt, ""); err != nil {
		return "", err
	}
	v.mu.Lock()
	v.paid[receipt.PaymentID] = time.Now()
	v.mu.Unlock()
	if rand.IntN(2) == 0 {
		return "paid, then closed the page", nil // only the webhook tells the server
	}
	var b struct {
		Status string `json:"status"`
	}
	if _, err := v.call(ctx, "POST", mine+"/payment/check", receipt, &b, ""); err != nil {
		return "", err
	}
	for b.Status == string(booking.Held) || b.Status == string(booking.Offered) {
		if err := pause(ctx, 2500*time.Millisecond); err != nil {
			return "", err
		}
		if _, err := v.call(ctx, "GET", mine, nil, &b, ""); err != nil {
			return "", err
		}
	}
	return "paid, " + b.Status, nil
}
