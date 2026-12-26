package waitingroom

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/draw"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newRoom(t *testing.T, rate float64, turn time.Duration) *Room {
	t.Helper()
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_REDIS_URL must be set in CI")
		}
		t.Skip("TEST_REDIS_URL not set")
	}
	opts, err := redis.ParseURL(url)
	require.NoError(t, err)
	rdb := redis.NewClient(opts)
	t.Cleanup(func() { _ = rdb.Close() })
	return New(rdb, Rules{Rate: rate, Turn: turn, FrontPerAddress: 4}, uuid.NewString()) // a budget of its own
}

// guest is someone in the queue, by default from an address of their own.
type guest struct {
	user   uuid.UUID
	ticket string
}

func join(t *testing.T, r *Room, run uuid.UUID, opens time.Time, address ...string) guest {
	t.Helper()
	g := guest{user: uuid.New()}
	if address == nil {
		address = []string{g.user.String()}
	}
	var err error
	g.ticket, err = r.Join(t.Context(), run, g.user, false, address[0], opens, time.Now().Add(time.Hour))
	require.NoError(t, err)
	return g
}

func enter(t *testing.T, r *Room, run uuid.UUID, g guest) Position {
	t.Helper()
	p, err := r.Enter(t.Context(), run, g.user, g.ticket)
	require.NoError(t, err)
	return p
}

func admitted(t *testing.T, r *Room, run uuid.UUID, all []guest) (n int) {
	t.Helper()
	for _, g := range all {
		if enter(t, r, run, g).State == Admitted {
			n++
		}
	}
	return n
}

// The fingerprint is out before anyone joins. The seed appears at opening, fits
// the fingerprint, and gives everyone the place the server uses.
func TestTheDrawCanBeChecked(t *testing.T) {
	r := newRoom(t, 0.001, time.Minute)
	run := uuid.New()
	before, err := r.Line(t.Context(), run)
	require.NoError(t, err)
	assert.Len(t, before.Fingerprint, 64)
	opens := time.Now().Add(2 * time.Second) // a busy machine needs a while for the joins
	all := make([]guest, 50)
	for i := range all {
		all[i] = join(t, r, run, opens)
		assert.Equal(t, Waiting, enter(t, r, run, all[i]).State)
	}
	line, err := r.Line(t.Context(), run)
	require.NoError(t, err)
	assert.Empty(t, line.Seed, "the draw is secret until opening")
	time.Sleep(time.Until(opens))

	line, err = r.Line(t.Context(), run)
	require.NoError(t, err)
	assert.Equal(t, before.Fingerprint, line.Fingerprint)
	seed, err := hex.DecodeString(line.Seed)
	require.NoError(t, err)
	print := draw.Fingerprint(seed)
	assert.Equal(t, line.Fingerprint, hex.EncodeToString(print[:]))
	assert.EqualValues(t, 50, line.Lanes[draw.Front].Drawn)
	for _, g := range all {
		ticket, err := draw.Open(r.tickets, g.ticket)
		require.NoError(t, err)
		assert.Equal(t, ticket.Place(seed, 50), enter(t, r, run, g).Ahead)
	}
}

func TestLineMovesAtTheRateAndLosesNobody(t *testing.T) {
	r := newRoom(t, 20, time.Minute)
	run := uuid.New()
	opens := time.Now().Add(2 * time.Second) // a busy machine needs a while for the joins
	all := make([]guest, 30)
	for i := range all {
		all[i] = join(t, r, run, opens)
	}
	assert.Zero(t, admitted(t, r, run, all), "nobody before opening")
	time.Sleep(time.Until(opens.Add(500 * time.Millisecond)))
	line, err := r.Line(t.Context(), run)
	require.NoError(t, err)
	most := uint64(time.Since(opens).Seconds()*20) + 1
	assert.GreaterOrEqual(t, line.Lanes[0].Line, uint64(9))
	assert.LessOrEqual(t, line.Lanes[0].Line, most)

	late := join(t, r, run, opens)
	p := enter(t, r, run, late)
	assert.Equal(t, Queued, p.State)
	assert.Positive(t, p.Ahead, "someone who arrives after opening is behind")
	require.Eventually(t, func() bool { return admitted(t, r, run, all) == 30 && enter(t, r, run, late).State == Admitted },
		5*time.Second, 50*time.Millisecond, "everyone gets in")
}

