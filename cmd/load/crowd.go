package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Siddhesh-source/flash-sale/internal/admission"
	"github.com/Siddhesh-source/flash-sale/internal/booking"
	"github.com/Siddhesh-source/flash-sale/internal/cashier"
	"github.com/Siddhesh-source/flash-sale/internal/fakepay"
	"github.com/google/uuid"
)

// crowd is everyone who tries to book on one run, and what they saw.
type crowd struct {
	options
	run          uuid.UUID
	start, opens time.Time

	requests, failed atomic.Int64

	mu                   sync.Mutex
	holds, refusals      []time.Duration
	looks                []time.Duration
	ends                 map[string]int
	problems             map[string]int
	paid                 map[string]time.Time // when the provider said yes, by payment ID
	peopleHeld, botsHeld int
	botAccounts          int
	soldOut              time.Time
}

func newCrowd(o options, run uuid.UUID, start, opens time.Time) *crowd {
	return &crowd{options: o, run: run, start: start, opens: opens,
		ends: map[string]int{}, problems: map[string]int{}, paid: map[string]time.Time{}}
}

func (c *crowd) visit(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, c.patience)
	defer cancel()
	var all sync.WaitGroup
	enter := func(v *visitor, arrives time.Time) {
		all.Go(func() {
			defer v.http.CloseIdleConnections()
			end, err := "ran out of time", pause(ctx, time.Until(arrives))
			if err == nil {
				end, err = v.book(ctx)
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if err != nil {
				if end = "ran out of time"; ctx.Err() == nil {
					end = "failed"
					c.problems[err.Error()]++
				}
			}
			if v.bot {
				end = "bot: " + end
			}
			c.ends[end]++
		})
	}
	for i := range c.people {
		address := net.IPv4(127, byte(16+i>>16), byte(i>>8), byte(i))
		enter(c.visitor(address, false), c.start.Add(time.Duration(float64(c.over)*float64(i)/float64(c.people))))
	}
	for i := range c.bots { // all there from the first moment
		enter(c.visitor(net.IPv4(127, 8, 0, byte(1+i%c.botAddresses)), true), c.start)
	}
	done := make(chan struct{})
	go func() { all.Wait(); close(done) }()
	for tick := time.NewTicker(10 * time.Second); ; {
		select {
		case <-done:
			tick.Stop()
			return
		case <-tick.C:
			c.mu.Lock()
			fmt.Printf("%4.0f s  %d requests, %d failed, %d held, %d found no berth\n",
				time.Since(c.start).Seconds(), c.requests.Load(), c.failed.Load(), len(c.holds), len(c.refusals))
			c.mu.Unlock()
		}
	}
}

type visitor struct {
	*crowd
	bot   bool
	http  *http.Client
	token string
}

func (c *crowd) visitor(address net.IP, bot bool) *visitor {
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: address}, Timeout: 10 * time.Second}
	return &visitor{crowd: c, bot: bot, http: &http.Client{Timeout: 15 * time.Second,
		Transport: &http.Transport{DialContext: dialer.DialContext, MaxIdleConnsPerHost: 1, IdleConnTimeout: 30 * time.Second}}}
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
func (v *visitor) call(ctx context.Context, method, url string, body, into any, key string) (time.Duration, error) {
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
		if v.token != "" {
			req.Header.Set("Authorization", "Bearer "+v.token)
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

type place struct {
	State     string `json:"state"`
	Challenge *struct {
		Text string `json:"text"`
		Bits int    `json:"bits"`
	} `json:"challenge"`
}

// book is one visit from arrival to a ticket or a no. It returns how it ended.
func (v *visitor) book(ctx context.Context) (string, error) {
	run := v.server + "/api/runs/" + v.run.String()
	var account struct {
		Token string `json:"token"`
	}
	if _, err := v.call(ctx, "POST", v.server+"/auth/guest", map[string]string{"display_name": "Simulated"}, &account, ""); err != nil {
		return "", err
	}
	v.token = account.Token
	if v.bot {
		v.mu.Lock()
		v.botAccounts++
		v.mu.Unlock()
	}

	var at place
	if _, err := v.call(ctx, "GET", run+"/queue", nil, &at, ""); err != nil {
		return "", err
	}
	if at.Challenge == nil {
		return "", errors.New("the queue gave no challenge")
	}
	proof := admission.Solve(at.Challenge.Text, at.Challenge.Bits)
	if _, err := v.call(ctx, "POST", run+"/queue", map[string]string{"proof": proof}, &at, ""); err != nil {
		return "", err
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
	every, think := 2500*time.Millisecond, between(time.Second, 5*time.Second) // the page asks this often
	if v.bot {
		every, think = 500*time.Millisecond, 0
	}
	for at.State != "admitted" {
		if err := pause(ctx, every); err != nil {
			return "", err
		}
		took, err := v.call(ctx, "GET", run+"/queue", nil, &at, "")
		if err != nil {
			return "", err
		}
		v.mu.Lock()
		v.looks = append(v.looks, took)
		v.mu.Unlock()
	}
	if err := pause(ctx, think); err != nil {
		return "", err
	}
	return v.choose(ctx, run)
}

func (v *visitor) choose(ctx context.Context, run string) (string, error) {
	from := rand.IntN(6)
	ask := map[string]any{"from": from, "to": from + 1 + rand.IntN(6-from)}
	var party []booking.Passenger
	for range 1 + rand.IntN(4) {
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
		if v.bot || rand.IntN(4) > 0 {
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
		return "too many holds from this address", nil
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
