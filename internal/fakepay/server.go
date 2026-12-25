// Package fakepay is a pretend payment provider. It copies the Razorpay
// endpoints we use, can misbehave on request, and keeps its own ledger, which
// tests compare with ours.
package fakepay

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"log/slog"
	mathrand "math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/razorpay"
)

// KeyID is the public half of the API key. The secret is configured.
const KeyID = "fakepay_test"

//go:embed checkout.js
var checkoutScript []byte

type Config struct {
	KeySecret     string
	WebhookSecret string
	WebhookURL    string
	RefundDelay   time.Duration // from pending to processed

	// UniqueReceipts refuses a second order with the same receipt. Razorpay
	// documents this, but its Test Mode does not do it.
	UniqueReceipts bool
}

// Faults are chances from 0 to 1, except DelayWebhooksMs: each webhook waits a
// random time up to that, which also changes their order.
type Faults struct {
	LoseWebhooks      float64 `json:"lose_webhooks"`
	DuplicateWebhooks float64 `json:"duplicate_webhooks"`
	DelayWebhooksMs   int     `json:"delay_webhooks_ms"`
	LoseReplies       float64 `json:"lose_replies"` // the work is done, but the caller gets a 502
	WrongAmounts      float64 `json:"wrong_amounts"`
	FailRefunds       float64 `json:"fail_refunds"`
}

type Server struct {
	cfg    Config
	mux    *http.ServeMux
	client http.Client
	stop   context.Context
	cancel context.CancelFunc
	work   sync.WaitGroup

	mu       sync.Mutex
	faults   Faults
	byOrder  map[string]Faults // replaces faults for one order
	orders   []*razorpay.Order
	payments []*razorpay.Payment
	refunds  []*razorpay.Refund
	byKey    map[string]*razorpay.Refund
}

func New(cfg Config) *Server {
	s := &Server{cfg: cfg, mux: http.NewServeMux(), client: http.Client{Timeout: 5 * time.Second}, byKey: map[string]*razorpay.Refund{}, byOrder: map[string]Faults{}}
	s.stop, s.cancel = context.WithCancel(context.Background())
	s.mux.HandleFunc("POST /v1/orders", s.private(s.createOrder))
	s.mux.HandleFunc("GET /v1/orders", s.private(s.findOrders))
	s.mux.HandleFunc("GET /v1/orders/{id}/payments", s.private(s.orderPayments))
	s.mux.HandleFunc("GET /v1/payments", s.private(s.listPayments))
	s.mux.HandleFunc("GET /v1/refunds", s.private(s.listRefunds))
	s.mux.HandleFunc("POST /v1/payments/{id}/refund", s.private(s.createRefund))
	s.mux.HandleFunc("GET /v1/payments/{id}/refunds", s.private(s.paymentRefunds))
	s.mux.HandleFunc("PUT /control/faults", s.private(s.putFaults))
	s.mux.HandleFunc("PUT /control/orders/{id}/faults", s.private(s.putFaults))
	s.mux.HandleFunc("GET /checkout.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(checkoutScript)
	})
	// A browser on another origin pays here, as with the real Checkout.
	s.mux.HandleFunc("OPTIONS /pay", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.WriteHeader(http.StatusNoContent)
	})
	s.mux.HandleFunc("POST /pay", s.pay)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	s.mux.ServeHTTP(w, r)
}

// Close drops webhooks and refunds still under way and waits for them to stop.
func (s *Server) Close() { s.cancel(); s.work.Wait() }

func (s *Server) SetFaults(f Faults) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = f
}

// faultsFor finds the faults for one order. The caller holds the lock.
func (s *Server) faultsFor(orderID string) Faults {
	if f, ok := s.byOrder[orderID]; ok {
		return f
	}
	return s.faults
}

// Ledger copies every payment and refund this provider made.
func (s *Server) Ledger() ([]razorpay.Payment, []razorpay.Refund) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return values(s.payments), values(s.refunds)
}

func values[T any](in []*T) []T {
	out := make([]T, len(in))
	for i, v := range in {
		out[i] = *v
	}
	return out
}

func happens(chance float64) bool { return mathrand.Float64() < chance }

func newID(prefix string) string { return prefix + "_" + rand.Text()[:14] }

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func refuse(w http.ResponseWriter, status int, description string) {
	answer(w, status, map[string]any{"error": map[string]string{"code": "BAD_REQUEST_ERROR", "description": description}})
}

// reply sends the result of work already done, or loses it.
func (s *Server) reply(w http.ResponseWriter, body any, lose bool) {
	if lose {
		answer(w, http.StatusBadGateway, map[string]any{"error": map[string]string{"code": "GATEWAY_ERROR", "description": "simulated lost reply"}})
		return
	}
	answer(w, http.StatusOK, body)
}

