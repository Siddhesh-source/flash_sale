// Package razorpay is a small client for the parts of the Razorpay API we use.
// cmd/fakepay speaks the same protocol, so one client serves both.
package razorpay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config describes one provider.
type Config struct {
	Name           string // "razorpay" or "fakepay"
	URL            string // without a trailing slash
	KeyID          string
	KeySecret      string
	WebhookSecrets []string // the current one, then the previous one during a change
	CheckoutScript string   // the script a browser loads to pay
}

type Client struct {
	Config
	http *http.Client
}

// New refuses live keys: this project must never touch real money.
func New(cfg Config) (*Client, error) {
	if cfg.Name == "razorpay" && !strings.HasPrefix(cfg.KeyID, "rzp_test_") {
		return nil, errors.New("only Razorpay test keys (rzp_test_...) are allowed")
	}
	if cfg.KeyID == "" || cfg.KeySecret == "" {
		return nil, fmt.Errorf("%s needs a key ID and secret", cfg.Name)
	}
	return &Client{Config: cfg, http: &http.Client{Timeout: 5 * time.Second}}, nil
}

// Payment is one attempt to pay an order.
type Payment struct {
	ID             string `json:"id"`
	OrderID        string `json:"order_id"`
	Amount         int64  `json:"amount"`
	Currency       string `json:"currency"`
	Status         string `json:"status"` // created, authorized, captured, refunded or failed
	AmountRefunded int64  `json:"amount_refunded"`
	CreatedAt      int64  `json:"created_at"`
}

// Captured reports whether the money reached us, even if it was returned since.
func (p Payment) Captured() bool { return p.Status == "captured" || p.Status == "refunded" }

type Refund struct {
	ID        string `json:"id"`
	PaymentID string `json:"payment_id"`
	Amount    int64  `json:"amount"`
	Status    string `json:"status"` // pending, processed or failed
	Receipt   string `json:"receipt"`
	CreatedAt int64  `json:"created_at"`
}

type Order struct {
	ID       string `json:"id"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Receipt  string `json:"receipt"`
	Status   string `json:"status"`
}

// Error is an answer from the provider that is not a success.
type Error struct {
	Status      int
	Code        string `json:"code"`
	Description string `json:"description"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("provider answered %d %s: %s", e.Status, e.Code, e.Description)
}

// Refused reports whether the provider definitely did not do what we asked.
// After a timeout, a 5xx, or a conflict we cannot know.
func Refused(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusBadRequest
}

// CreateOrder makes an order. If an earlier reply was lost, a repeat makes a
// second order; the first was never shown to anyone, so nobody can pay it.
// Razorpay's documentation says a repeated receipt is refused instead. Test
// Mode accepted one, but if it is refused, the first order is found and used.
func (c *Client) CreateOrder(ctx context.Context, receipt string, amount int64, currency string) (Order, error) {
	var o Order
	err := c.do(ctx, http.MethodPost, "/v1/orders", nil, map[string]any{"amount": amount, "currency": currency, "receipt": receipt}, &o)
	if !Refused(err) {
		return o, err
	}
	var found struct {
		Items []Order `json:"items"`
	}
	if lookup := c.do(ctx, http.MethodGet, "/v1/orders?"+url.Values{"receipt": {receipt}}.Encode(), nil, nil, &found); lookup != nil {
		return Order{}, errors.Join(err, lookup)
	}
	for _, o := range found.Items {
		if o.Receipt == receipt && o.Amount == amount && o.Currency == currency {
			return o, nil
		}
	}
	return Order{}, err
}

// OrderPayments lists the attempts to pay one order.
func (c *Client) OrderPayments(ctx context.Context, orderID string) ([]Payment, error) {
	var list struct {
		Items []Payment `json:"items"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/orders/"+url.PathEscape(orderID)+"/payments", nil, nil, &list)
	return list.Items, err
}

// CreateRefund returns money. Repeating a call with the same key makes no
// second refund.
func (c *Client) CreateRefund(ctx context.Context, paymentID string, amount int64, key string) (Refund, error) {
	var r Refund
	err := c.do(ctx, http.MethodPost, "/v1/payments/"+url.PathEscape(paymentID)+"/refund",
		http.Header{"X-Refund-Idempotency": {key}}, map[string]any{"amount": amount, "receipt": key}, &r)
	return r, err
}

// PaymentRefunds lists every refund of one payment.
func (c *Client) PaymentRefunds(ctx context.Context, paymentID string) ([]Refund, error) {
	return pages[Refund](ctx, c, "/v1/payments/"+url.PathEscape(paymentID)+"/refunds", url.Values{})
}

// Payments lists every payment created in a time window.
func (c *Client) Payments(ctx context.Context, from, to time.Time) ([]Payment, error) {
	return pages[Payment](ctx, c, "/v1/payments", window(from, to))
}

// Refunds lists every refund created in a time window.
func (c *Client) Refunds(ctx context.Context, from, to time.Time) ([]Refund, error) {
	return pages[Refund](ctx, c, "/v1/refunds", window(from, to))
}

func window(from, to time.Time) url.Values {
	return url.Values{"from": {strconv.FormatInt(from.Unix(), 10)}, "to": {strconv.FormatInt(to.Unix(), 10)}}
}

func pages[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	const size = 100 // the most the provider allows
	var all []T
	query.Set("count", strconv.Itoa(size))
	for {
		query.Set("skip", strconv.Itoa(len(all)))
		var page struct {
			Items []T `json:"items"`
		}
		if err := c.do(ctx, http.MethodGet, path+"?"+query.Encode(), nil, nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if len(page.Items) < size {
			return all, nil
		}
	}
}

func (c *Client) do(ctx context.Context, method, path string, header http.Header, body, into any) error {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, payload)
	if err != nil {
		return err
	}
	if header != nil {
		req.Header = header.Clone()
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(c.KeyID, c.KeySecret)
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("call %s: %w", c.Name, err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read %s answer: %w", c.Name, err)
	}
	if res.StatusCode/100 != 2 {
		var wrapped struct {
			Error Error `json:"error"`
		}
		_ = json.Unmarshal(raw, &wrapped) // a proxy may answer without JSON
		wrapped.Error.Status = res.StatusCode
		return &wrapped.Error
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("decode %s answer: %w", c.Name, err)
	}
	return nil
}

// Sign is the signature the provider puts on webhooks and Checkout replies.
func Sign(message []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(message)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhook checks the signature over the exact bytes received.
func (c *Client) VerifyWebhook(body []byte, signature string) bool {
	for _, secret := range c.WebhookSecrets {
		if secret != "" && hmac.Equal([]byte(Sign(body, secret)), []byte(signature)) {
			return true
		}
	}
	return false
}

// VerifyCheckout checks what Checkout handed to the browser after paying.
func (c *Client) VerifyCheckout(orderID, paymentID, signature string) bool {
	return hmac.Equal([]byte(Sign([]byte(orderID+"|"+paymentID), c.KeySecret)), []byte(signature))
}
