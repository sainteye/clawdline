package sessions

import (
	"sort"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// workingClockDriftSeconds is how far one turn's start may wander between two
// readings and still be the same turn. The start is worked out as the moment
// the line was read less the clock drawn in it, and both are whole seconds
// read at slightly different moments, so one turn's start reads a second or
// two either way from one reading to the next. A new turn starts from zero,
// which is further from the last one than this.
const workingClockDriftSeconds = 5

// workingClock keeps each working session's turn start steady, so that it
// can be compared: a start that wandered by a second on every reading would be
// a change on every reading, which is what it exists to stop.
//
// A turn is told from the next by its clock going back, not by its start
// moving. The line is the screen as last drawn, and a provider stops redrawing
// its clock while a tool runs: on the running daemon (2026-10-09) one line read
// "12m 18s" for six readings over 30 seconds, so a start worked out from it
// moved five seconds a reading and was a new `working_since` every other one —
// 285 changes in 20 minutes, more row changes than the clock it replaced.
type workingClock struct {
	mu     sync.Mutex
	starts map[string]turnStart
}

// turnStart is one working session's turn as last read: when it began, and
// the clock its line showed then.
type turnStart struct {
	at, elapsed int64
}

// since is when the turn a working line reports began, in unix seconds, or 0
// when the line carries no clock or was not read at a known moment.
func (c *workingClock) since(id, line string, at time.Time) int64 {
	_, _, elapsed, ok := session.ElapsedSpan(line)
	if !ok || at.IsZero() {
		return 0
	}
	start := at.Unix() - int64(elapsed)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.starts == nil {
		c.starts = map[string]turnStart{}
	}
	held, ok := c.starts[id]
	if !ok || int64(elapsed) < held.elapsed {
		// The first reading of a turn, or a clock that went back: a new turn.
		c.starts[id] = turnStart{at: start, elapsed: int64(elapsed)}
		return start
	}
	// The same turn. A line whose clock stood still while it was read again
	// puts the start later than it was, so a start only ever moves earlier,
	// and then only by more than reading jitter.
	if start < held.at-workingClockDriftSeconds {
		held.at = start
	}
	held.elapsed = int64(elapsed)
	c.starts[id] = held
	return held.at
}

// keep forgets every session that is not working in this list. The map holds
// at most one entry per row of the last list, and a session that stopped and
// started again begins a new turn.
func (c *workingClock) keep(rows []httptransport.SessionRowWire) {
	c.mu.Lock()
	defer c.mu.Unlock()
	working := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.WorkingSince != 0 {
			working[row.ID] = true
		}
	}
	for id := range c.starts {
		if !working[id] {
			delete(c.starts, id)
		}
	}
}

// sourceComplete is whether this reading answers for one row's own source.
//
// A backend no source here speaks for falls back to the whole reading, which
// is what this said for every row before it could tell them apart.
func scanSources(sources map[string]bool, gaps []session.Gap, disabled map[string]string) []contract.ScanSource {
	if len(sources) == 0 && len(disabled) == 0 {
		return nil
	}
	names := make([]string, 0, len(sources)+len(disabled))
	for name := range sources {
		names = append(names, name)
	}
	for name := range disabled {
		if _, asked := sources[name]; !asked {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := make([]contract.ScanSource, 0, len(names))
	for _, name := range names {
		row := contract.ScanSource{Source: name, Complete: sources[name], Gaps: scanGaps(name, gaps)}
		if why, off := disabled[name]; off {
			row.Complete = false
			row.Disabled = contract.ScanSourceDisabled(why)
		}
		out = append(out, row)
	}
	return out
}

// scanGaps is what one source could not read, in the order the source met it.
//
// It travels even when the source is complete again, because a sealed gap is
// still a window on this person's screen that will not open — and until this
// was on the wire the only way to find out was to ask iTerm2 by hand, which is
// how the window that made every row on this machine read `unknown` was found
// in the first place.
func scanGaps(source string, gaps []session.Gap) []contract.ScanGap {
	out := []contract.ScanGap{}
	for _, g := range gaps {
		if g.Source != source {
			continue
		}
		out = append(out, contract.ScanGap{
			Scope:    g.Scope,
			ID:       g.ID,
			Detail:   g.Detail,
			Sealed:   g.Sealed,
			SealedBy: g.SealedBy,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// recordsBudget is what this daemon's own records are given to answer in.
//
// Two seconds, and they are SQLite reads of files on this machine: the whole
// overlay measured in single-digit milliseconds, so this is a bound on a
// pathology, not a schedule.
