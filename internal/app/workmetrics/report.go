// Package workmetrics summarizes durable evidence for a cohort of Bot requests.
package workmetrics

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
)

const Path = "/v1/usage/bot-work"

type Reader func(context.Context, Window, time.Time, contract.UpdateStatus) (Report, error)

type Window struct {
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
}

func ParseWindow(q url.Values, now time.Time) (Window, error) {
	invalid := errors.New("invalid work metrics window")
	for key, values := range q {
		if len(values) != 1 || (key != "days" && key != "since" && key != "until") {
			return Window{}, invalid
		}
	}
	now = now.UTC()
	if q.Has("since") {
		if q.Has("days") {
			return Window{}, invalid
		}
		from, err := time.Parse(time.RFC3339, q.Get("since"))
		if err != nil {
			return Window{}, invalid
		}
		to := now
		if q.Has("until") {
			to, err = time.Parse(time.RFC3339, q.Get("until"))
		}
		if err != nil || !from.Before(to) || to.After(now) || from.Year() < 1 {
			return Window{}, invalid
		}
		return Window{from.UTC(), to.UTC()}, nil
	}
	if q.Has("until") {
		return Window{}, invalid
	}
	days := 7
	if q.Has("days") {
		var err error
		days, err = strconv.Atoi(q.Get("days"))
		maxDays := (now.Unix() - time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).Unix()) / (24 * 60 * 60)
		if err != nil || days < 1 || int64(days) > maxDays {
			return Window{}, invalid
		}
	}
	return Window{now.AddDate(0, 0, -days), now}, nil
}

// Ref keeps independent identities in their original scopes. It is internal
// evidence and never sent in the aggregate response.
type Ref struct {
	Kind, ID, MachineID, BotID string
}

func Named(kind, id string) Ref       { return Ref{Kind: kind, ID: id} }
func Exchange(machine, id string) Ref { return Ref{Kind: "exchange", ID: id, MachineID: machine} }

type Start struct {
	Ref
	At time.Time
}

type Commit struct{ Repository, SHA string }

type Landing struct {
	Commit
	RecordedAt time.Time
	Verified   bool
}

type Stage struct {
	Samples       int      `json:"samples"`
	MedianSeconds *float64 `json:"median_seconds"`
}

type Report struct {
	Window
	ObservedAt    time.Time `json:"observed_at"`
	Requests      int       `json:"requests"`
	Handoffs      int       `json:"observed_handoffs"`
	Interruptions int       `json:"observed_interruptions"`
	Main          Stage     `json:"time_to_main"`
	Dev           Stage     `json:"time_to_dev"`
}

type Graph struct {
	Starts    []Start
	Links     map[Ref][]Ref
	Handoffs  map[Ref]time.Time
	Attention map[Ref]map[Ref]time.Time
	Landings  map[Ref][]Landing
}

func NewGraph() *Graph {
	return &Graph{
		Links: map[Ref][]Ref{}, Handoffs: map[Ref]time.Time{},
		Attention: map[Ref]map[Ref]time.Time{}, Landings: map[Ref][]Landing{},
	}
}

func (g *Graph) Link(from, to Ref) {
	if from.ID != "" && to.ID != "" {
		g.Links[from] = append(g.Links[from], to)
	}
}

func (g *Graph) AddAttention(owner, event Ref, at time.Time) {
	if owner.ID == "" || event.ID == "" {
		return
	}
	if g.Attention[owner] == nil {
		g.Attention[owner] = map[Ref]time.Time{}
	}
	old := g.Attention[owner][event]
	if old.IsZero() || (!at.IsZero() && at.Before(old)) {
		g.Attention[owner][event] = at
	}
}

// Resolve returns dated observations for this landing and the local dev
// install. A zero timestamp means that observation is unavailable.
type Resolve func(Landing) (main, dev time.Time)

func (g *Graph) Report(ctx context.Context, window Window, now time.Time, resolve Resolve) (Report, error) {
	out := Report{Window: window, ObservedAt: now}
	handoffs, interruptions := map[Ref]bool{}, map[Ref]bool{}
	var main, dev []float64
	for _, start := range g.Starts {
		if start.At.Before(window.Since) || !start.At.Before(window.Until) {
			continue
		}
		out.Requests++
		seen := map[Ref]bool{start.Ref: true}
		queue := []Ref{start.Ref}
		var firstMain, firstDev time.Time
		for i := 0; i < len(queue); i++ {
			ref := queue[i]
			if err := ctx.Err(); err != nil {
				return Report{}, err
			}
			if at, ok := g.Handoffs[ref]; ok && inObservation(at, start.At, now) {
				handoffs[ref] = true
			}
			for event, at := range g.Attention[ref] {
				if inObservation(at, start.At, now) {
					interruptions[event] = true
				}
			}
			for _, landing := range g.Landings[ref] {
				if !inObservation(landing.RecordedAt, start.At, now) {
					continue
				}
				m, d := resolve(landing)
				firstMain = earlierObservation(firstMain, m, start.At, now)
				firstDev = earlierObservation(firstDev, d, start.At, now)
			}
			for _, next := range g.Links[ref] {
				if !seen[next] {
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
		if !firstMain.IsZero() {
			main = append(main, elapsedSeconds(start.At, firstMain))
		}
		if !firstDev.IsZero() {
			dev = append(dev, elapsedSeconds(start.At, firstDev))
		}
	}
	out.Handoffs, out.Interruptions = len(handoffs), len(interruptions)
	out.Main, out.Dev = summarize(main), summarize(dev)
	return out, ctx.Err()
}

// Some receipts store whole Unix seconds. Two events in the same second
// cannot be ordered from those timestamps alone.
func inObservation(at, start, now time.Time) bool {
	return !at.IsZero() && !at.Before(start.Truncate(time.Second)) && !at.After(now)
}

func earlierObservation(old, at, start, now time.Time) time.Time {
	if inObservation(at, start, now) && (old.IsZero() || at.Before(old)) {
		return at
	}
	return old
}

func elapsedSeconds(start, end time.Time) float64 {
	return max(0, float64(end.Unix()-start.Unix())+float64(end.Nanosecond()-start.Nanosecond())/1e9)
}

func summarize(samples []float64) Stage {
	if len(samples) == 0 {
		return Stage{}
	}
	slices.Sort(samples)
	n := len(samples)
	median := (samples[(n-1)/2] + samples[n/2]) / 2
	return Stage{Samples: n, MedianSeconds: &median}
}