func TestQuietSpellDoesNotSaveUpAdmissions(t *testing.T) {
	r := newRoom(t, 10, time.Minute)
	run := uuid.New()
	opens := time.Now().Add(-time.Hour)
	join(t, r, run, opens)
	time.Sleep(2 * time.Second) // twenty turns pass, and one person waits
	_, err := r.Line(t.Context(), run)
	require.NoError(t, err)
	burst := make([]guest, 50)
	for i := range burst {
		burst[i] = join(t, r, run, opens)
	}
	line, err := r.Line(t.Context(), run)
	require.NoError(t, err)
	assert.Less(t, line.Lanes[0].Line, uint64(15))
	require.Eventually(t, func() bool {
		later, err := r.Line(t.Context(), run)
		return err == nil && later.Lanes[0].Line >= line.Lanes[0].Line+5
	}, 3*time.Second, 50*time.Millisecond, "the line still moves")
}

// A long quiet spell is no different. The first arrival ends it.
func TestLongQuietSpellDoesNotSaveUpAdmissions(t *testing.T) {
	r := newRoom(t, 10, time.Minute)
	run := uuid.New()
	opens := time.Now().Add(-time.Hour)
	for range 50 {
		join(t, r, run, opens)
	}
	line, err := r.Line(t.Context(), run)
	require.NoError(t, err)
	assert.Less(t, line.Lanes[0].Line, uint64(20))
}

// Every run with people waiting gets the same part of one budget, and what a
// quiet run leaves goes to the busy ones.
func TestRunsShareOneBudget(t *testing.T) {
	const budget = 100
	r := newRoom(t, budget, time.Minute)
	opens := time.Now().Add(-time.Hour)
	runs := make([]uuid.UUID, 5)
	for i := range runs {
		runs[i] = uuid.New()
		join(t, r, runs[i], opens)
		require.NoError(t, r.rdb.HSet(t.Context(), key(runs[i], "meta"), "late0", 1000).Err())
	}
	lines := func() (all [5]uint64) {
		for i, run := range runs {
			line, err := r.Line(t.Context(), run)
			require.NoError(t, err)
			all[i] = line.Lanes[0].Line
		}
		return all
	}
	// looks lets the lines move for a while, as waiting pages do.
	looks := func(d time.Duration) (moved [5]uint64, took float64) {
		before, start := lines(), time.Now()
		for time.Since(start) < d {
			time.Sleep(20 * time.Millisecond)
			lines()
		}
		after := lines()
		for i := range after {
			moved[i] = after[i] - before[i]
		}
		return moved, time.Since(start).Seconds()
	}
	moved, took := looks(2 * time.Second)
	total := uint64(0)
	for _, n := range moved {
		total += n
		assert.InDelta(t, budget*took/5, n, 5, "an equal part")
	}
	assert.InDelta(t, budget*took, total, 20, "one budget, however many runs")

	for _, run := range runs[1:] { // everyone else has had their turn
		require.NoError(t, r.rdb.HSet(t.Context(), key(run, "meta"), "line0", 1000).Err())
	}
	lines()
	moved, took = looks(time.Second)
	assert.InDelta(t, budget*took, moved[0], 15, "the busy run gets all of it")
}

// Turns are what costs the server work, so they have one budget as well.
func TestTurnsShareOneBudget(t *testing.T) {
	r := newRoom(t, 10, time.Minute)
	opens := time.Now().Add(-time.Hour)
	in := 0
	for range 40 { // one person for each train, all at once
		run := uuid.New()
		g := join(t, r, run, opens)
		require.NoError(t, r.rdb.HSet(t.Context(), key(run, "meta"), "line0", 1).Err())
		if enter(t, r, run, g).State == Admitted {
			in++
		}
	}
	assert.InDelta(t, 20, in, 5)
}

// The first four tickets of an address are in front. The rest wait until the
// front lane is empty, and then get in.
func TestCrowdedAddressWaitsBehind(t *testing.T) {
	r := newRoom(t, 20, time.Minute)
	run := uuid.New()
	opens := time.Now().Add(300 * time.Millisecond)
	var people, bots []guest
	for range 10 {
		bots = append(bots, join(t, r, run, opens, "one address"))
	}
	for range 10 {
		people = append(people, join(t, r, run, opens))
	}
	line, err := r.Line(t.Context(), run)
	require.NoError(t, err)
	assert.Equal(t, [draw.Lanes]Lane{{Drawn: 14}, {Drawn: 6}}, line.Lanes)
	require.Eventually(t, func() bool {
		in := admitted(t, r, run, bots[4:])
		if in > 0 {
			assert.Equal(t, 10, admitted(t, r, run, people), "nobody passes the front lane")
		}
		return in == 6
	}, 5*time.Second, 20*time.Millisecond)
}

