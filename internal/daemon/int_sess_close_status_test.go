package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestIntSessCloseUsesFreshIdleWorkEvidenceWithoutAnAttestation(t *testing.T) {
	s, inv := intSessCloseEvidenceFixture(t)
	check := func(name, version string, force, allowed bool, code string) {
		t.Helper()
		intSessCheckCloseEvidence(t, s, inv.Sessions[0].ID, name, version, force, allowed, code)
	}
	current := sessionsPayloadFrom(s, t.Context(), *inv).Sessions[0].Closeability.Version
	check("fresh idle", current, false, true, "")
	check("changed reading", "stale", false, false, "close_not_proven")
	inv.Sessions[0].State = session.StateWorking
	blocked := sessionsPayloadFrom(s, t.Context(), *inv).Sessions[0].Closeability.Version
	check("outstanding work", blocked, false, false, "close_blocked")
	check("force after reading work", blocked, true, true, "")
	inv.Complete = false
	check("source failure", blocked, false, false, "close_inventory_unavailable")
}

func TestIntSessProcessOnlyRecoveryRequiresFreshEvidenceAndASecondDecision(t *testing.T) {
	s, inv := intSessCloseEvidenceFixture(t)
	row := &inv.Sessions[0]
	row.ID, row.Backend, row.ConversationID, row.State = "ttys004", "", "", session.StateUnknown
	current := sessionsPayloadFrom(s, t.Context(), *inv).Sessions[0].Closeability.Version
	for _, tc := range []struct {
		name, version  string
		force, allowed bool
		code           string
	}{
		{"first decision", current, false, false, "close_blocked"},
		{"confirmed recovery", current, true, true, ""},
		{"unversioned recovery", "", true, false, "close_not_proven"},
		{"changed process", "old-version", true, false, "close_not_proven"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			intSessCheckCloseEvidence(t, s, row.ID, tc.name, tc.version, tc.force, tc.allowed, tc.code)
		})
	}
	inv.ObservedAt = time.Now().Add(-time.Hour)
	intSessCheckCloseEvidence(t, s, row.ID, "stale process", current, true, false, "closeability_unknown")
}

// The status each rung of a close answers with (actions.go), and — which is
// the half that is easy to get wrong — whether a retry under the same
// Idempotency-Key is carried out again or answered with the first answer.
//
// A close types the assistant's own quit word into the session before it takes
// anything away, so the rungs that reached the terminal are kept: a retry of
// an unanswered iTerm2 close would put a second question on the same screen,
// which is exactly what the close this replaced did.
func TestIntSessEachCloseRefusalCarriesItsOwnStatusAndRetryRule(t *testing.T) {
	for _, c := range []struct {
		code   string
		status int
		// filed is whether an Idempotency-Key keeps this answer instead of
		// handing the request back to be carried out again.
		filed bool
	}{
		{"close_blocked", http.StatusConflict, false},
		{"closeability_unknown", http.StatusConflict, false},
		{"close_inventory_unavailable", http.StatusConflict, false},
		{"close_nothing_there", http.StatusNotFound, false},
		{"close_occupied", http.StatusConflict, false},
		{"close_unreadable", http.StatusConflict, false},
		{"close_assistant_running", http.StatusConflict, false},
		{"close_quit_refused", http.StatusBadGateway, true},
		{"close_unconfirmed", http.StatusBadGateway, true},
		{"close_needs_a_person", http.StatusBadGateway, true},
		{"close_failed", http.StatusInternalServerError, true},
	} {
		s := intSessNew(t)
		attempts := 0
		act := func() *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			req := intSessRequest(http.MethodPost, "/v1/sessions/%254/close", "{}", c.code)
			daemonports.SessionActionWrite(s.store, rec, req, 1024, nil, func(w http.ResponseWriter, _ []byte) {
				attempts++
				daemonports.WriteGuidanceSendRefusal(w, app.Refusal{Code: c.code, Detail: "Fixture close refusal"}, "")
			})
			return rec
		}
		got := act().Code
		if got != c.status {
			t.Errorf("%s: %d, want %d", c.code, got, c.status)
		}
		act()
		if filed := attempts == 1; filed != c.filed {
			t.Errorf("%s: kept by its key %v, want %v", c.code, filed, c.filed)
		}
	}
}

// The close route is given room for the whole ladder. The ordinary fifteen
// seconds is shorter than the word, the wait and the two signal rungs after
// it, so the route would have cut its own close off part way through.
func TestIntSessTheCloseRouteIsGivenRoomForTheWholeLadder(t *testing.T) {
	if daemonports.CloseBudget <= 15e9 {
		t.Fatalf("a close has %s, which is no more than an ordinary action", daemonports.CloseBudget)
	}
}

func TestIntSessUnknownWorkCanBeOverriddenOnlyAgainstAFreshOwnedTerminal(t *testing.T) {
	s, inv := intSessCloseEvidenceFixture(t)
	intSessBindSessions(s, func(rt *daemonports.SessionRuntime) {
		rt.FreshReading = func(context.Context) session.Inventory { return *inv }
		rt.Core.OwnOverlayOf = func(context.Context, []ownrecords.Live, []brokerstate.Record, []outboxsvc.Unreadable, error) (ownrecords.Own, error) {
			return ownrecords.Own{}, errors.New("fixture work records unavailable")
		}
	})
	id := inv.Sessions[0].ID
	inv.Sessions[0].ConversationID = ""
	current := sessionsPayloadFrom(s, t.Context(), *inv).Sessions[0].Closeability.Version
	intSessCheckCloseEvidence(t, s, id, "first decision", current, false, false, "close_blocked")
	intSessCheckCloseEvidence(t, s, id, "confirmed override", current, true, true, "")
	intSessCheckCloseEvidence(t, s, id, "changed evidence", "old", true, false, "close_not_proven")
	intSessCheckCloseEvidence(t, s, id, "no evidence version", "", true, false, "close_not_proven")
	inv.ObservedAt = time.Now().Add(-time.Hour)
	intSessCheckCloseEvidence(t, s, id, "failed inventory", current, true, false, "closeability_unknown")
}

func intSessCloseEvidenceFixture(t *testing.T) (*Server, *session.Inventory) {
	t.Helper()
	if ownrecords.ProcessStart(os.Getpid()).IsZero() {
		t.Skip("no observable process start on this platform")
	}
	s := intSessNew(t)
	inv := &session.Inventory{ObservedAt: time.Now(), Complete: true, Sessions: []session.Session{
		{ID: "%4", Assistant: session.AssistantClaude, Backend: session.BackendTmux, PID: os.Getpid(), TTY: "ttys004",
			ConversationID: "conv-quiet", State: session.StateIdle},
	}}
	intSessBindSessions(s, func(rt *daemonports.SessionRuntime) {
		rt.FreshReading = func(context.Context) session.Inventory { return *inv }
	})
	return s, inv
}

func intSessCheckCloseEvidence(t *testing.T, s *Server, id, name, version string, force, allowed bool, code string) {
	t.Helper()
	w := httptest.NewRecorder()
	_, got := s.sessionService().CloseEvidence(w, t.Context(), id, version, force)
	if got != allowed || intSessCodeOf(t, w) != code {
		t.Errorf("%s: allowed=%v, want %v, body=%s, want code %q", name, got, allowed, w.Body, code)
	}
}
