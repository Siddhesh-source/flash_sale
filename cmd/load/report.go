package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Times sums up a set of durations, in milliseconds.
type Times struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_ms"`
	P99 float64 `json:"p99_ms"`
	Max float64 `json:"max_ms"`
}

func summary(d []time.Duration) Times {
	if len(d) == 0 {
		return Times{}
	}
	slices.Sort(d)
	// The smallest value that at least this share of the samples do not exceed.
	at := func(share float64) float64 {
		i := max(0, int(math.Ceil(share*float64(len(d))))-1)
		return math.Round(float64(d[i].Microseconds())/100) / 10
	}
	return Times{N: len(d), P50: at(0.50), P99: at(0.99), Max: at(1)}
}

func (t Times) String() string {
	return fmt.Sprintf("p50 %.1f ms, p99 %.1f ms, max %.1f ms, of %d", t.P50, t.P99, t.Max, t.N)
}

func (c *crowd) result() Result {
	r := Result{People: c.people, Bots: c.bots, Coaches: c.coaches, Requests: c.requests.Load(), Failed: c.failed.Load(),
		Ends: c.ends, PeopleHeld: c.peopleHeld, BotsHeld: c.botsHeld, Tickets: c.tickets, BotTickets: c.botTickets, Early: c.early,
		Looks: c.polls.Load(), StatusFetches: c.fetches.Load(), Join: summary(c.joins),
		Hold: summary(c.holds), Refusal: summary(c.refusals), Status: summary(c.looks)}
	if !c.soldOut.IsZero() {
		r.SoldOutAfter = c.soldOut.Sub(c.opens).Seconds()
	}
	for _, what := range slices.Sorted(maps.Keys(c.problems)) {
		if len(r.Problems) == 10 {
			break
		}
		r.Problems = append(r.Problems, fmt.Sprintf("%d x %s", c.problems[what], what))
	}
	return r
}

func (r Result) print(w io.Writer) {
	line := func(format string, args ...any) { _, _ = fmt.Fprintf(w, format+"\n", args...) }
	target := func(name string, met bool, got string) {
		mark := "MET    "
		if !met {
			mark = "NOT MET"
		}
		line("%s  %-46s %s", mark, name, got)
	}
	line("")
	line("%d requests in %.0f s, first refusal %.1f s after opening", r.Requests, r.Seconds, r.SoldOutAfter)
	for _, end := range slices.Sorted(maps.Keys(r.Ends)) {
		line("  %6d  %s", r.Ends[end], end)
	}
	for _, p := range r.Problems {
		line("  problem: %s", p)
	}
	line("%d tickets, %d of them before opening; bots got %d", r.Tickets, r.Early, r.BotTickets)
	line("%d looks at the status, %d reached the server", r.Looks, r.StatusFetches)
	line("berths went to %d of %d people and %d of %d bots", r.PeopleHeld, r.People, r.BotsHeld, r.Bots)
	line("join:    %s", r.Join)
	line("refusal: %s", r.Refusal)
	line("status:  %s", r.Status)
	line("")
	target("berths sold twice: 0", r.Audit.DoubleSold == 0, fmt.Sprint(r.Audit.DoubleSold))
	target("payments without a place: 0", r.Unplaced == 0, fmt.Sprintf("%d of %d", r.Unplaced, r.Paid))
	answered := 100 * float64(r.Requests-r.Failed) / float64(max(r.Requests, 1))
	target("requests answered: 99.9%", answered >= 99.9, fmt.Sprintf("%.3f%%, %d failed", answered, r.Failed))
	target("hold P99: under 500 ms", r.Hold.N > 0 && r.Hold.P99 < 500, r.Hold.String())
	target("webhook reply P99: under 1 s", r.Webhooks > 0 && r.WebhookP99 < 1000, fmt.Sprintf("at most %g ms, of %g", r.WebhookP99, r.Webhooks))
	target("capture to ticket P99: under 5 s", r.Ticket.N > 0 && r.Ticket.P99 < 5000, r.Ticket.String())
	target("deadline to berth free P99: under 5 s", r.Release.N > 0 && r.Release.P99 < 5000, r.Release.String())
}

// buckets is the server's own histogram of webhook replies: how many took at
// most each number of seconds.
type buckets map[float64]float64

func webhookTimes(ctx context.Context, metrics string) (buckets, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metrics, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read metrics: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	out := buckets{}
	for lines := bufio.NewScanner(res.Body); lines.Scan(); {
		labels, ok := strings.CutPrefix(lines.Text(), "http_request_duration_seconds_bucket{")
		if !ok || !strings.Contains(labels, `route="/webhooks/{provider}"`) {
			continue
		}
		_, rest, _ := strings.Cut(labels, `le="`)
		le, count, _ := strings.Cut(rest, `"} `)
		limit, err1 := strconv.ParseFloat(le, 64) // reads +Inf too
		n, err2 := strconv.ParseFloat(count, 64)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("metrics line is not readable: %s", lines.Text())
		}
		out[limit] = n
	}
	return out, nil
}

// since returns the bucket that holds the 99th percentile of replies after
// earlier, in milliseconds, and how many replies there were.
func (b buckets) since(earlier buckets) (p99, count float64) {
	limits := slices.Sorted(maps.Keys(b))
	if len(limits) == 0 {
		return 0, 0
	}
	last := limits[len(limits)-1]
	count = b[last] - earlier[last]
	for _, limit := range limits {
		if b[limit]-earlier[limit] >= 0.99*count {
			// JSON has no infinity, and anything beyond the last bucket misses the target.
			return math.Min(limit, 3600) * 1000, count
		}
	}
	return 0, count
}
