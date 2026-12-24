package waitingroom

import (
	"math"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newRoom(t *testing.T, rate float64, admission time.Duration) *Room {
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
	return New(rdb, rate, admission)
}

func join(t *testing.T, r *Room, run, user uuid.UUID, opens time.Time) Position {
	t.Helper()
	p, err := r.Join(t.Context(), run, user, opens, time.Now().Add(time.Hour))
	require.NoError(t, err)
	return p
}

func look(t *testing.T, r *Room, run, user uuid.UUID) Position {
	t.Helper()
	p, err := r.Position(t.Context(), run, user)
	require.NoError(t, err)
	return p
}

// Everyone who joins before opening draws a random place. If order mattered,
// the average place of the first half would be lower than the second half's.
func TestJoiningEarlyGivesNoAdvantage(t *testing.T) {
	const n = 2000
	r := newRoom(t, 0.001, time.Minute)
	run := uuid.New()
	users := make([]uuid.UUID, n)
	opens := time.Now().Add(time.Hour)
	for i := range users {
		users[i] = uuid.New()
		assert.Equal(t, Waiting, join(t, r, run, users[i], opens).State)
	}
	var first, second float64
	for i, u := range users {
		rank, err := r.rdb.ZRank(t.Context(), key(run, "places"), u.String()).Result()
		require.NoError(t, err)
		if i < n/2 {
			first += float64(rank)
		} else {
			second += float64(rank)
		}
	}
	gap := (second - first) / (n / 2)
	// For a random order the gap has mean 0 and this standard deviation.
	// Joining in order would give a gap of n/2, which is 39 of them.
	deviation := math.Sqrt(n * (n + 1) / 3.0 / n)
	t.Logf("average place differs by %.1f of %d, %.1f standard deviations", gap, n, gap/deviation)
	assert.Less(t, math.Abs(gap), 5*deviation)
}

func TestLineMovesAtTheRateAndLosesNobody(t *testing.T) {
	r := newRoom(t, 20, time.Minute)
	run := uuid.New()
	opens := time.Now().Add(400 * time.Millisecond)
	users := make([]uuid.UUID, 30)
	for i := range users {
		users[i] = uuid.New()
		join(t, r, run, users[i], opens)
	}
	admitted := func() (n int) {
		for _, u := range users {
			if look(t, r, run, u).State == Admitted {
				n++
			}
		}
		return n
	}
	assert.Zero(t, admitted(), "nobody before opening")
	time.Sleep(time.Until(opens.Add(500 * time.Millisecond)))
	// 10 people are due by now. Allow for a slow machine, not for a fast line.
	n := admitted()
	most := int(time.Since(opens).Seconds()*20) + 1
	assert.GreaterOrEqual(t, n, 10)
	assert.LessOrEqual(t, n, most)

	late := uuid.New()
	p := join(t, r, run, late, opens)
	assert.Equal(t, Queued, p.State)
	assert.Positive(t, p.Ahead, "someone who arrives after opening is behind")
	require.Eventually(t, func() bool { return admitted() == 30 && look(t, r, run, late).State == Admitted },
		5*time.Second, 50*time.Millisecond, "everyone gets in")
}

func TestQuietSpellDoesNotSaveUpAdmissions(t *testing.T) {
	r := newRoom(t, 10, time.Minute)
	run := uuid.New()
	opens := time.Now().Add(-time.Hour)
	join(t, r, run, uuid.New(), opens)
	time.Sleep(time.Second) // ten admissions' worth of quiet
	burst := make([]uuid.UUID, 50)
	for i := range burst {
		burst[i] = uuid.New()
		join(t, r, run, burst[i], opens)
	}
	in := 0
	for _, u := range burst {
		if look(t, r, run, u).State == Admitted {
			in++
		}
	}
	assert.Less(t, in, 10)
	require.Eventually(t, func() bool {
		in = 0
		for _, u := range burst {
			if look(t, r, run, u).State == Admitted {
				in++
			}
		}
		return in >= 10
	}, 3*time.Second, 50*time.Millisecond, "the line still moves")
}

func TestPlaceIsKeptAndAdmissionLapses(t *testing.T) {
	r := newRoom(t, 1000, 300*time.Millisecond)
	run, user, other := uuid.New(), uuid.New(), uuid.New()
	opens := time.Now().Add(-time.Minute)
	assert.Equal(t, Absent, look(t, r, run, user).State)
	join(t, r, run, user, opens)
	join(t, r, run, other, opens)
	require.Eventually(t, func() bool { return look(t, r, run, user).State == Admitted }, time.Second, 5*time.Millisecond)
	expires := look(t, r, run, user).ExpiresAt
	assert.Equal(t, expires, join(t, r, run, user, opens).ExpiresAt, "joining again does not extend the turn")

	time.Sleep(350 * time.Millisecond)
	assert.Equal(t, Lapsed, look(t, r, run, user).State)
	assert.Equal(t, Queued, join(t, r, run, user, opens).State, "a lapsed turn goes to the back")
	n, err := r.rdb.ZCard(t.Context(), key(run, "places")).Result()
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	require.Eventually(t, func() bool { return look(t, r, run, user).State == Admitted }, time.Second, 5*time.Millisecond)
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
	assert.True(t, look(t, r, run, user).Verified)
	assert.False(t, look(t, r, run, uuid.New()).Verified)
	assert.ErrorIs(t, r.CheckCode(t.Context(), run, user, code, closes), ErrNoCode, "a code works once")
}

func TestLostRedisIsReported(t *testing.T) {
	r := New(redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1}), 1, time.Minute)
	_, err := r.Position(t.Context(), uuid.New(), uuid.New())
	assert.ErrorIs(t, err, ErrUnavailable)
}
