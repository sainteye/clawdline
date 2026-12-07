package sessions

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// screenPath is GET /v1/sessions/{id}/screen.
//
// A regular screen read renews its lease with read access. A composer read
// naming a completed turn also checks operate access before requesting a model.
func screenPath(r *http.Request) (string, bool) {
	return daemonports.SessionVerbIs(r, "screen", http.MethodGet, http.MethodHead)
}

// screenWire is contract.Screen as it is sent. It exists for the three keys the
// generator cannot express: `text`, `lines` and `at` are absent until the first
// capture completes, and each has a real value that omitempty would drop — an
// empty screen, a screen of zero rows, and, in principle, a capture at the
// epoch. A pointer says absent; the zero value says the answer is zero. The
// outer fields shadow the embedded ones for encoding/json.
type screenWire struct {
	contract.Screen
	Text  *string `json:"text,omitempty"`
	Lines *int64  `json:"lines,omitempty"`
	At    *int64  `json:"at,omitempty"`
}

type screenAnswerWire struct {
	Screen screenWire `json:"screen"`
}

// sessionScreenRoute answers one session's live screen.
//
// **Reading it is the subscription.** There is no route that attaches a pipe
// and none that takes one off: this renews a thirty-second lease, and a lease
// nobody renews expires and takes the pipe with it.
//
// It never waits on a terminal. The answer comes out of what this daemon
// already holds and the capture happens behind it, so the first read of a
// session answers `pending` and the screen arrives a few milliseconds later on
// the `screen` event like every other one.
func (s *Service) sessionScreenRoute(w http.ResponseWriter, r *http.Request, id string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	item, err := s.runtime.FindForRead(ctx, id)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	if s.runtime.NoteView != nil {
		s.runtime.NoteView(item.ID, time.Now())
	}
	item.ExpectedStart = ownrecords.ProcessStart(item.PID)
	now := time.Now()
	if turn := r.URL.Query().Get("suggestion"); turn != "" {
		screen := wireScreen(app.ScreenReading{SessionID: item.ID, Backend: item.Backend,
			Channel: s.screens.Channel(item.Backend), Revision: app.ScreenUnreadable})
		if s.runtime.PromptSuggestion != nil && r.Method == http.MethodGet && httptransport.MaySend(r) && item.Observation.Freshness == session.FreshnessCurrent &&
			(cloud.ViaCloud(r.Context()) || r.Header.Get("X-Clawdline-Session-Composer") == "1") {
			screen.PromptSuggestion = s.runtime.PromptSuggestion(item, turn, now)
		}
		httptransport.WriteJSON(w, screenAnswerWire{Screen: screen})
		return
	}
	httptransport.WriteJSON(w, screenAnswerWire{Screen: wireScreen(s.screens.Read(item, now))})
}

// wireScreen says what it is looking at before it says what it saw.
//
// `backend` and `channel` are first in the contract because a screen with no
// backend named is the defect this exists to avoid, and `lines` is what came
// back rather than what was asked for — an alternate-screen program has no
// history to give and the payload must not imply otherwise.
func wireScreen(reading app.ScreenReading) screenWire {
	out := screenWire{Screen: contract.Screen{
		ID:            reading.SessionID,
		Backend:       contract.Backend(reading.Backend),
		Channel:       contract.ScreenChannel(reading.Channel),
		Revision:      reading.Revision,
		Readable:      reading.Readable,
		Pending:       reading.Pending(),
		WatchingUntil: reading.WatchingUntil.Unix(),
		Captures:      int64(reading.Captures),
		Signals:       int64(reading.Signals),
	}}
	out.PromptSuggestion = httptransport.WirePromptSuggestion(reading)
	if reading.Text != nil {
		text := *reading.Text
		out.Text = &text
		// The trailing newline a capture ends with is a terminator, not a row.
		// Counting it would report 26 lines for a 25-line screen, and this
		// number is the one place the payload says how much there actually was.
		body := strings.TrimSuffix(text, "\n")
		lines := int64(0)
		if body != "" {
			lines = int64(strings.Count(body, "\n") + 1)
		}
		out.Lines = &lines
	}
	if !reading.At.IsZero() {
		at := reading.At.Unix()
		out.At = &at
	}
	if reading.Channel == app.ScreenOnDemand {
		out.AskAgainAfterMs = int64(app.ScreenOnDemandFloor / time.Millisecond)
	}
	return out
}
