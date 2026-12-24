// Package waitingroom decides who may try to book, and when.
//
// It lives entirely in Redis. If Redis is lost the queue is lost and people
// join again; bookings that already exist do not depend on it.
package waitingroom

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

var (
	ErrUnavailable = errors.New("waiting room unavailable")
	ErrWrongCode   = errors.New("wrong code")
	ErrNoCode      = errors.New("code expired, used up or never requested")
)

// State is where someone stands in the queue for one run.
type State string

const (
	Absent   State = "absent"   // has not joined
	Waiting  State = "waiting"  // joined; the run has not opened
	Queued   State = "queued"   // open; behind the line
	Admitted State = "admitted" // may book until ExpiresAt
	Lapsed   State = "lapsed"   // did not book in time; may join again
)

type Position struct {
	State     State
	Ahead     int       // when queued
	ExpiresAt time.Time // when admitted
	Verified  bool      // has passed the one-time code check
}

const (
	codeLife     = 5 * time.Minute
	codeAttempts = 5
)

//go:embed queue.lua
var queueSource string

var queueScript = redis.NewScript(queueSource)

type Room struct {
	rdb       *redis.Client
	rate      float64       // people admitted per second
	admission time.Duration // time to book once admitted
}

func New(rdb *redis.Client, rate float64, admission time.Duration) *Room {
	return &Room{rdb: rdb, rate: rate, admission: admission}
}

func key(run uuid.UUID, name string) string { return "{run:" + run.String() + "}:" + name }

// Join takes a place, or returns the one this user already has. A place given
// before opening is random, so arriving early is no advantage.
func (r *Room) Join(ctx context.Context, run, user uuid.UUID, opensAt, closesAt time.Time) (Position, error) {
	place, err := rand.Int(rand.Reader, big.NewInt(1<<52))
	if err != nil {
		return Position{}, fmt.Errorf("draw place: %w", err)
	}
	return r.call(ctx, run, user, "join", opensAt.UnixMilli(), place.String(), closesAt.Add(time.Hour).UnixMilli())
}

func (r *Room) Position(ctx context.Context, run, user uuid.UUID) (Position, error) {
	return r.call(ctx, run, user, "look")
}

func (r *Room) call(ctx context.Context, run, user uuid.UUID, action string, extra ...any) (Position, error) {
	args := append([]any{action, user.String(), r.rate, r.admission.Milliseconds()}, extra...)
	keys := []string{key(run, "places"), key(run, "admitted"), key(run, "meta")}
	reply, err := queueScript.Run(ctx, r.rdb, keys, args...).Slice()
	if err != nil {
		return Position{}, unavailable(err)
	}
	state, ok1 := reply[0].(string)
	ahead, ok2 := reply[1].(int64)
	expires, ok3 := reply[2].(int64)
	if !ok1 || !ok2 || !ok3 {
		return Position{}, fmt.Errorf("waiting room: unexpected reply %v", reply)
	}
	p := Position{State: State(state), Ahead: int(ahead)}
	if p.State == Admitted {
		p.ExpiresAt = time.UnixMilli(expires)
	}
	verified, err := r.rdb.Exists(ctx, key(run, "verified:"+user.String())).Result()
	if err != nil {
		return Position{}, unavailable(err)
	}
	p.Verified = verified == 1
	return p, nil
}

// SendCode makes a one-time code. This sandbox sends no messages, so the
// caller shows the code on screen and says that it is simulated.
func (r *Room) SendCode(ctx context.Context, run, user uuid.UUID) (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("make code: %w", err)
	}
	code := fmt.Sprintf("%06d", n)
	k := key(run, "code:"+user.String())
	_, err = r.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Del(ctx, k)
		p.HSet(ctx, k, "code", code)
		p.Expire(ctx, k, codeLife)
		return nil
	})
	if err != nil {
		return "", unavailable(err)
	}
	return code, nil
}

// CheckCode verifies a code. Each code allows five attempts.
func (r *Room) CheckCode(ctx context.Context, run, user uuid.UUID, given string, closesAt time.Time) error {
	k := key(run, "code:"+user.String())
	want, err := r.rdb.HGet(ctx, k, "code").Result()
	if errors.Is(err, redis.Nil) {
		return ErrNoCode
	}
	if err != nil {
		return unavailable(err)
	}
	// Count the attempt before comparing, so parallel guesses all count.
	var attempts *redis.IntCmd
	_, err = r.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		attempts = p.HIncrBy(ctx, k, "attempts", 1)
		p.ExpireNX(ctx, k, codeLife) // in case the code expired just now
		return nil
	})
	if err != nil {
		return unavailable(err)
	}
	if attempts.Val() > codeAttempts {
		return ErrNoCode
	}
	if subtle.ConstantTimeCompare([]byte(want), []byte(given)) != 1 {
		return ErrWrongCode
	}
	_, err = r.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		verified := key(run, "verified:"+user.String())
		p.Set(ctx, verified, 1, 0)
		p.ExpireAt(ctx, verified, closesAt.Add(time.Hour))
		p.Del(ctx, k)
		return nil
	})
	return unavailable(err)
}

func unavailable(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