// Making guests is free, so they never pass anyone who signed in, and they use
// up none of the front places of their network. Among guests, a crowded address
// waits behind the others, or bots would win by making many guests.
func TestGuestsWaitBehindAccounts(t *testing.T) {
	r := newRoom(t, 20, time.Minute)
	run, opens := uuid.New(), time.Now().Add(300*time.Millisecond)
	var guests, accounts []guest
	for i := range 21 {
		g, address := guest{user: uuid.New()}, "one address"
		if i == 20 {
			address = "another"
		}
		var err error
		g.ticket, err = r.Join(t.Context(), run, g.user, true, address, opens, time.Now().Add(time.Hour))
		require.NoError(t, err)
		guests = append(guests, g)
	}
	for range 4 {
		accounts = append(accounts, join(t, r, run, opens, "one address"))
	}
	line, err := r.Line(t.Context(), run)
	require.NoError(t, err)
	assert.Equal(t, [draw.Lanes]Lane{{Drawn: 4}, {Drawn: 5}, {Drawn: 16}}, line.Lanes)
	require.Eventually(t, func() bool {
		in := admitted(t, r, run, guests)
		if in > 0 {
			assert.Equal(t, 4, admitted(t, r, run, accounts), "accounts go first")
		}
		if admitted(t, r, run, guests[4:20]) > 0 {
			assert.Equal(t, 1, admitted(t, r, run, guests[20:]), "the crowd goes last")
		}
		return in == 21
	}, 5*time.Second, 20*time.Millisecond)
}

func TestTurnIsTakenOnceAndLapses(t *testing.T) {
	r := newRoom(t, 1000, 300*time.Millisecond)
	run := uuid.New()
	opens := time.Now().Add(-time.Minute)
	g := join(t, r, run, opens)
	require.Eventually(t, func() bool { return enter(t, r, run, g).State == Admitted }, time.Second, 5*time.Millisecond)
	ends := enter(t, r, run, g).ExpiresAt
	assert.Equal(t, ends, enter(t, r, run, g).ExpiresAt, "asking again does not extend the turn")
	time.Sleep(350 * time.Millisecond)
	assert.Equal(t, Lapsed, enter(t, r, run, g).State)

	again, err := r.Join(t.Context(), run, g.user, false, "a", opens, time.Now().Add(time.Hour))
	require.NoError(t, err)
	g.ticket = again
	require.Eventually(t, func() bool { return enter(t, r, run, g).State == Admitted }, time.Second, 5*time.Millisecond, "a new ticket gives a new turn")
}

// People whose places have passed can come back all at once.
func TestReturningCrowdIsLetInSlowly(t *testing.T) {
	r := newRoom(t, 10, time.Minute)
	run := uuid.New()
	opens := time.Now().Add(-time.Hour)
	all := make([]guest, 40)
	for i := range all {
		all[i] = join(t, r, run, opens)
	}
	require.NoError(t, r.rdb.HSet(t.Context(), key(run, "meta"), "line0", 40).Err())
	assert.InDelta(t, 20, admitted(t, r, run, all), 5)
}

// Once most people have left, those who remain must not wait for empty places.
func TestLineHurriesPastEmptyPlaces(t *testing.T) {
	r := newRoom(t, 10, time.Minute)
	run := uuid.New()
	opens := time.Now().Add(-time.Hour)
	join(t, r, run, opens)
	speed := func(taken int, ago time.Duration) int64 {
		require.NoError(t, r.rdb.HSet(t.Context(), key(run, "meta"), "late0", 1_000_000, "taken", taken,
			"step_at", time.Now().Add(-ago).UnixMilli()).Err())
		line, err := r.Line(t.Context(), run)
		require.NoError(t, err)
		return line.PerSecond
	}
	assert.EqualValues(t, 10, speed(0, 5*time.Second), "too early to tell")
	assert.EqualValues(t, 20, speed(0, 10*time.Second))
	assert.EqualValues(t, 40, speed(20, 10*time.Second))
	assert.EqualValues(t, 40, speed(80, 10*time.Second), "enough turns are taken")
	assert.EqualValues(t, 20, speed(140, 10*time.Second), "too many")
	require.NoError(t, r.rdb.HSet(t.Context(), key(run, "meta"), "line0", 1_000_000).Err())
	assert.EqualValues(t, 10, speed(0, 10*time.Second), "nobody is waiting")
}

