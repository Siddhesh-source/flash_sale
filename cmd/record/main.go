// Command record saves one rush, from its announcement to its chart, as a
// file that the static site plays back. It stores what the server sent, when
// it sent it, and nothing else.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/booking"
)

type message struct {
	MS    int64  `json:"ms"` // since the recording began
	Event string `json:"event"`
	Data  string `json:"data"`
}

type tape struct {
	StartedAtMS int64               `json:"started_at_ms"`
	Commit      string              `json:"commit"`
	Run         booking.Run         `json:"run"`
	NextAt      time.Time           `json:"next_at"`
	DoubleSell  *booking.DoubleSell `json:"double_sell"`
	Messages    []message           `json:"messages"`
}

func main() {
	log.SetFlags(0)
	server := flag.String("server", "http://127.0.0.1:8080", "a running server with rushes switched on")
	commit := flag.String("commit", "", "the commit the server was built from")
	out := flag.String("out", "site/recording.json", "where to save the recording")
	flag.Parse()
	if err := record(*server, *commit, *out); err != nil {
		log.Fatal(err)
	}
}

func record(server, commit, out string) error {
	if len(commit) < 7 {
		return errors.New("-commit is required: a recording must say which version it shows")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	t := tape{Commit: commit}
	log.Print("waiting for the next rush")
	for {
		if err := call(ctx, http.MethodGet, server+"/api/rush", nil, &t); err != nil {
			return err
		}
		if t.Run.Status == "scheduled" {
			break
		}
		time.Sleep(time.Second)
	}
	log.Printf("recording run %s", t.Run.ID)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/api/runs/"+t.Run.ID.String()+"/stream", nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("stream answered %d", res.StatusCode)
	}
	start := time.Now()
	t.StartedAtMS = start.UnixMilli()
	end := t.Run.ChartAt.Add(5 * time.Second)

	var event, proof string
	lines := bufio.NewScanner(res.Body)
	lines.Buffer(nil, 4<<20)
	for time.Now().Before(end) && lines.Scan() {
		if name, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
			event = name
		}
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		t.Messages = append(t.Messages, message{time.Since(start).Milliseconds(), event, data})
		if event == "proof" {
			proof = data
		}
		if event == "change" && t.DoubleSell == nil && time.Now().After(t.Run.OpensAt.Add(15*time.Second)) {
			if t.DoubleSell, err = doubleSell(ctx, server, t.Run.ID.String(), data); err != nil {
				return err
			}
		}
	}
	if err := lines.Err(); err != nil {
		return err
	}
	var last booking.Proof
	if err := json.Unmarshal([]byte(proof), &last); err != nil {
		return fmt.Errorf("the last results are not readable: %w", err)
	}
	log.Printf("%d messages, %+v", len(t.Messages), last)
	if last.Paid == 0 || t.DoubleSell == nil {
		return errors.New("too little happened to show")
	}
	body, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return os.WriteFile(out, append(body, '\n'), 0o644)
}

// doubleSell tries the berth of a ticket in this revision, if there is one.
func doubleSell(ctx context.Context, server, run, data string) (*booking.DoubleSell, error) {
	var rev booking.Revision
	if err := json.Unmarshal([]byte(data), &rev); err != nil {
		return nil, err
	}
	for _, c := range rev.Changes {
		if c.Kind != booking.Booked {
			continue
		}
		coach, seat, _ := strings.Cut(c.Berths[0], "-")
		number, err := strconv.Atoi(seat)
		if err != nil {
			return nil, err
		}
		var answer booking.DoubleSell
		err = call(ctx, http.MethodPost, server+"/api/runs/"+run+"/double-sell", map[string]any{"coach": coach, "number": number}, &answer)
		return &answer, err
	}
	return nil, nil
}

func call(ctx context.Context, method, url string, body, into any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", url, res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(into)
}
