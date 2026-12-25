// Package waitingroom decides who may try to book, and when.
//
// Joining gives a signed ticket, and package draw gives every ticket a place.
// Redis only counts tickets and moves the line, so a million people waiting
// take no more room than ten. If Redis is lost the queue starts again and
// people rejoin; bookings that already exist do not depend on it.
package waitingroom

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/draw"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/identity"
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
	Ahead     uint64    // when queued
	BooksFrom time.Time // when admitted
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

// Rules are the limits of a room.
type Rules struct {
	Rate            float64       // people admitted per second, to all runs together
	Turn            time.Duration // time to book once admitted
	Pause           time.Duration // start of a turn in which nobody can book, so that speed wins nothing
	FrontPerAddress int           // tickets of one address before the rest go a lane back
}

type Room struct {
	rdb             *redis.Client
	rules           Rules
	tickets, places []byte
	busy, shared    string // keys that all runs share
}

func New(rdb *redis.Client, rules Rules, secret string) *Room {
	name := "queues:" + hex.EncodeToString(identity.DeriveKey(secret, "queues")[:8])
	return &Room{rdb: rdb, rules: rules, busy: name + ":busy", shared: name + ":shared",
		tickets: identity.DeriveKey(secret, "queue ticket"), places: identity.DeriveKey(secret, "draw")}
}

func key(run uuid.UUID, name string) string { return "{run:" + run.String() + "}:" + name }

// seed decides the draw for a run. It follows from the secret and the run, so
// it is fixed before anyone joins.
func (r *Room) seed(run uuid.UUID) []byte {
	h := hmac.New(sha256.New, r.places)
	h.Write(run[:])
	return h.Sum(nil)
}

// Join gives a ticket. address is a hash of where the request came from. A guest
// costs nothing to make, so guests start one lane behind people who signed in.
func (r *Room) Join(ctx context.Context, run, user uuid.UUID, guest bool, address string, opensAt, closesAt time.Time) (string, error) {
	epoch, err := rand.Int(rand.Reader, big.NewInt(math.MaxUint32))
	if err != nil {
		return "", fmt.Errorf("start queue: %w", err)
	}
	from, first := "from:", draw.Front
	if guest {
		from, first = "guests:", draw.Middle
	}
	got, err := r.call(ctx, 3, []string{key(run, "meta"), r.busy, r.shared, key(run, from+address)}, "join", r.rules.Rate, opensAt.UnixMilli(),
		epoch.Int64()+1, closesAt.Add(time.Hour).UnixMilli(), r.rules.FrontPerAddress, int(first))
	if err != nil {
		return "", err
	}
	return draw.Ticket{Run: run, User: user, Epoch: uint32(got[0]), Lane: draw.Lane(got[1]), Late: uint32(got[2])}.Sign(r.tickets), nil
}

// Lane is one part of the queue: how many tickets were drawn and came late,
// and how many places from the front have had their turn.
type Lane struct {
	Drawn uint64 `json:"drawn"`
	Late  uint64 `json:"late"`
	Line  uint64 `json:"line"`
}

// Line is the whole queue of a run. It is public: with it, anyone can work out
// the place of a ticket they hold.
type Line struct {
	Epoch       uint32           `json:"epoch"` // 0 until someone joins
	Fingerprint string           `json:"fingerprint"`
	Seed        string           `json:"seed,omitempty"` // once booking is open
	Lanes       [draw.Lanes]Lane `json:"lanes"`
	PerSecond   int64            `json:"per_second"` // how fast the line moves now
}

// Waiting reports whether anyone has a ticket whose turn has not come.
func (l Line) Waiting() bool {
	return slices.ContainsFunc(l.Lanes[:], func(l Lane) bool { return l.Line < l.Drawn+l.Late })
}

