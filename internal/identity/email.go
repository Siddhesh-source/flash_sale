package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	ErrEmailCode     = errors.New("the code is wrong, used or too old")
	ErrTooManyEmails = errors.New("too many codes for this address")
)

const (
	emailCodeLife     = 10 * time.Minute
	emailCodeAttempts = 5
	emailCodesPerHour = 5
	allCodesPerHour   = 300 // so nobody can use us to write to the whole world
)

// address is stricter than the standard, so nothing in it can change a message.
var address = regexp.MustCompile("^[a-z0-9.!#$%&'*+/=?^_`{|}~-]{1,64}@[a-z0-9-]+(\\.[a-z0-9-]+)+$")

// EmailCode makes a code for an address. The code goes only into the message.
// The ID goes to the browser that asked. Whether the address has an account
// makes no difference here, so the answer cannot tell.
func (u *Users) EmailCode(ctx context.Context, email string) (id uuid.UUID, to, code string, err error) {
	to = strings.ToLower(strings.TrimSpace(email))
	if len(to) > 254 || !address.MatchString(to) {
		return uuid.Nil, "", "", fmt.Errorf("%w: that does not look like an email address", ErrInvalid)
	}
	if code, err = sixDigits(); err != nil {
		return uuid.Nil, "", "", err
	}
	id = uuid.New()
	err = pgx.BeginFunc(ctx, u.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('email code ' || $1, 0))`, to); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM email_codes WHERE created_at < now() - interval '1 day'`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO email_codes (id, email, code_hash, expires_at)
			SELECT $1, $2, $3, now() + make_interval(secs => $4)
			WHERE (SELECT count(*) FROM email_codes WHERE email = $2 AND created_at > now() - interval '1 hour') < $5
				AND (SELECT count(*) FROM email_codes WHERE created_at > now() - interval '1 hour') < $6`,
			id, to, u.hashEmailCode(id, code), emailCodeLife.Seconds(), emailCodesPerHour, allCodesPerHour)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrTooManyEmails
		}
		return err
	})
	if err != nil {
		return uuid.Nil, "", "", fmt.Errorf("make email code: %w", err)
	}
	return id, to, code, nil
}

// CheckEmailCode proves that someone reads the address. A code works once and
// allows five attempts.
func (u *Users) CheckEmailCode(ctx context.Context, id uuid.UUID, code string) (Person, error) {
	var email string
	var want []byte
	// Count the attempt before comparing, so parallel guesses all count.
	err := u.db.QueryRow(ctx, `UPDATE email_codes SET attempts = attempts + 1
		WHERE id = $1 AND used_at IS NULL AND expires_at > now() AND attempts < $2 RETURNING email, code_hash`,
		id, emailCodeAttempts).Scan(&email, &want)
	if errors.Is(err, pgx.ErrNoRows) {
		return Person{}, ErrEmailCode
	}
	if err != nil {
		return Person{}, fmt.Errorf("read email code: %w", err)
	}
	if subtle.ConstantTimeCompare(want, u.hashEmailCode(id, strings.TrimSpace(code))) != 1 {
		return Person{}, ErrEmailCode
	}
	tag, err := u.db.Exec(ctx, `UPDATE email_codes SET used_at = now() WHERE id = $1 AND used_at IS NULL`, id)
	if err != nil {
		return Person{}, fmt.Errorf("use email code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Person{}, ErrEmailCode
	}
	return Person{Provider: "email", Subject: email, Email: email, OwnsEmail: true}, nil
}

// hashEmailCode uses a key, because a million codes are soon tried.
func (u *Users) hashEmailCode(id uuid.UUID, code string) []byte {
	return mac(u.codeKey, id.String()+" "+code)
}

func sixDigits() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("make code: %w", err)
	}
	return fmt.Sprintf("%06d", n), nil
}