func TestTicketsAreForOnePersonAndOneQueue(t *testing.T) {
	r := newRoom(t, 1000, time.Minute)
	run, other := uuid.New(), uuid.New()
	opens := time.Now().Add(-time.Minute)
	g, thief := join(t, r, run, opens), join(t, r, other, opens)
	time.Sleep(20 * time.Millisecond)
	for name, p := range map[string]Position{
		"someone else's ticket": enter(t, r, run, guest{uuid.New(), g.ticket}),
		"another run's ticket":  enter(t, r, run, thief),
		"no ticket":             enter(t, r, run, guest{user: g.user}),
	} {
		assert.Equal(t, Absent, p.State, name)
	}
	// The queue is lost, and a new one starts.
	require.NoError(t, r.rdb.Del(t.Context(), key(run, "meta")).Err())
	assert.Equal(t, Absent, enter(t, r, run, g).State)
	join(t, r, run, opens)
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, Absent, enter(t, r, run, g).State, "a ticket of the lost queue")
}

func turn(t *testing.T, r *Room, run, user uuid.UUID) Position {
	t.Helper()
	p, err := r.Turn(t.Context(), run, user)
	require.NoError(t, err)
	return p
}

func TestOneTimeCode(t *testing.T) {
	r := newRoom(t, 1, time.Minute)
	run, user := uuid.New(), uuid.New()
	closes := time.Now().Add(time.Hour)
	assert.ErrorIs(t, r.CheckCode(t.Context(), run, user, "000000", closes), ErrNoCode)

	code, err := r.SendCode(t.Context(), run, user)
	require.NoError(t, err)
	for range codeAttempts {
		assert.ErrorIs(t, r.CheckCode(t.Context(), run, user, "wrong", closes), ErrWrongCode)
	}
	assert.ErrorIs(t, r.CheckCode(t.Context(), run, user, code, closes), ErrNoCode, "guesses are used up")

	code, err = r.SendCode(t.Context(), run, user)
	require.NoError(t, err)
	require.NoError(t, r.CheckCode(t.Context(), run, user, code, closes))
	assert.True(t, turn(t, r, run, user).Verified)
	assert.False(t, turn(t, r, run, uuid.New()).Verified)
	assert.ErrorIs(t, r.CheckCode(t.Context(), run, user, code, closes), ErrNoCode, "a code works once")
}

func TestLostRedisIsReported(t *testing.T) {
	r := New(redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1}), Rules{Rate: 1, Turn: time.Minute, FrontPerAddress: 4}, "secret")
	_, err := r.Turn(t.Context(), uuid.New(), uuid.New())
	assert.ErrorIs(t, err, ErrUnavailable)
	_, err = r.Line(t.Context(), uuid.New())
	assert.ErrorIs(t, err, ErrUnavailable)
}

// When Redis was slow to answer a new connection, go-redis 9.5.1 gave replies to
// the wrong callers (CVE-2025-29923). Here that is someone else's turn.
func TestSlowRedisNeverAnswersForSomeoneElse(t *testing.T) {
	var listen net.ListenConfig
	server, err := listen.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = server.Close() }()
	go func() {
		for n := 0; ; n++ {
			conn, err := server.Accept()
			if err != nil {
				return
			}
			go echo(conn, n < 5)
		}
	}()
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr().String(), ReadTimeout: 50 * time.Millisecond, MaxRetries: -1, PoolSize: 1})
	defer func() { _ = rdb.Close() }()
	answered := 0
	for i := range 20 {
		asked := fmt.Sprint("key", i)
		if got, err := rdb.Get(t.Context(), asked).Result(); err == nil {
			assert.Equal(t, asked, got)
			answered++
		}
		time.Sleep(20 * time.Millisecond)
	}
	assert.Positive(t, answered)
}

// echo answers GET with the key itself. When slow, it is late with the replies
// that set a connection up.
func echo(conn net.Conn, slow bool) {
	defer func() { _ = conn.Close() }()
	in := bufio.NewReader(conn)
	line := func() string {
		text, _ := in.ReadString('\n')
		return strings.TrimSpace(text)
	}
	for {
		var n int
		if _, err := fmt.Sscanf(line(), "*%d", &n); err != nil {
			return
		}
		args := make([]string, n)
		for i := range args {
			line() // the length
			args[i] = line()
		}
		reply := "+OK\r\n"
		switch strings.ToLower(args[0]) {
		case "hello":
			reply = "-ERR unknown command\r\n"
		case "client":
			if slow {
				time.Sleep(70 * time.Millisecond)
			}
		case "get":
			reply = "+" + args[1] + "\r\n"
		}
		if _, err := conn.Write([]byte(reply)); err != nil {
			return
		}
	}
}