func (r *Room) Line(ctx context.Context, run uuid.UUID) (Line, error) {
	print := draw.Fingerprint(r.seed(run))
	line := Line{Fingerprint: hex.EncodeToString(print[:])}
	got, err := r.call(ctx, 12, []string{key(run, "meta"), r.busy, r.shared}, "look", r.rules.Rate)
	if err != nil || got == nil {
		return line, err
	}
	line.Epoch = uint32(got[0])
	for i := range line.Lanes {
		n := got[3+3*i:]
		line.Lanes[i] = Lane{Drawn: uint64(n[0]), Late: uint64(n[1]), Line: uint64(n[2])}
	}
	line.PerSecond = got[2]
	if got[1] == 1 {
		line.Seed = hex.EncodeToString(r.seed(run))
	}
	return line, nil
}

// Enter takes the turn of a ticket if its place has come up.
func (r *Room) Enter(ctx context.Context, run, user uuid.UUID, text string) (Position, error) {
	ticket, err := draw.Open(r.tickets, text)
	if err != nil || ticket.Run != run || ticket.User != user {
		return r.Turn(ctx, run, user)
	}
	line, err := r.Line(ctx, run)
	if err != nil {
		return Position{}, err
	}
	if line.Epoch != ticket.Epoch {
		return Position{State: Absent}, nil
	}
	if line.Seed == "" {
		return Position{State: Waiting}, nil
	}
	lane := line.Lanes[ticket.Lane]
	place := ticket.Place(r.seed(run), lane.Drawn)
	if place >= lane.Line {
		return Position{State: Queued, Ahead: place - lane.Line}, nil
	}
	_, err = r.call(ctx, 3, []string{key(run, "meta"), r.busy, r.shared, key(run, "turn:"+user.String())}, "turn", r.rules.Rate,
		fmt.Sprintf("%d:%d", ticket.Lane, ticket.Late), r.rules.Turn.Milliseconds())
	if err != nil {
		return Position{}, err
	}
	p, err := r.Turn(ctx, run, user)
	if p.State == Absent {
		p.State = Queued // too many came at once; next time
	}
	return p, err
}

// Turn returns the turn a user has taken, if any.
func (r *Room) Turn(ctx context.Context, run, user uuid.UUID) (Position, error) {
	got, err := r.rdb.MGet(ctx, key(run, "turn:"+user.String()), key(run, "verified:"+user.String())).Result()
	if err != nil {
		return Position{}, unavailable(err)
	}
	p := Position{State: Absent, Verified: got[1] != nil}
	turn, ok := got[0].(string)
	if !ok {
		return p, nil
	}
	_, ends, _ := strings.Cut(turn, " ")
	ms, err := strconv.ParseInt(ends, 10, 64)
	if err != nil {
		return Position{}, fmt.Errorf("waiting room: unexpected turn %q", turn)
	}
	p.State, p.ExpiresAt = Admitted, time.UnixMilli(ms)
	p.BooksFrom = p.ExpiresAt.Add(r.rules.Pause - r.rules.Turn)
	if !time.Now().Before(p.ExpiresAt) {
		p.State = Lapsed
	}
	return p, nil
}

// call runs the script. It returns nil if the run has no queue yet.
func (r *Room) call(ctx context.Context, want int, keys []string, args ...any) ([]int64, error) {
	got, err := queueScript.Run(ctx, r.rdb, keys, args...).Int64Slice()
	if err != nil {
		return nil, unavailable(err)
	}
	if len(got) == 1 && got[0] == 0 {
		return nil, nil
	}
	if len(got) != want {
		return nil, fmt.Errorf("waiting room: unexpected reply %v", got)
	}
	return got, nil
}

// CodeSent reports whether a code was made at least this long ago and still
// works.
func (r *Room) CodeSent(ctx context.Context, run, user uuid.UUID, ago time.Duration) (bool, error) {
	left, err := r.rdb.PTTL(ctx, key(run, "code:"+user.String())).Result()
	if err != nil {
		return false, unavailable(err)
	}
	return left > 0 && left <= codeLife-ago, nil
}

// SendCode makes a one-time code. The caller sends it, or shows it on screen and
// says that it is simulated.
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
