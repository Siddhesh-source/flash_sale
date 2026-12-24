package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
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
	RecoveryCode string
}

type Users struct{ db *pgxpool.Pool }

func NewUsers(db *pgxpool.Pool) *Users { return &Users{db: db} }

// Create makes a guest account. accountType is "person" or "agent".
//
// It does not wait until the account is on disk, because a crowd opening
// accounts would then keep every connection busy waiting. Postgres writes its
// log in order, so a booking that is on disk has its account there too. A
// crash of the database can lose accounts from the last moment, never ones
// that hold anything.
func (u *Users) Create(ctx context.Context, displayName, accountType string) (User, error) {
	displayName = strings.TrimSpace(displayName)
	if displayName == "" || len(displayName) > 80 {
		return User{}, fmt.Errorf("%w: a name of 1 to 80 characters is required", ErrInvalid)
	}
	if accountType != "person" && accountType != "agent" {
		return User{}, fmt.Errorf("%w: account type must be person or agent", ErrInvalid)
	}
	user := User{ID: uuid.New(), DisplayName: displayName, RecoveryCode: rand.Text()}
	_, err := u.db.Exec(ctx, `
		WITH quick AS (SELECT set_config('synchronous_commit', 'off', true)) -- for this statement only
		INSERT INTO users (id, display_name, account_type, recovery_hash) SELECT $1, $2, $3, $4 FROM quick`,
		user.ID, displayName, accountType, hashCode(user.RecoveryCode))
	if err != nil {
		return User{}, fmt.Errorf("create user: %w", err)
	}
	return user, nil
}

// Recover opens the account a code belongs to and replaces the code, so each
// code works once.
func (u *Users) Recover(ctx context.Context, code string) (User, error) {
	user := User{RecoveryCode: rand.Text()}
	err := u.db.QueryRow(ctx, `UPDATE users SET recovery_hash = $2 WHERE recovery_hash = $1 RETURNING id, display_name`,
		hashCode(code), hashCode(user.RecoveryCode)).Scan(&user.ID, &user.DisplayName)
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
