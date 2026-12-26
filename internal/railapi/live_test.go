package railapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/draw"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// churn holds and releases berths on a run until n changes were made.
func (a app) churn(run string, n int) {
	a.t.Helper()
	id := uuid.MustParse(run)
	users, err := a.store.Bots(a.t.Context(), n)
	require.NoError(a.t, err)
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, user := range users {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			from := rand.IntN(6)
			b, err := a.store.Hold(context.Background(), booking.HoldRequest{RunID: id, UserID: user, IdempotencyKey: uuid.NewString(),
				From: from, To: from + 1 + rand.IntN(6-from), Passengers: []booking.Passenger{{Name: "Test", Age: 30, Gender: "X"}, {Name: "Test", Age: 30, Gender: "X"}}})
			if errors.Is(err, booking.ErrNoBerths) || errors.Is(err, booking.ErrAlreadyBooked) ||
				errors.Is(err, booking.ErrAccountLimit) { // the bots of earlier runs of this test
				return
			}
			if !assert.NoError(a.t, err) || rand.IntN(3) == 0 {
				return
			}
			time.Sleep(time.Duration(rand.IntN(20)) * time.Millisecond)
			_, err = a.store.Release(context.Background(), b.ID, user)
			assert.NoError(a.t, err)
		})
	}
	wg.Wait()
}

// firstWrite is a buffer that tells when something was first written to it.
type firstWrite struct {
	text bytes.Buffer
	seen chan struct{}
	once sync.Once
}

func (f *firstWrite) Write(p []byte) (int, error) {
	defer f.once.Do(func() { close(f.seen) })
	return f.text.Write(p)
}

func (f *firstWrite) String() string { return f.text.String() }

// The page's own code must end with the grid that is in the database, also
// when events are lost or repeated, connections break, and the very last event
// never arrives.
func TestLiveGridMatchesTheDatabase(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node must be installed in CI")
		}
		t.Skip("node is not installed")
	}
	a := newApp(t)
	run := a.openRun()
	users, err := a.store.Bots(t.Context(), 1000)
	require.NoError(t, err)
	last, err := a.store.Hold(t.Context(), booking.HoldRequest{RunID: uuid.MustParse(run), UserID: users[999], IdempotencyKey: "last",
		From: 0, To: 1, Passengers: []booking.Passenger{{Name: "Last", Age: 30, Gender: "X"}}})
	require.NoError(t, err)
	server := httptest.NewServer(a)
	defer server.Close()

	const viewers = 3
	type viewer struct {
		in  io.WriteCloser
		out bytes.Buffer
		log firstWrite
		cmd *exec.Cmd
	}
	var watching [viewers]viewer
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	for i := range watching {
		v := &watching[i]
		v.cmd = exec.CommandContext(ctx, node, "testdata/follow.mjs", server.URL, run, fmt.Sprint(i*7919+17))
		v.log.seen = make(chan struct{})
		v.cmd.Stdout, v.cmd.Stderr = &v.out, &v.log
		v.in, err = v.cmd.StdinPipe()
		require.NoError(t, err)
		require.NoError(t, v.cmd.Start())
	}
	// Each writes to its log once it has the grid. Changes made before that
	// would arrive with the grid and could not get lost.
	for i := range watching {
		select {
		case <-watching[i].log.seen:
		case <-ctx.Done():
			t.Fatal("a viewer never got the grid")
		}
	}
	a.churn(run, 300)
	final, err := a.store.Snapshot(t.Context(), uuid.MustParse(run))
	require.NoError(t, err)
	for i := range watching {
		_, err := fmt.Fprintln(watching[i].in, final.Revision+1)
		require.NoError(t, err)
	}
	time.Sleep(500 * time.Millisecond)
	// One more change, which every viewer loses.
	_, err = a.store.Release(t.Context(), last.ID, last.UserID)
	require.NoError(t, err)
	final, err = a.store.Snapshot(t.Context(), uuid.MustParse(run))
	require.NoError(t, err)

	for i := range watching {
		v := &watching[i]
		require.NoError(t, v.cmd.Wait(), v.log.String())
		var got struct {
			Revision int64
			Berths   json.RawMessage
			Seen     struct {
				Opened, Lost, Repeated, Cut, Skipped int
				LostLast                             bool
			}
		}
		require.NoError(t, json.Unmarshal(v.out.Bytes(), &got), v.out.String())
		t.Logf("revision %d, %+v", got.Revision, got.Seen)
		assert.Equal(t, final.Revision, got.Revision)
		assert.JSONEq(t, string(final.Berths), string(got.Berths))
		assert.Zero(t, got.Seen.Skipped, "changes that the page missed without noticing")
		assert.Positive(t, got.Seen.Lost)
		assert.Positive(t, got.Seen.Repeated)
		assert.True(t, got.Seen.LostLast)
	}
}

