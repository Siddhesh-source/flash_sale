package railapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/identity"
	"github.com/google/uuid"
)

// The __Host- prefix makes a browser refuse these cookies unless they are
// Secure, for the whole site and set by this host itself.
const (
	sessionCookie  = "__Host-session"
	operatorCookie = "__Host-operator"
	googleCookie   = "__Host-google"
)

// mailTime is how long a request waits for the mail server.
const mailTime = 6 * time.Second

func setCookie(w http.ResponseWriter, name, value string, life time.Duration) {
	c := &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: int(life.Seconds()), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// callerOf reads the signature of the session only, so a crowd that waits makes
// no database call.
func (a *API) callerOf(r *http.Request, cookie string) (identity.Session, error) {
	c, err := r.Cookie(cookie)
	if err != nil {
		return identity.Session{}, errUnauthorized
	}
	s, err := a.sessions.Parse(c.Value)
	if err != nil || s.Operator != (cookie == operatorCookie) {
		return identity.Session{}, errUnauthorized
	}
	return s, nil
}

func (a *API) signedIn(cookie string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s, err := a.callerOf(r, cookie)
			if err != nil {
				writeError(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, s)))
		})
	}
}

// notSignedOut asks the database whether the session still counts. It goes on
// every route of a passenger except joining and waiting.
func (a *API) notSignedOut(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, _ := sessionFrom(r.Context())
		if err := a.users.Check(r.Context(), s); err != nil {
			writeError(w, r, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type userResponse struct {
	UserID      uuid.UUID `json:"user_id"`
	DisplayName string    `json:"display_name"`
	Account     bool      `json:"account"` // false for a guest
}

// begin starts a session for a user. A guest's is stored later, with the guest.
func (a *API) begin(w http.ResponseWriter, r *http.Request, status int, u identity.User, store bool) error {
	s, text, err := a.sessions.ForUser(u)
	if err != nil {
		return err
	}
	if store {
		if err := a.users.Begin(r.Context(), s, device(r)); err != nil {
			return err
		}
	}
	setCookie(w, sessionCookie, text, time.Until(time.Unix(s.Expires, 0)))
	return writeJSON(w, status, userResponse{UserID: u.ID, DisplayName: u.DisplayName, Account: u.Account})
}

// whoAmI tells the page what its cookie says, since scripts cannot read it.
func (a *API) whoAmI(w http.ResponseWriter, r *http.Request) error {
	body := struct {
		User *userResponse `json:"user"`
		Ways []string      `json:"ways"` // to sign in here
	}{Ways: []string{}}
	if a.cfg.Google != nil {
		body.Ways = append(body.Ways, "google")
	}
	if a.cfg.SendMail != nil {
		body.Ways = append(body.Ways, "email")
	}
	if s, err := a.callerOf(r, sessionCookie); err == nil {
		body.User = &userResponse{UserID: s.UserID, DisplayName: s.Name, Account: s.Account}
	}
	return writeJSON(w, http.StatusOK, body)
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
	return a.begin(w, r, http.StatusCreated, u, false)
}

// moveSession turns a session that an older page kept in its own storage into
// a cookie. Those lasted a day, so this can go a day after it is deployed.
func (a *API) moveSession(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Token string `json:"token"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	s, err := a.sessions.ParseOld(body.Token)
	if err != nil {
		return err
	}
	if err := a.users.Check(r.Context(), s); err != nil {
		return err
	}
	return a.begin(w, r, http.StatusOK, identity.User{ID: s.UserID, DisplayName: s.Name, Kind: s.Kind}, false)
}

// recoverGuest opens the bookings of a guest from another device. If someone is
// here already, nothing they have is lost: an account takes the guest's
// bookings, and a guest's bookings go to the guest who is opened.
func (a *API) recoverGuest(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		RecoveryCode string `json:"recovery_code"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	found, err := a.users.GuestWith(r.Context(), body.RecoveryCode)
	if err != nil {
		return err
	}
	here, err := a.stillHere(r)
	if err != nil {
		return err
	}
	if here.Account {
		// This closes the guest, and the code with it.
		if err := a.bookings.MoveBookings(r.Context(), found, here.UserID); err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, userResponse{UserID: here.UserID, DisplayName: here.Name, Account: true})
	}
	if here.UserID != uuid.Nil && here.UserID != found {
		if err := a.takeFrom(r, here, found); err != nil {
			return err
		}
	}
	// The code is used up last, so a failure before this can be tried again.
	u, err := a.users.Recover(r.Context(), body.RecoveryCode)
	if err != nil {
		return err
	}
	return a.begin(w, r, http.StatusOK, u, true)
}

// stillHere returns the caller's session if they have one that still counts,
// and an empty one if not.
func (a *API) stillHere(r *http.Request) (identity.Session, error) {
	s, err := a.callerOf(r, sessionCookie)
	if err != nil {
		return identity.Session{}, nil
	}
	if err := a.users.Check(r.Context(), s); errors.Is(err, identity.ErrUnauthorized) {
		return identity.Session{}, nil
	} else if err != nil {
		return identity.Session{}, err
	}
	return s, nil
}

// takeFrom moves what a guest has to another user. The guest is saved first, so
// that a booking on its way at this moment meets a guest who is closed.
func (a *API) takeFrom(r *http.Request, guest identity.Session, to uuid.UUID) error {
	if err := a.users.Save(r.Context(), guest, device(r)); err != nil {
		return err
	}
	return a.bookings.MoveBookings(r.Context(), guest.UserID, to)
}

// admit signs in a person who has just proved who they are, with a new session.
// A guest keeps everything: the guest becomes the account, or its bookings move
// to the account that was there before.
func (a *API) admit(r *http.Request, p identity.Person) (identity.Session, string, error) {
	fail := func(err error) (identity.Session, string, error) { return identity.Session{}, "", err }
	here, err := a.stillHere(r)
	if err != nil {
		return fail(err)
	}
	u, guest, err := a.users.SignIn(r.Context(), p, here)
	if err != nil {
		return fail(err)
	}
	if guest != uuid.Nil {
		if err := a.takeFrom(r, here, u.ID); err != nil {
			return fail(err)
		}
	}
	if here.ID != uuid.Nil {
		if err := a.users.End(r.Context(), here.UserID, here.ID); err != nil {
			return fail(err)
		}
	}
	s, text, err := a.sessions.ForUser(u)
	if err != nil {
		return fail(err)
	}
	return s, text, a.users.Begin(r.Context(), s, device(r))
}

// --- Google ---

func (a *API) startGoogle(w http.ResponseWriter, r *http.Request) {
	next := ownPage(r.URL.Query().Get("next"))
	// Google comes back to one address, and only the browser's cookies for that
	// address will be there.
	if home, err := url.Parse(a.cfg.PublicURL); err == nil && a.cfg.Google != nil && r.Host != home.Host {
		http.Redirect(w, r, a.cfg.PublicURL+"/auth/google?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	if a.cfg.Google == nil {
		http.Redirect(w, r, "/account?problem=google_down", http.StatusSeeOther)
		return
	}
	to, attempt, err := a.cfg.Google.Begin(r.Context(), next)
	if err != nil {
		slog.WarnContext(r.Context(), "google sign-in", "error", err)
		http.Redirect(w, r, "/account?problem=google_down", http.StatusSeeOther)
		return
	}
	setCookie(w, googleCookie, attempt, 10*time.Minute)
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (a *API) finishGoogle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	setCookie(w, googleCookie, "", 0) // one attempt, one answer
	next, err := a.googleAnswer(w, r)
	if err != nil {
		problem := "google"
		switch {
		case errors.Is(err, errCancelled):
			problem = "cancelled"
		case !errors.Is(err, identity.ErrSignIn):
			problem = "google_down"
		}
		slog.WarnContext(r.Context(), "google sign-in", "problem", problem, "error", err)
		next = "/account?problem=" + problem
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

var errCancelled = errors.New("the person did not agree")

func (a *API) googleAnswer(w http.ResponseWriter, r *http.Request) (string, error) {
	if a.cfg.Google == nil {
		return "", identity.ErrProviderDown
	}
	q := r.URL.Query()
	if q.Has("error") {
		return "", errCancelled
	}
	attempt, err := r.Cookie(googleCookie)
	if err != nil {
		return "", fmt.Errorf("%w: it was not started in this browser", identity.ErrSignIn)
	}
	p, next, err := a.cfg.Google.Finish(r.Context(), attempt.Value, q.Get("state"), q.Get("code"))
	if err != nil {
		return "", err
	}
	s, text, err := a.admit(r, p)
	if err != nil {
		return "", err
	}
	setCookie(w, sessionCookie, text, time.Until(time.Unix(s.Expires, 0)))
	return ownPage(next), nil
}

// --- Email codes ---

func (a *API) sendMail(ctx context.Context, to, subject, text string) error {
	ctx, stop := context.WithTimeout(ctx, mailTime)
	defer stop()
	if err := a.cfg.SendMail(ctx, to, subject, text); err != nil {
		slog.WarnContext(ctx, "mail", "error", err)
		return errEmailDown
	}
	return nil
}

// emailCode always sends a code and always gives the same answer, so nobody can
// find out who has an account.
func (a *API) emailCode(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Email string `json:"email"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	if a.cfg.SendMail == nil {
		return errEmailDown
	}
	id, to, code, err := a.users.EmailCode(r.Context(), body.Email)
	if err != nil {
		return err
	}
	err = a.sendMail(r.Context(), to, "Your sign-in code is "+code,
		"Your code for Tatkal booking is "+code+".\n\nIt works once, for ten minutes. If you did not ask for it, ignore this message: nobody can sign in without the code.\n\nThis is a demonstration with fictional trains.")
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusAccepted, map[string]any{"id": id})
}

func (a *API) checkEmailCode(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		ID   uuid.UUID `json:"id"`
		Code string    `json:"code"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	p, err := a.users.CheckEmailCode(r.Context(), body.ID, body.Code)
	if err != nil {
		return err
	}
	s, text, err := a.admit(r, p)
	if err != nil {
		return err
	}
	setCookie(w, sessionCookie, text, time.Until(time.Unix(s.Expires, 0)))
	return writeJSON(w, http.StatusOK, userResponse{UserID: s.UserID, DisplayName: s.Name, Account: true})
}

// --- Account pages ---

func (a *API) signOut(w http.ResponseWriter, r *http.Request) error {
	if s, err := a.stillHere(r); err != nil {
		return err
	} else if s.ID != uuid.Nil {
		// A guest may not be stored yet. Without a row, a copy of the cookie
		// would go on working.
		if err := a.users.Save(r.Context(), s, device(r)); err != nil {
			return err
		}
		if err := a.users.End(r.Context(), s.UserID, s.ID); err != nil {
			return err
		}
	}
	setCookie(w, sessionCookie, "", 0)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *API) account(w http.ResponseWriter, r *http.Request) error {
	s, _ := sessionFrom(r.Context())
	p, err := a.users.Profile(r.Context(), s)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, p)
}

func (a *API) newRecoveryCode(w http.ResponseWriter, r *http.Request) error {
	code, err := a.users.NewRecoveryCode(r.Context(), userID(r))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, map[string]string{"recovery_code": code})
}

func (a *API) endDevice(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err := a.users.End(r.Context(), userID(r), id); err != nil {
		return err
	}
	if s, _ := sessionFrom(r.Context()); s.ID == id {
		setCookie(w, sessionCookie, "", 0)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *API) endAllDevices(w http.ResponseWriter, r *http.Request) error {
	if err := a.users.EndAll(r.Context(), userID(r)); err != nil {
		return err
	}
	setCookie(w, sessionCookie, "", 0)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// download gives people everything we keep about them.
func (a *API) download(w http.ResponseWriter, r *http.Request) error {
	s, _ := sessionFrom(r.Context())
	profile, err := a.users.Profile(r.Context(), s)
	if err != nil {
		return err
	}
	ids, err := a.bookings.AllOf(r.Context(), s.UserID)
	if err != nil {
		return err
	}
	tickets := make([]ticketResponse, 0, len(ids))
	for _, id := range ids {
		t, err := a.ticketOf(r, id)
		if err != nil {
			return err
		}
		tickets = append(tickets, t)
	}
	w.Header().Set("Content-Disposition", `attachment; filename="my-data.json"`)
	passengers, err := a.bookings.SavedPassengers(r.Context(), s.UserID)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, map[string]any{"account": profile, "passengers": passengers, "bookings": tickets})
}

func (a *API) savedPassengers(w http.ResponseWriter, r *http.Request) error {
	list, err := a.bookings.SavedPassengers(r.Context(), userID(r))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, map[string]any{"passengers": list})
}

func (a *API) savePassengers(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Passengers []booking.Passenger `json:"passengers"`
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	if err := a.bookings.SavePassengers(r.Context(), userID(r), body.Passengers); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *API) deleteAccount(w http.ResponseWriter, r *http.Request) error {
	if err := a.bookings.DeleteAccount(r.Context(), userID(r)); err != nil {
		return err
	}
	setCookie(w, sessionCookie, "", 0)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- Operators ---

func (a *API) signInOperator(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Password string `json:"password"`
		Code     string `json:"code"` // from the authenticator
	}
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	// Hashing first makes the lengths equal, so the comparison leaks neither.
	want, got := sha256.Sum256([]byte(a.cfg.OperatorPassword)), sha256.Sum256([]byte(body.Password))
	if a.cfg.OperatorPassword == "" || len(a.cfg.OperatorKey) == 0 || subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
		return errOperator
	}
	if err := a.users.OperatorCode(r.Context(), a.cfg.OperatorKey, body.Code); errors.Is(err, identity.ErrUnauthorized) {
		return errOperator
	} else if err != nil {
		return err
	}
	s, text, err := a.sessions.ForOperator()
	if err != nil {
		return err
	}
	setCookie(w, operatorCookie, text, time.Until(time.Unix(s.Expires, 0)))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *API) signOutOperator(w http.ResponseWriter, _ *http.Request) error {
	setCookie(w, operatorCookie, "", 0)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// device names a browser well enough for its owner to recognise it. The full
// header is not kept.
func device(r *http.Request) string {
	agent := r.UserAgent()
	first := func(names ...[2]string) string {
		for _, n := range names {
			if strings.Contains(agent, n[0]) {
				return n[1]
			}
		}
		return ""
	}
	// Order matters: Edge also says Chrome, and Chrome also says Safari.
	browser := first([2]string{"Edg", "Edge"}, [2]string{"OPR/", "Opera"}, [2]string{"Firefox/", "Firefox"}, [2]string{"FxiOS", "Firefox"},
		[2]string{"Chrome/", "Chrome"}, [2]string{"CriOS", "Chrome"}, [2]string{"Safari/", "Safari"})
	system := first([2]string{"Android", "Android"}, [2]string{"iPhone", "iPhone"}, [2]string{"iPad", "iPad"},
		[2]string{"Windows", "Windows"}, [2]string{"Mac OS", "Mac"}, [2]string{"Linux", "Linux"})
	switch {
	case browser == "" && system == "":
		return "Unknown device"
	case browser == "":
		return system
	case system == "":
		return browser
	}
	return browser + " on " + system
}
