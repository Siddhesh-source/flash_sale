package railapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/cashier"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/identity"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
)

// problem is an RFC 9457 error. Clients branch on Code, which never changes.
type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`

	Offer []string `json:"offer,omitempty"` // berths to hold instead of the picked ones
}

func (p problem) Error() string { return p.Code }

func newProblem(status int, code, detail string) problem {
	return problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Code: code, Detail: detail}
}

var (
	errUnauthorized  = newProblem(http.StatusUnauthorized, "unauthorized", "Sign in first.")
	errOperator      = newProblem(http.StatusUnauthorized, "unauthorized", "The password or the code is wrong. Each code works once.")
	errForeign       = newProblem(http.StatusForbidden, "foreign_origin", "This request came from another site.")
	errEmailDown     = newProblem(http.StatusServiceUnavailable, "email_down", "We cannot send email right now. Use Google, or go on as a guest and sign in later.")
	errWaitForMail   = newProblem(http.StatusConflict, "email_on_its_way", "Give the email a few more seconds.")
	errRateLimited   = newProblem(http.StatusTooManyRequests, "rate_limited", "Too many requests. Wait a moment.")
	errTooSoon       = newProblem(http.StatusForbidden, "too_soon", "Booking starts a few seconds into your turn, so that being fast wins nothing.")
	errNotAdmitted   = newProblem(http.StatusForbidden, "not_admitted", "It is not your turn. Join the queue first.")
	errOTPRequired   = newProblem(http.StatusForbidden, "otp_required", "Enter the one-time code first.")
	errProof         = newProblem(http.StatusForbidden, "proof_required", "Solve the challenge from GET queue first.")
	errPicking       = newProblem(http.StatusConflict, "picking_closed", "People are waiting for this train, so the engine chooses the berths. Book without picking.")
	errBookingPaused = newProblem(http.StatusServiceUnavailable, "booking_paused", "New bookings are paused. Existing bookings are safe.")
)

// known maps errors from the engine to answers. Order matters only for
// ErrFragmented, which wraps ErrNoBerths and shares its answer.
var known = []struct {
	err    error
	status int
	code   string
	detail string // empty means the error's own text
}{
	{booking.ErrNotFound, http.StatusNotFound, "not_found", "Nothing here belongs to you."},
	{booking.ErrInvalid, http.StatusBadRequest, "invalid_request", ""},
	{booking.ErrNoAccount, http.StatusUnauthorized, "unauthorized", "This account no longer exists. Open a new one."},
	{booking.ErrGuest, http.StatusForbidden, "account_required", "Sign in to save passengers."},
	{booking.ErrNotOpen, http.StatusConflict, "not_open", "Booking is not open for this run."},
	{booking.ErrAlreadyBooked, http.StatusConflict, "already_booked", "You already have a booking on this run."},
	{booking.ErrKeyReused, http.StatusUnprocessableEntity, "idempotency_key_reused", "This key was used for a different request."},
	{booking.ErrNoBerths, http.StatusConflict, "no_berths", "No berths are left for this journey."},
	{booking.ErrWaitlistFull, http.StatusConflict, "waitlist_full", "The waitlist is full."},
	{booking.ErrBerthsFree, http.StatusConflict, "berths_available", "Berths have just come free for your party. Book them instead."},
	{booking.ErrBookingChanged, http.StatusConflict, "booking_changed", "This booking has just changed, so nothing was cancelled. Look at it again."},
	{booking.ErrCharted, http.StatusConflict, "chart_prepared", "The chart is prepared, so this ticket cannot be cancelled any more."},
	{booking.ErrAgentWindow, http.StatusForbidden, "agent_window", "Agents can book 30 minutes after opening."},
	{booking.ErrTooManyHolds, http.StatusTooManyRequests, "hold_limit", "Too many bookings from your network. Try again later."},
	{booking.ErrAccountLimit, http.StatusConflict, "account_limit", "You have as many bookings as one account may have. Cancel one, or wait until a train leaves."},
	{booking.ErrNoRush, http.StatusNotFound, "no_rush", "No rush is on right now."},
	{booking.ErrNothingBooked, http.StatusConflict, "nothing_booked", "That berth has no ticket on it any more. Try another."},
	{booking.ErrTerms, http.StatusUnprocessableEntity, "consent_required", "Accept the current refund terms first."},
	{booking.ErrPaymentClosed, http.StatusConflict, "payment_window_closed", "The time to pay for this booking has passed."},
	{booking.ErrAlreadyPaid, http.StatusConflict, "booking_changed", "This booking is already paid for."},
	{booking.ErrCannotAccept, http.StatusConflict, "booking_changed", "This payment cannot buy its booking any more. Refund it."},
	{cashier.ErrBadSignature, http.StatusUnauthorized, "bad_signature", "The signature does not match."},
	{identity.ErrInvalid, http.StatusBadRequest, "invalid_request", ""},
	{identity.ErrBadCode, http.StatusUnauthorized, "bad_recovery_code", "That code is wrong or was already used."},
	{identity.ErrUnauthorized, http.StatusUnauthorized, "unauthorized", "You are signed out. Sign in again."},
	{identity.ErrNotStored, http.StatusNotFound, "not_found", "We keep nothing about you yet."},
	{identity.ErrEmailCode, http.StatusUnprocessableEntity, "wrong_code", "That code is wrong, used or too old. Ask for a new one if it was the last try."},
	{identity.ErrTooManyEmails, http.StatusTooManyRequests, "too_many_codes", "Too many codes were sent. Try again in an hour, use Google, or go on as a guest."},
	{booking.ErrTicketsOpen, http.StatusConflict, "tickets_open", "You still have a ticket or a hold on a train that has not left. Cancel it or travel first."},
	{waitingroom.ErrWrongCode, http.StatusUnprocessableEntity, "wrong_code", "That code is wrong."},
	{waitingroom.ErrNoCode, http.StatusConflict, "code_expired", "Ask for a new code."},
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var p problem
	var taken booking.TakenError
	switch {
	case errors.As(err, &taken):
		p = newProblem(http.StatusConflict, "berths_taken", "Someone else has just taken a berth you picked. Nothing is held.")
		p.Offer = taken.Offer
	case errors.As(err, &p):
	case errors.Is(err, waitingroom.ErrUnavailable):
		slog.WarnContext(r.Context(), "waiting room unavailable", "error", err)
		p = errBookingPaused
	case errors.Is(err, cashier.ErrUnavailable):
		slog.WarnContext(r.Context(), "payment provider unavailable", "error", err)
		p = newProblem(http.StatusServiceUnavailable, "payment_unavailable", "The payment provider is not answering. What you hold is still yours. Try again.")
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		return // the client went away
	default:
		p = newProblem(http.StatusInternalServerError, "internal", "Something went wrong on our side.")
		for _, k := range known {
			if errors.Is(err, k.err) {
				detail := k.detail
				if detail == "" {
					detail = err.Error()
				}
				p = newProblem(k.status, k.code, detail)
				break
			}
		}
		if p.Status == http.StatusInternalServerError {
			slog.ErrorContext(r.Context(), "request failed", "path", r.URL.Path, "error", err)
		}
	}
	if p.Status == http.StatusTooManyRequests || p.Status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "2")
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p) // a write error means the client went away
}
