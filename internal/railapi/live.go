package railapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
	"github.com/google/uuid"
)

const (
	pollEvery  = 250 * time.Millisecond
	beatEvery  = 5 * time.Second
	maxCatchUp = 500  // revisions; a viewer further behind gets a new snapshot
	maxViewers = 2000 // on this server
)

var errTooManyViewers = newProblem(http.StatusServiceUnavailable, "too_many_viewers", "Too many people are watching. Try again in a moment.")

// feed reads each watched run from Postgres once, however many people watch
// it. It stops reading when the last viewer leaves.
type feed struct {
	store  *booking.Store
	closed context.Context
	close  context.CancelFunc

	mu      sync.Mutex
	viewers int
	watches map[uuid.UUID]*watch
}

func newFeed(store *booking.Store) *feed {
	f := &feed{store: store, watches: map[uuid.UUID]*watch{}}
	f.closed, f.close = context.WithCancel(context.Background())
	return f
}

// watch is what this server knows about one run. Revisions are kept in order
// without gaps, so each viewer needs only the number of the last one it sent.
type watch struct {
	run     uuid.UUID
	rush    bool
	viewers int
	stop    context.CancelFunc

	mu      sync.Mutex
	changed chan struct{} // closed and replaced when anything below changes
	log     []booking.Revision
	head    int64
	readAt  time.Time // last time Postgres answered
	proof   []byte    // JSON; null when it could not be read
}

func (f *feed) join(run uuid.UUID, head int64, rush bool) (*watch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.viewers >= maxViewers {
		return nil, errTooManyViewers
	}
	f.viewers++
	w := f.watches[run]
	if w == nil {
		ctx, stop := context.WithCancel(f.closed)
		w = &watch{run: run, rush: rush, stop: stop, head: head, readAt: time.Now(), changed: make(chan struct{})}
		f.watches[run] = w
		go w.follow(ctx, f.store)
	}
	w.viewers++
	return w, nil
}

func (f *feed) leave(w *watch) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.viewers--
	if w.viewers--; w.viewers == 0 {
		w.stop()
		delete(f.watches, w.run)
	}
}

// follow polls Postgres. A failed read is tried again; until one succeeds there
// are no heartbeats, so viewers know that what they see is old.
func (w *watch) follow(ctx context.Context, store *booking.Store) {
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for n := 0; ; n++ {
		read, cancel := context.WithTimeout(ctx, 3*time.Second)
		news, err := store.History(read, w.run, w.head, maxCatchUp) // only this goroutine writes head
		var proof []byte
		if w.rush && n%4 == 0 {
			proof = readProof(read, store, w.run)
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Error("follow run", "run", w.run, "error", err)
		}
		w.update(news, proof, err == nil)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func readProof(ctx context.Context, store *booking.Store, run uuid.UUID) []byte {
	proof, err := store.Proof(ctx, run)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("read proof", "run", run, "error", err)
		}
		return []byte("null")
	}
	body, err := json.Marshal(proof)
	if err != nil {
		return []byte("null")
	}
	return body
}

func (w *watch) update(news []booking.Revision, proof []byte, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ok {
		w.readAt = time.Now()
	}
	changed := false
	if len(news) > 0 {
		w.log = append(w.log, news...)
		if extra := len(w.log) - 2*maxCatchUp; extra > 0 {
			w.log = append([]booking.Revision(nil), w.log[extra:]...)
		}
		w.head = news[len(news)-1].Revision
		changed = true
	}
	if proof != nil && string(proof) != string(w.proof) {
		w.proof, changed = proof, true
	}
	if changed {
		close(w.changed)
		w.changed = make(chan struct{})
	}
}

// state is what a viewer at a given revision has not seen. complete is false if
// some of it is no longer, or not yet, kept here.
type state struct {
	news     []booking.Revision
	complete bool
	head     int64
	proof    []byte
	fresh    bool
	changed  <-chan struct{}
}

func (w *watch) since(cursor int64) state {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := state{head: w.head, proof: w.proof, fresh: time.Since(w.readAt) < beatEvery, changed: w.changed, complete: true}
	if cursor >= w.head {
		return s
	}
	first := w.head - int64(len(w.log)) + 1
	if cursor+1 < first {
		s.complete = false
		return s
	}
	s.news = w.log[cursor+1-first:]
	return s
}

// stream sends a run's grid and then every change to it, as server-sent
// events. A viewer who returns names the last revision it applied and gets
// what it missed, from Postgres if this server no longer has it.
func (a *API) stream(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	head, rush, err := a.bookings.Head(ctx, id)
	if err != nil {
		return err
	}
	watch, err := a.feed.join(id, head, rush)
	if err != nil {
		return err
	}
	defer a.feed.leave(watch)

	after := r.Header.Get("Last-Event-ID")
	if after == "" {
		after = r.URL.Query().Get("after")
	}
	cursor, err := strconv.ParseInt(after, 10, 64)
	known := err == nil && cursor >= 0 && cursor <= head && head-cursor <= maxCatchUp

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // a proxy must not hold events back
	out := http.NewResponseController(w)
	_ = out.SetReadDeadline(time.Time{}) // the server's limits are for short requests
	send := func(event string, id int64, body []byte) error {
		_ = out.SetWriteDeadline(time.Now().Add(10 * time.Second))
		line := "event: " + event + "\n"
		if id > 0 {
			line += fmt.Sprintf("id: %d\n", id)
		}
		if _, err := fmt.Fprintf(w, "%sdata: %s\n\n", line, body); err != nil {
			return err
		}
		return out.Flush()
	}

	var sentProof string
	beat := time.NewTicker(beatEvery)
	defer beat.Stop()
	for {
		now := watch.since(cursor)
		switch {
		case !known:
			snap, err := a.bookings.Snapshot(ctx, id)
			if err != nil {
				return hangUp(ctx, err)
			}
			body, err := json.Marshal(snap)
			if err != nil {
				return hangUp(ctx, err)
			}
			if send("snapshot", snap.Revision, body) != nil {
				return nil // the viewer has gone
			}
			cursor, known = snap.Revision, true
			continue
		case !now.complete:
			if now.news, err = a.bookings.History(ctx, id, cursor, maxCatchUp); err != nil {
				return hangUp(ctx, err)
			}
		}
		for _, rev := range now.news {
			body, err := json.Marshal(rev)
			if err != nil {
				return hangUp(ctx, err)
			}
			if send("change", rev.Revision, body) != nil {
				return nil
			}
			cursor = rev.Revision
		}
		if !now.complete {
			continue
		}
		if now.proof != nil && string(now.proof) != sentProof {
			if send("proof", 0, now.proof) != nil {
				return nil
			}
			sentProof = string(now.proof)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-a.feed.closed.Done():
			return nil
		case <-now.changed:
		case <-beat.C:
			// It names the latest revision, so a viewer can tell if it lost the last one.
			if now := watch.since(cursor); now.fresh {
				if send("beat", 0, fmt.Appendf(nil, `{"revision":%d}`, now.head)) != nil {
					return nil
				}
			}
		}
	}
}

// hangUp ends a stream that has begun, when no error can be sent any more. The
// viewer connects again.
func hangUp(ctx context.Context, err error) error {
	if ctx.Err() == nil {
		slog.ErrorContext(ctx, "stream", "error", err)
	}
	panic(http.ErrAbortHandler)
}
