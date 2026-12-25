package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid = errors.New("invalid account details")
	ErrBadCode = errors.New("recovery code is wrong or already used")

	ErrNotStored = errors.New("this guest is not stored")
)

// User is a guest or an account.
type User struct {
	ID          uuid.UUID
	DisplayName string
	Kind        string // person or agent
	Account     bool   // signed in; false for a guest
}

type Users struct {
	db      *pgxpool.Pool
	codeKey []byte
}

func NewUsers(db *pgxpool.Pool, secret string) *Users {
	return &Users{db: db, codeKey: DeriveKey(secret, "email code")}
}

// New makes a guest and stores nothing. All of it travels in the session, so a
// crowd that only waits costs no writes. Kind is "person" or "agent".
func (u *Users) New(displayName, kind string) (User, error) {
	displayName = strings.TrimSpace(displayName)
	if displayName == "" || len(displayName) > 80 {
		return User{}, fmt.Errorf("%w: a name of 1 to 80 characters is required", ErrInvalid)
	}
	if kind != "person" && kind != "agent" {
		return User{}, fmt.Errorf("%w: account type must be person or agent", ErrInvalid)
	}
	return User{ID: uuid.New(), DisplayName: displayName, Kind: kind}, nil
}

// Save stores a guest and their session, if they are not stored yet. It is
// called once the one-time code is checked, before anything can be booked.
func (u *Users) Save(ctx context.Context, s Session, device string) error {
	err := pgx.BeginFunc(ctx, u.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO users (id, display_name, account_type, recovery_hash) VALUES ($1, $2, $3, $4)
			ON CONFLICT (id) DO NOTHING`, s.UserID, s.Name, s.Kind, hashCode(rand.Text())); err != nil {
			return err
		}
		return saveSession(ctx, tx, s, device)
	})
	if err != nil {
		return fmt.Errorf("save user: %w", err)
	}
	return nil
}

// Begin saves a session that was just started.
func (u *Users) Begin(ctx context.Context, s Session, device string) error {
	if err := pgx.BeginFunc(ctx, u.db, func(tx pgx.Tx) error { return saveSession(ctx, tx, s, device) }); err != nil {
		return fmt.Errorf("save session: %w", err)
	}
	return nil
}

func saveSession(ctx context.Context, tx pgx.Tx, s Session, device string) error {
	_, err := tx.Exec(ctx, `INSERT INTO sessions (id, user_id, device, expires_at) VALUES ($1, $2, $3, $4) ON CONFLICT (id) DO NOTHING`,
		s.ID, s.UserID, device, time.Unix(s.Expires, 0))
	return err
}

// Check refuses a session that was signed out, or whose user is closed, or a
// guest's session once that guest has become an account. A guest who has not
// booked yet is not stored, so there is nothing to refuse.
func (u *Users) Check(ctx context.Context, s Session) error {
	var ended, known, stale bool
	err := u.db.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM users WHERE id = $1 AND (closed_at IS NOT NULL OR verified_at IS NOT NULL AND NOT $3)) OR EXISTS (SELECT 1 FROM sessions WHERE id = $2 AND ended_at IS NOT NULL),
			EXISTS (SELECT 1 FROM sessions WHERE id = $2 AND user_id = $1),
			EXISTS (SELECT 1 FROM sessions WHERE id = $2 AND seen_at < now() - interval '1 hour')`, s.UserID, s.ID, s.Account).Scan(&ended, &known, &stale)
	if err != nil {
		return fmt.Errorf("check session: %w", err)
	}
	if ended || s.Account && !known {
		return ErrUnauthorized
	}
	if stale {
		if _, err := u.db.Exec(ctx, `UPDATE sessions SET seen_at = now() WHERE id = $1`, s.ID); err != nil {
			return fmt.Errorf("note session: %w", err)
		}
	}
	return nil
}

// GuestWith finds the guest a recovery code belongs to and leaves the code as
// it is.
func (u *Users) GuestWith(ctx context.Context, code string) (uuid.UUID, error) {
	var id uuid.UUID
	err := u.db.QueryRow(ctx, `SELECT id FROM users WHERE recovery_hash = $1 AND closed_at IS NULL AND verified_at IS NULL`, hashCode(code)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrBadCode
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("find guest: %w", err)
	}
	return id, nil
}

