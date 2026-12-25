package railapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/admission"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/identity"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (a *API) readiness(w http.ResponseWriter, r *http.Request) error {
	if err := a.ready(r.Context()); err != nil {
		return newProblem(http.StatusServiceUnavailable, "not_ready", "The database is not reachable.")
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type accountResponse struct {
	Token        string    `json:"token"`
	UserID       uuid.UUID `json:"user_id"`
	DisplayName  string    `json:"display_name"`
	RecoveryCode string    `json:"recovery_code"`
}

func (a *API) writeAccount(w http.ResponseWriter, status int, u identity.User) error {
	token, err := a.sessions.ForUser(u)
	if err != nil {
		return err
	}
	return writeJSON(w, status, accountResponse{Token: token, UserID: u.ID, DisplayName: u.DisplayName, RecoveryCode: u.RecoveryCode})
}

func (a *API) createGuest(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		DisplayName string `json:"display_name"`
		AccountType string `json:"account_type"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	if body.AccountType == "" {
		body.AccountType = "person"
	}
	u, err := a.users.New(body.DisplayName, body.AccountType)
	if err != nil {
		return err
	}
	return a.writeAccount(w, http.StatusCreated, u)
}

func (a *API) recoverGuest(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		RecoveryCode string `json:"recovery_code"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	u, err := a.users.Recover(r.Context(), body.RecoveryCode)
	if err != nil {
		return err
	}
	return a.writeAccount(w, http.StatusOK, u)
}

func (a *API) signInOperator(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Password string `json:"password"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	// Hashing first makes the lengths equal, so the comparison leaks neither.
	want, got := sha256.Sum256([]byte(a.cfg.OperatorPassword)), sha256.Sum256([]byte(body.Password))
	if a.cfg.OperatorPassword == "" || subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
		return errUnauthorized
	}
	token, err := a.sessions.ForOperator()
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func (a *API) createRun(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Class          booking.Class `json:"class"`
		Coaches        int           `json:"coaches"`
		OpensInSeconds int           `json:"opens_in_seconds"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	if (body.Class != booking.ThreeAC && body.Class != booking.Sleeper) || body.Coaches < 1 || body.Coaches > 10 ||
		body.OpensInSeconds < 0 || body.OpensInSeconds > 24*60*60 {
		return newProblem(http.StatusBadRequest, "invalid_request", "Use class 3A or SL, 1 to 10 coaches, and an opening within a day.")
	}
	opens := time.Now().Add(time.Duration(body.OpensInSeconds) * time.Second)
	id, err := a.bookings.CreateRun(r.Context(), booking.NewRun{
		OriginDate: opens.Add(32 * time.Hour).In(booking.IST), Class: body.Class, Provider: a.cfg.RunProvider, Coaches: body.Coaches,
		OpensAt: opens, ChartAt: opens.Add(24 * time.Hour),
	})
	if err != nil {
		return err
	}
	run, err := a.bookings.GetRun(r.Context(), id)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, run)
}

func (a *API) getRun(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	run, err := a.bookings.GetRun(r.Context(), id)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, run)
}

func (a *API) availability(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	from, err1 := strconv.Atoi(r.URL.Query().Get("from"))
	to, err2 := strconv.Atoi(r.URL.Query().Get("to"))
	if err1 != nil || err2 != nil || to > 100 {
		return newProblem(http.StatusBadRequest, "invalid_request", "from and to must be station positions.")
	}
	av, err := a.bookings.Availability(r.Context(), id, from, to)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, av)
}

type queueResponse struct {
	State     waitingroom.State `json:"state"`
	Ahead     uint64            `json:"ahead"`
	BooksFrom *time.Time        `json:"books_from,omitempty"`
	ExpiresAt *time.Time        `json:"expires_at,omitempty"`
	Verified  bool              `json:"verified"`
	Challenge *challenge        `json:"challenge,omitempty"` // when the caller may join
	Ticket    string            `json:"ticket,omitempty"`    // when the caller has just joined
}

type challenge struct {
	Text string `json:"text"`
	Bits int    `json:"bits"`
}

// challengeFor is fixed per user and run, so nothing needs storing and one
// solution cannot be shared between accounts. The page can work it out: neither
// ID can be guessed before the run and the account exist.
func (a *API) challengeFor(run, user uuid.UUID) challenge {
	return challenge{Text: run.String() + "." + user.String(), Bits: a.cfg.ProofBits}
}

func (a *API) writePosition(w http.ResponseWriter, r *http.Request, run uuid.UUID, p waitingroom.Position, ticket string) error {
	body := queueResponse{State: p.State, Ahead: p.Ahead, Verified: p.Verified, Ticket: ticket}
	if p.State == waitingroom.Admitted {
		body.BooksFrom, body.ExpiresAt = &p.BooksFrom, &p.ExpiresAt
	}
	if p.State == waitingroom.Absent || p.State == waitingroom.Lapsed {
		c := a.challengeFor(run, userID(r))
		body.Challenge = &c
	}
	return writeJSON(w, http.StatusOK, body)
}