func (s *Server) private(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, secret, _ := r.BasicAuth()
		if id != KeyID || subtle.ConstantTimeCompare([]byte(secret), []byte(s.cfg.KeySecret)) != 1 {
			refuse(w, http.StatusUnauthorized, "Authentication failed")
			return
		}
		next(w, r)
	}
}

func (s *Server) createOrder(w http.ResponseWriter, r *http.Request) {
	var o razorpay.Order
	if err := json.NewDecoder(r.Body).Decode(&o); err != nil || o.Amount < 100 || o.Currency == "" || len(o.Receipt) > 40 {
		refuse(w, http.StatusBadRequest, "The order is not valid")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.UniqueReceipts && o.Receipt != "" && slices.ContainsFunc(s.orders, func(x *razorpay.Order) bool { return x.Receipt == o.Receipt }) {
		refuse(w, http.StatusBadRequest, "Duplicate request. This request has already been processed.")
		return
	}
	o.ID, o.Status = newID("order"), "created"
	s.orders = append(s.orders, &o)
	s.reply(w, o, happens(s.faults.LoseReplies))
}

func (s *Server) findOrders(w http.ResponseWriter, r *http.Request) {
	receipt := r.URL.Query().Get("receipt")
	list(s, w, r, &s.orders, func(o *razorpay.Order) bool { return receipt == "" || o.Receipt == receipt })
}

func (s *Server) orderPayments(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	known := slices.ContainsFunc(s.orders, func(o *razorpay.Order) bool { return o.ID == id })
	s.mu.Unlock()
	if !known {
		refuse(w, http.StatusBadRequest, "The id provided does not exist")
		return
	}
	list(s, w, r, &s.payments, func(p *razorpay.Payment) bool { return p.OrderID == id })
}

func (s *Server) listPayments(w http.ResponseWriter, r *http.Request) {
	list(s, w, r, &s.payments, func(p *razorpay.Payment) bool { return inWindow(r, p.CreatedAt) })
}

func (s *Server) listRefunds(w http.ResponseWriter, r *http.Request) {
	list(s, w, r, &s.refunds, func(x *razorpay.Refund) bool { return inWindow(r, x.CreatedAt) })
}

func (s *Server) paymentRefunds(w http.ResponseWriter, r *http.Request) {
	list(s, w, r, &s.refunds, func(x *razorpay.Refund) bool { return x.PaymentID == r.PathValue("id") })
}

func inWindow(r *http.Request, at int64) bool {
	from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	to, err := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
	return at >= from && (err != nil || at <= to)
}

// list answers with one page, newest first, 10 items unless asked otherwise.
func list[T any](s *Server, w http.ResponseWriter, r *http.Request, all *[]*T, match func(*T) bool) {
	count, skip := 10, 0
	if n, err := strconv.Atoi(r.URL.Query().Get("count")); err == nil {
		count = min(max(n, 1), 100)
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("skip")); err == nil {
		skip = max(n, 0)
	}
	s.mu.Lock()
	items := []T{}
	for _, x := range slices.Backward(*all) {
		if !match(x) {
			continue
		}
		if skip > 0 {
			skip--
			continue
		}
		if items = append(items, *x); len(items) == count {
			break
		}
	}
	s.mu.Unlock()
	answer(w, http.StatusOK, map[string]any{"entity": "collection", "count": len(items), "items": items})
}

// Receipt is what Checkout gives the browser after a successful payment.
type Receipt struct {
	PaymentID string `json:"razorpay_payment_id"`
	OrderID   string `json:"razorpay_order_id"`
	Signature string `json:"razorpay_signature"`
}

func (s *Server) pay(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	var body struct {
		KeyID   string `json:"key_id"`
		OrderID string `json:"order_id"`
		Succeed bool   `json:"succeed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.KeyID != KeyID {
		refuse(w, http.StatusBadRequest, "The payment is not valid")
		return
	}
	receipt, problem := s.Pay(body.OrderID, body.Succeed)
	if problem != "" {
		refuse(w, http.StatusBadRequest, problem)
		return
	}
	answer(w, http.StatusOK, receipt)
}

// Pay does what a person does in Checkout. It returns a problem to show, if any.
func (s *Server) Pay(orderID string, succeed bool) (Receipt, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.orders, func(o *razorpay.Order) bool { return o.ID == orderID })
	if i < 0 {
		return Receipt{}, "This order does not exist."
	}
	o := s.orders[i]
	if o.Status == "paid" {
		return Receipt{}, "This order is already paid."
	}
	p := &razorpay.Payment{ID: newID("pay"), OrderID: o.ID, Amount: o.Amount, Currency: o.Currency, Status: "failed", CreatedAt: time.Now().Unix()}
	s.payments = append(s.payments, p)
	if !succeed {
		o.Status = "attempted"
		s.notify("payment.failed", p, nil)
		return Receipt{}, "The bank declined this simulated payment."
	}
	if happens(s.faultsFor(orderID).WrongAmounts) {
		p.Amount -= 100
	}
	o.Status, p.Status = "paid", "captured"
	s.notify("payment.captured", p, nil)
	return Receipt{PaymentID: p.ID, OrderID: o.ID, Signature: razorpay.Sign([]byte(o.ID+"|"+p.ID), s.cfg.KeySecret)}, ""
}

func (s *Server) createRefund(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Amount  int64  `json:"amount"`
		Receipt string `json:"receipt"`
	}
	key := r.Header.Get("X-Refund-Idempotency")
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Amount < 100 || (key != "" && len(key) < 10) {
		refuse(w, http.StatusBadRequest, "The refund is not valid")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.payments, func(p *razorpay.Payment) bool { return p.ID == r.PathValue("id") })
	if i < 0 || !s.payments[i].Captured() {
		refuse(w, http.StatusBadRequest, "The payment status should be captured for action to be taken.")
		return
	}
	p := s.payments[i]
	lose := happens(s.faultsFor(p.OrderID).LoseReplies)
	if first := s.byKey[key]; key != "" && first != nil {
		s.reply(w, *first, lose)
		return
	}
	if p.AmountRefunded+body.Amount > p.Amount {
		refuse(w, http.StatusBadRequest, "The refund amount provided is greater than amount captured.")
		return
	}
	fails := happens(s.faultsFor(p.OrderID).FailRefunds)
	if fails && happens(0.5) {
		refuse(w, http.StatusBadRequest, "Simulated refusal of this refund.")
		return
	}
	refund := &razorpay.Refund{ID: newID("rfnd"), PaymentID: p.ID, Amount: body.Amount, Status: "pending", Receipt: body.Receipt, CreatedAt: time.Now().Unix()}
	s.refunds = append(s.refunds, refund)
	s.byKey[key] = refund
	s.returned(p, body.Amount)
	s.after(s.cfg.RefundDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if fails {
			refund.Status = "failed"
			s.returned(p, -refund.Amount)
			s.notify("refund.failed", p, refund)
			return
		}
		refund.Status = "processed"
		s.notify("refund.processed", p, refund)
	})
	s.reply(w, *refund, lose)
}

func (s *Server) returned(p *razorpay.Payment, amount int64) {
	p.AmountRefunded += amount
	p.Status = "captured"
	if p.AmountRefunded == p.Amount {
		p.Status = "refunded"
	}
}

func (s *Server) putFaults(w http.ResponseWriter, r *http.Request) {
	var f Faults
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&f); err != nil {
		refuse(w, http.StatusBadRequest, "The faults are not valid")
		return
	}
	if id := r.PathValue("id"); id != "" {
		s.mu.Lock()
		s.byOrder[id] = f
		s.mu.Unlock()
	} else {
		s.SetFaults(f)
	}
	answer(w, http.StatusOK, f)
}

func (s *Server) after(d time.Duration, fn func()) {
	s.work.Go(func() {
		select {
		case <-s.stop.Done():
		case <-time.After(d):
			fn()
		}
	})
}

// notify queues a webhook. The caller holds the lock.
func (s *Server) notify(event string, p *razorpay.Payment, r *razorpay.Refund) {
	faults := s.faultsFor(p.OrderID)
	if s.cfg.WebhookURL == "" || happens(faults.LoseWebhooks) {
		return
	}
	payload := map[string]any{"payment": map[string]any{"entity": *p}}
	if r != nil {
		payload["refund"] = map[string]any{"entity": *r}
	}
	body, err := json.Marshal(map[string]any{"entity": "event", "event": event, "payload": payload, "created_at": time.Now().Unix()})
	if err != nil {
		slog.Error("encode webhook", "error", err)
		return
	}
	copies := 1
	if happens(faults.DuplicateWebhooks) {
		copies = 2
	}
	id := newID("evt")
	for range copies {
		wait := time.Duration(0)
		if ms := faults.DelayWebhooksMs; ms > 0 {
			wait = time.Duration(mathrand.IntN(ms)) * time.Millisecond
		}
		s.after(wait, func() { s.deliver(id, body) })
	}
}

// deliver sends a webhook, again and again with longer waits if it is refused.
func (s *Server) deliver(id string, body []byte) {
	for wait := time.Second; wait < 5*time.Minute; wait *= 2 {
		req, err := http.NewRequestWithContext(s.stop, http.MethodPost, s.cfg.WebhookURL, bytes.NewReader(body))
		if err != nil {
			slog.Error("make webhook", "error", err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Razorpay-Event-Id", id)
		req.Header.Set("X-Razorpay-Signature", razorpay.Sign(body, s.cfg.WebhookSecret))
		if res, err := s.client.Do(req); err == nil {
			_ = res.Body.Close()
			if res.StatusCode/100 == 2 {
				return
			}
		}
		select {
		case <-s.stop.Done():
			return
		case <-time.After(wait):
		}
	}
}