// Recover opens the guest a code belongs to and uses the code up.
func (u *Users) Recover(ctx context.Context, code string) (User, error) {
	var user User
	err := u.db.QueryRow(ctx, `UPDATE users SET recovery_hash = $2 WHERE recovery_hash = $1 AND closed_at IS NULL AND verified_at IS NULL
		RETURNING id, display_name, account_type`, hashCode(code), hashCode(rand.Text())).Scan(&user.ID, &user.DisplayName, &user.Kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrBadCode
	}
	if err != nil {
		return User{}, fmt.Errorf("recover user: %w", err)
	}
	return user, nil
}

// NewRecoveryCode gives a saved guest a code that opens their bookings on
// another device. It replaces the one before.
func (u *Users) NewRecoveryCode(ctx context.Context, user uuid.UUID) (string, error) {
	code := rand.Text()
	tag, err := u.db.Exec(ctx, `UPDATE users SET recovery_hash = $2 WHERE id = $1 AND closed_at IS NULL AND verified_at IS NULL`, user, hashCode(code))
	if err != nil {
		return "", fmt.Errorf("replace recovery code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return "", fmt.Errorf("%w: a recovery code is for guests who have booked", ErrInvalid)
	}
	return code, nil
}

// hashCode needs no salt or slow hash: a code has 128 random bits.
func hashCode(code string) []byte {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return sum[:]
}

// Person is somebody who has just proved who they are.
type Person struct {
	Provider string // google or email
	Subject  string // the provider's ID for them; for email, the address
	Name     string
	Email    string // checked, or empty
	// OwnsEmail means that nobody else can ever get this address, so it opens
	// the account that was made with a code sent there.
	OwnsEmail bool
}

// SignIn finds the account of a person, or makes one. If the caller is a guest,
// the guest becomes the new account and keeps everything. If the account exists
// already, SignIn returns the guest as well, and the caller must move what the
// guest has to the account.
//
// Accounts are found by the provider's ID. An address joins them only when it
// is proved, or someone could open an account by claiming its address.
func (u *Users) SignIn(ctx context.Context, p Person, guest Session) (user User, move uuid.UUID, err error) {
	err = pgx.BeginFunc(ctx, u.db, func(tx pgx.Tx) error {
		// Two first sign-ins at once must not make two accounts.
		who := p.Email
		if who == "" {
			who = p.Provider + " " + p.Subject
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sign in ' || $1, 0))`, who); err != nil {
			return err
		}
		user, err = findAccount(ctx, tx, p.Provider, p.Subject)
		if errors.Is(err, pgx.ErrNoRows) && p.OwnsEmail {
			user, err = findAccount(ctx, tx, "email", p.Email)
		}
		isGuest := guest.UserID != uuid.Nil && !guest.Account
		switch {
		case err == nil && isGuest && guest.UserID != user.ID:
			move = guest.UserID
		case errors.Is(err, pgx.ErrNoRows):
			if user, err = makeAccount(ctx, tx, p, guest, isGuest); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO identities (provider, subject, user_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
			p.Provider, p.Subject, user.ID); err != nil {
			return err
		}
		if p.OwnsEmail && p.Provider != "email" {
			_, err := tx.Exec(ctx, `INSERT INTO identities (provider, subject, user_id) VALUES ('email', $1, $2) ON CONFLICT DO NOTHING`, p.Email, user.ID)
			return err
		}
		return nil
	})
	if err != nil {
		return User{}, uuid.Nil, fmt.Errorf("sign in: %w", err)
	}
	return user, move, nil
}

func findAccount(ctx context.Context, tx pgx.Tx, provider, subject string) (User, error) {
	user := User{Account: true}
	err := tx.QueryRow(ctx, `SELECT u.id, u.display_name, u.account_type FROM identities i JOIN users u ON u.id = i.user_id
		WHERE i.provider = $1 AND i.subject = $2 AND u.closed_at IS NULL`, provider, subject).Scan(&user.ID, &user.DisplayName, &user.Kind)
	return user, err
}

func makeAccount(ctx context.Context, tx pgx.Tx, p Person, guest Session, isGuest bool) (User, error) {
	user := User{ID: uuid.New(), DisplayName: shortName(p), Kind: "person", Account: true}
	nobody := hashCode(rand.Text()) // an account has no recovery code
	if isGuest {
		// Not if the guest has become an account or was closed in the meantime.
		err := tx.QueryRow(ctx, `INSERT INTO users (id, display_name, account_type, recovery_hash, email, verified_at) VALUES ($1, $2, $3, $4, nullif($5, ''), now())
			ON CONFLICT (id) DO UPDATE SET display_name = $2, recovery_hash = $4, email = nullif($5, ''), verified_at = now()
			WHERE users.verified_at IS NULL AND users.closed_at IS NULL
			RETURNING id, account_type`, guest.UserID, user.DisplayName, guest.Kind, nobody, p.Email).Scan(&user.ID, &user.Kind)
		if !errors.Is(err, pgx.ErrNoRows) {
			return user, err
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO users (id, display_name, account_type, recovery_hash, email, verified_at) VALUES ($1, $2, $3, $4, nullif($5, ''), now())`,
		user.ID, user.DisplayName, user.Kind, nobody, p.Email)
	return user, err
}

// shortName is what the page calls a person.
func shortName(p Person) string {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name, _, _ = strings.Cut(p.Email, "@")
	}
	if name == "" {
		name = "Passenger"
	}
	for len(name) > 80 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

// Email is where to write to a user, or empty.
func (u *Users) Email(ctx context.Context, user uuid.UUID) (string, error) {
	var email *string
	err := u.db.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, user).Scan(&email)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("read address: %w", err)
	}
	if email == nil {
		return "", nil
	}
	return *email, nil
}

// Device is one place where a user is signed in.
type Device struct {
	ID      uuid.UUID `json:"id"`
	Device  string    `json:"device"`
	Since   time.Time `json:"since"`
	SeenAt  time.Time `json:"seen_at"`
	Current bool      `json:"current"`
}

// Profile is what an account page shows about its owner.
type Profile struct {
	ID          uuid.UUID `json:"user_id"`
	DisplayName string    `json:"display_name"`
	Email       string    `json:"email,omitempty"`
	Ways        []string  `json:"ways"` // google, email
	Since       time.Time `json:"since"`
	Devices     []Device  `json:"devices"`
}

func (u *Users) Profile(ctx context.Context, s Session) (Profile, error) {
	p := Profile{ID: s.UserID, Ways: []string{}}
	err := u.db.QueryRow(ctx, `SELECT display_name, coalesce(email, ''), created_at,
			array(SELECT DISTINCT provider FROM identities WHERE user_id = u.id ORDER BY provider) FROM users u WHERE id = $1`,
		s.UserID).Scan(&p.DisplayName, &p.Email, &p.Since, &p.Ways)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, ErrNotStored
	}
	if err != nil {
		return Profile{}, fmt.Errorf("read profile: %w", err)
	}
	rows, err := u.db.Query(ctx, `SELECT id, device, created_at, seen_at, id = $2 FROM sessions
		WHERE user_id = $1 AND ended_at IS NULL AND expires_at > now() ORDER BY seen_at DESC LIMIT 50`, s.UserID, s.ID)
	if err == nil {
		p.Devices, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Device])
	}
	if err != nil {
		return Profile{}, fmt.Errorf("read devices: %w", err)
	}
	return p, nil
}

// End signs one session of a user out.
func (u *Users) End(ctx context.Context, user, session uuid.UUID) error {
	_, err := u.db.Exec(ctx, `UPDATE sessions SET ended_at = now() WHERE id = $1 AND user_id = $2 AND ended_at IS NULL`, session, user)
	if err != nil {
		return fmt.Errorf("end session: %w", err)
	}
	return nil
}

// EndAll signs a user out everywhere.
func (u *Users) EndAll(ctx context.Context, user uuid.UUID) error {
	_, err := u.db.Exec(ctx, `UPDATE sessions SET ended_at = now() WHERE user_id = $1 AND ended_at IS NULL`, user)
	if err != nil {
		return fmt.Errorf("end sessions: %w", err)
	}
	return nil
}
