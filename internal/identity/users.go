package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid = errors.New("invalid account details")
	ErrBadCode = errors.New("recovery code is wrong or already used")
)

// User is an account. RecoveryCode is set only when the code was just made;
// the database keeps a hash of it.
type User struct {
	ID           uuid.UUID
	DisplayName  string
	Kind         string // person or agent
	RecoveryCode string
}

type Users struct {
	db  *pgxpool.Pool
	key []byte
}

func NewUsers(db *pgxpool.Pool, secret string) *Users {
	return &Users{db: db, key: DeriveKey(secret, "first recovery code")}
}

// New makes a guest account and stores nothing. All of it travels in the
// session, so a crowd that only waits costs no writes. Kind is "person" or
// "agent".
func (u *Users) New(displayName, kind string) (User, error) {
	displayName = strings.TrimSpace(displayName)
	if displayName == "" || len(displayName) > 80 {
		return User{}, fmt.Errorf("%w: a name of 1 to 80 characters is required", ErrInvalid)
	}
	if kind != "person" && kind != "agent" {
		return User{}, fmt.Errorf("%w: account type must be person or agent", ErrInvalid)
	}
	id := uuid.New()
	return User{ID: id, DisplayName: displayName, Kind: kind, RecoveryCode: u.firstCode(id)}, nil
}

// firstCode can be worked out again when the account is saved.
func (u *Users) firstCode(id uuid.UUID) string {
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(mac(u.key, id.String()))[:26]
}

// Save stores the account of a session, if it is not stored yet. It is called
// once the one-time code is checked, before anything can be booked.
func (u *Users) Save(ctx context.Context, s Session) error {
	_, err := u.db.Exec(ctx, `INSERT INTO users (id, display_name, account_type, recovery_hash) VALUES ($1, $2, $3, $4)
		ON CONFLICT (id) DO NOTHING`, s.UserID, s.Name, s.Kind, hashCode(u.firstCode(s.UserID)))
	if err != nil {
		return fmt.Errorf("save user: %w", err)
	}
	return nil
}

// Recover opens the account a code belongs to and replaces the code, so each
// code works once.
func (u *Users) Recover(ctx context.Context, code string) (User, error) {
	user := User{RecoveryCode: rand.Text()}
	err := u.db.QueryRow(ctx, `UPDATE users SET recovery_hash = $2 WHERE recovery_hash = $1 RETURNING id, display_name, account_type`,
		hashCode(code), hashCode(user.RecoveryCode)).Scan(&user.ID, &user.DisplayName, &user.Kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrBadCode
	}
	if err != nil {
		return User{}, fmt.Errorf("recover user: %w", err)
	}
	return user, nil
}

// hashCode needs no salt or slow hash: a code has 128 random bits.
func hashCode(code string) []byte {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return sum[:]
}