// queuePosition takes the turn of the ticket in the Queue-Ticket header once it
// is due. A waiting page has no need to ask: the public status tells it when.
func (a *API) queuePosition(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	p, err := a.room.Enter(r.Context(), id, userID(r), r.Header.Get("Queue-Ticket"))
	if err != nil {
		return err
	}
	return a.writePosition(w, r, id, p, "")
}

func (a *API) joinQueue(w http.ResponseWriter, r *http.Request) error {
	run, err := a.bookableRun(r)
	if err != nil {
		return err
	}
	var body struct {
		Proof string `json:"proof"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	c := a.challengeFor(run.ID, userID(r))
	if !admission.ValidProof(c.Text, body.Proof, c.Bits) {
		return errProof
	}
	ticket, err := a.room.Join(r.Context(), run.ID, userID(r), hex.EncodeToString(a.addressHash(r)[:12]), run.OpensAt, run.ClosesAt)
	if err != nil {
		return err
	}
	state := waitingroom.Waiting
	if !time.Now().Before(run.OpensAt) {
		state = waitingroom.Queued // the status says how far ahead the line is
	}
	return a.writePosition(w, r, run.ID, waitingroom.Position{State: state}, ticket)
}

// addressHash stands for the caller's address where it is stored.
func (a *API) addressHash(r *http.Request) []byte {
	h := hmac.New(sha256.New, a.clientKey)
	h.Write([]byte(clientIP(r)))
	return h.Sum(nil)
}

// bookableRun returns the run in the path unless it has closed.
func (a *API) bookableRun(r *http.Request) (booking.Run, error) {
	id, err := pathID(r)
	if err != nil {
		return booking.Run{}, err
	}
	run, err := a.recent.get(r.Context(), id, a.bookings.GetRun)
	if err != nil {
		return booking.Run{}, err
	}
	if run.Status != "scheduled" && run.Status != "open" {
		return booking.Run{}, booking.ErrNotOpen
	}
	return run, nil
}

func (a *API) sendCode(w http.ResponseWriter, r *http.Request) error {
	run, err := a.bookableRun(r)
	if err != nil {
		return err
	}
	// Codes are for people whose turn it is, so waiting costs nothing here too.
	p, err := a.room.Turn(r.Context(), run.ID, userID(r))
	if err != nil {
		return err
	}
	if p.State != waitingroom.Admitted {
		return errNotAdmitted
	}
	code, err := a.room.SendCode(r.Context(), run.ID, userID(r))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, map[string]any{"simulated": true, "code": code})
}

func (a *API) checkCode(w http.ResponseWriter, r *http.Request) error {
	run, err := a.bookableRun(r)
	if err != nil {
		return err
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	if err := a.room.CheckCode(r.Context(), run.ID, userID(r), body.Code, run.ClosesAt); err != nil {
		return err
	}
	s, _ := sessionFrom(r.Context())
	if err := a.users.Save(r.Context(), s); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type bookingResponse struct {
	ID        uuid.UUID      `json:"id"`
	RunID     uuid.UUID      `json:"run_id"`
	From      int            `json:"from"`
	To        int            `json:"to"`
	Status    booking.Status `json:"status"`
	Berths    []string       `json:"berths"`
	Seating   string         `json:"seating,omitempty"` // together, split or picked
	FarePaise int64          `json:"fare_paise"`
	PayBy     time.Time      `json:"pay_by"`
	PNR       string         `json:"pnr,omitempty"`
	Waitlist  int            `json:"wl_number,omitempty"` // stays after promotion
	Payment   *booking.Money `json:"payment,omitempty"`   // only when one booking or the list is read
}

func present(b booking.Booking) bookingResponse {
	berths := b.Berths
	if berths == nil {
		berths = []string{}
	}
	return bookingResponse{ID: b.ID, RunID: b.RunID, From: b.From, To: b.To, Status: b.Status,
		Berths: berths, Seating: b.Seating, FarePaise: b.FarePaise, PayBy: b.PayBy, PNR: b.PNR, Waitlist: b.WaitlistNumber}
}

// writeBooking answers with a booking and the state of its payment.
func (a *API) writeBooking(w http.ResponseWriter, r *http.Request, b booking.Booking) error {
	money, err := a.bookings.MoneyFor(r.Context(), b.ID)
	if err != nil {
		return err
	}
	out, m := present(b), money[b.ID]
	out.Payment = &m
	return writeJSON(w, http.StatusOK, out)
}

// book holds berths, or a place on the waitlist. Both need a turn, a checked
// code and an idempotency key.
func (a *API) book(waitlist bool) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error { return a.hold(w, r, waitlist) }
}

func (a *API) hold(w http.ResponseWriter, r *http.Request, waitlist bool) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var body struct {
		From       int                 `json:"from"`
		To         int                 `json:"to"`
		Passengers []booking.Passenger `json:"passengers"`
		Berths     []string            `json:"berths"` // picked on the coach plan
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	req := booking.HoldRequest{
		RunID: id, UserID: userID(r), From: body.From, To: body.To, Passengers: body.Passengers,
		IdempotencyKey: r.Header.Get("Idempotency-Key"), Client: a.addressHash(r), Waitlist: waitlist, Berths: body.Berths,
	}
	if req.IdempotencyKey == "" {
		return newProblem(http.StatusBadRequest, "invalid_request", "An Idempotency-Key header is required.")
	}

	// A retry gets its answer even if the turn has passed or Redis is down.
	b, err := a.bookings.Repeat(r.Context(), req)
	if err == nil {
		return writeJSON(w, http.StatusOK, present(b))
	}
	if !errors.Is(err, booking.ErrNotFound) {
		return err
	}
	p, err := a.room.Turn(r.Context(), id, req.UserID)
	if err != nil {
		return err
	}
	if p.State != waitingroom.Admitted {
		return errNotAdmitted
	}
	if !p.Verified {
		return errOTPRequired
	}
	if time.Now().Before(p.BooksFrom) {
		return errTooSoon
	}
	if len(req.Berths) > 0 {
		// In a crowd, picking would only be a race for the same berths.
		line, err := a.room.Line(r.Context(), id)
		if err != nil {
			return err
		}
		if line.Waiting() {
			return errPicking
		}
	}
	b, err = a.bookings.Hold(r.Context(), req)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, present(b))
}

func (a *API) listBookings(w http.ResponseWriter, r *http.Request) error {
	list, err := a.bookings.List(r.Context(), userID(r))
	if err != nil {
		return err
	}
	ids := make([]uuid.UUID, len(list))
	for i, b := range list {
		ids[i] = b.ID
	}
	money, err := a.bookings.MoneyFor(r.Context(), ids...)
	if err != nil {
		return err
	}
	out := make([]bookingResponse, len(list))
	for i, b := range list {
		out[i] = present(b)
		m := money[b.ID]
		out[i].Payment = &m
	}
	return writeJSON(w, http.StatusOK, map[string]any{"bookings": out})
}

func (a *API) getBooking(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	b, err := a.bookings.Get(r.Context(), id, userID(r))
	if err != nil {
		return err
	}
	return a.writeBooking(w, r, b)
}

type ticketResponse struct {
	bookingResponse
	Run        booking.Run    `json:"run"`
	Passengers []booking.Seat `json:"passengers"`
	History    []booking.Step `json:"history"`
}

func (a *API) ticket(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	t, err := a.bookings.Ticket(r.Context(), id, userID(r))
	if err != nil {
		return err
	}
	run, err := a.recent.get(r.Context(), t.Booking.RunID, a.bookings.GetRun)
	if err != nil {
		return err
	}
	money, err := a.bookings.MoneyFor(r.Context(), id)
	if err != nil {
		return err
	}
	out, m := present(t.Booking), money[id]
	out.Payment = &m
	return writeJSON(w, http.StatusOK, ticketResponse{bookingResponse: out, Run: run, Passengers: t.Seats, History: t.History})
}

func (a *API) release(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	b, err := a.bookings.Release(r.Context(), id, userID(r))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, present(b))
}

func (a *API) cancellationQuote(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	q, err := a.bookings.CancellationQuote(r.Context(), id, userID(r))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, q)
}

// cancel takes the quote back, so nobody is cancelled on terms they did not see.
func (a *API) cancel(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	var seen booking.Quote
	if err := readJSON(w, r, &seen); err != nil {
		return err
	}
	b, err := a.bookings.Cancel(r.Context(), id, userID(r), seen)
	if err != nil {
		return err
	}
	return a.writeBooking(w, r, b)
}

func (a *API) notifications(w http.ResponseWriter, r *http.Request) error {
	news, err := a.bookings.Notifications(r.Context(), userID(r))
	if err != nil {
		return err
	}
	if news == nil {
		news = []booking.Notification{}
	}
	return writeJSON(w, http.StatusOK, map[string]any{"notifications": news})
}

func (a *API) byPNR(w http.ResponseWriter, r *http.Request) error {
	b, err := a.bookings.ByPNR(r.Context(), chi.URLParam(r, "pnr"), userID(r))
	if err != nil {
		return err
	}
	return a.writeBooking(w, r, b)
}