// readStream returns the first n events as "name: data".
func readStream(t *testing.T, address string, n int) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	require.NoError(t, err)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var events []string
	name := ""
	for lines := bufio.NewScanner(res.Body); len(events) < n && lines.Scan(); {
		if v, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
			name = v
		}
		if v, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
			events = append(events, name+": "+v)
		}
	}
	require.Len(t, events, n)
	return events
}

func TestStreamResumesAndTellsNoSecrets(t *testing.T) {
	a := newApp(t)
	run := a.openRun()
	g := a.admittedGuest(run)
	b := a.book(run, g, "k")
	require.Equal(t, http.StatusCreated, b.status, b.body)
	a.call("POST", "/api/bookings/"+b.str("id")+"/release", g.token, nil)
	server := httptest.NewServer(a)
	defer server.Close()
	at := server.URL + "/api/runs/" + run + "/stream"

	assert.Contains(t, readStream(t, at, 1)[0], `snapshot: {"revision":2`)
	missed := readStream(t, at+"?after=0", 2)
	assert.Contains(t, missed[0], `change: {"revision":1`)
	assert.Contains(t, missed[0], `"kind":"held"`)
	assert.Contains(t, missed[1], `"kind":"released"`)
	for _, secret := range []string{b.str("id"), g.id, "Secret", "booking_id"} {
		assert.NotContains(t, strings.Join(missed, ""), secret)
	}
	assert.Contains(t, readStream(t, at+"?after=2", 1)[0], `beat: {"revision":2}`)
	assert.Contains(t, readStream(t, at+"?after=99", 1)[0], "snapshot", "a revision from the future is not believed")
	assertProblem(t, a.call("GET", "/api/runs/"+uuid.NewString()+"/stream", "", nil), http.StatusNotFound, "not_found")
}

// The page works out places by itself, so it must agree with the server.
func TestPageAndServerAgreeOnPlaces(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node must be installed in CI")
		}
		t.Skip("node is not installed")
	}
	seed := []byte("a seed of any length")
	print := draw.Fingerprint(seed)
	run := uuid.New()
	queue := waitingroom.Line{Epoch: 5, Seed: hex.EncodeToString(seed), Fingerprint: hex.EncodeToString(print[:]),
		Lanes: [draw.Lanes]waitingroom.Lane{{Drawn: 900_000, Late: 100, Line: 1000}, {Drawn: 50_000, Late: 10}, {Drawn: 7000}}}
	type place struct {
		State string `json:"state"`
		Ahead uint64 `json:"ahead"`
	}
	var tickets []string
	var want []place
	for i := range 400 {
		ticket := draw.Ticket{Run: run, User: uuid.New(), Epoch: 5, Lane: draw.Lane(i % draw.Lanes)}
		if i%5 == 0 {
			ticket.Late = uint32(i/40 + 1)
		}
		tickets = append(tickets, ticket.Sign([]byte("key")))
		lane := queue.Lanes[ticket.Lane]
		at := ticket.Place(seed, lane.Drawn)
		p := place{State: "due"}
		if at >= lane.Line {
			p = place{State: "queued", Ahead: at - lane.Line}
			p.Ahead += []uint64{0, 899_100, 899_100 + 50_010}[ticket.Lane]
		}
		want = append(want, p)
	}
	tickets = append(tickets, draw.Ticket{Run: run, User: uuid.New(), Epoch: 4}.Sign([]byte("key")))
	want = append(want, place{State: "due"}) // from a queue that was lost
	in, err := json.Marshal(map[string]any{"tickets": tickets, "queue": queue})
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), node, "testdata/locate.mjs")
	cmd.Stdin = bytes.NewReader(in)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var got struct {
		Places []place
		Fits   bool
	}
	require.NoError(t, json.Unmarshal(out, &got), string(out))
	assert.Equal(t, want, got.Places)
	assert.True(t, got.Fits)
}
