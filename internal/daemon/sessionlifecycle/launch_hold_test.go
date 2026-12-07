package sessionlifecycle

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func launchFixture(t *testing.T, becomeAt int) (*Service, http.HandlerFunc, *int, *int) {
	t.Helper()
	svc := New()
	reads, writes := 0, 0
	actions := testActions{read: func(context.Context) session.Inventory {
		reads++
		row := session.Session{ID: "%0", Backend: session.BackendTmux, State: session.StateIdle}
		if becomeAt > 0 && reads >= becomeAt {
			row.Assistant = session.AssistantClaude
		}
		return session.Inventory{Complete: true, Sessions: []session.Session{row}}
	}}
	svc.BindRuntime(httptransport.SessionLifecycleRuntime{Actions: func() httptransport.SessionLifecycleActions {
		return actions
	}})
	handler := guardedSessionRoute(svc, func(w http.ResponseWriter, r *http.Request) {
		row, err := actions.Find(r.Context(), "%0")
		if err != nil || !row.IsAssistant() {
			t.Fatalf("write reached a shell: %+v %v", row, err)
		}
		writes++
		w.WriteHeader(http.StatusOK)
	})
	return svc, handler, &reads, &writes
}

func postSend(handler http.Handler) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, localRequest(http.MethodPost, "/v1/sessions/%250/send", `{"text":"hello"}`))
	return w
}

func TestAMessageToAJustStartedSessionWaitsForItsAssistant(t *testing.T) {
	svc, handler, reads, writes := launchFixture(t, 4)
	svc.NoteLaunch("%0")
	if w := postSend(handler); w.Code != http.StatusOK || *writes != 1 || *reads < 4 {
		t.Fatalf("starting session: %d %s, reads %d, writes %d", w.Code, w.Body, *reads, *writes)
	}
}

func TestAShellNobodyJustLaunchedIsStillRefusedAtOnce(t *testing.T) {
	_, handler, reads, writes := launchFixture(t, 4)
	w := postSend(handler)
	if w.Code != http.StatusConflict || codeOf(t, w) != "not_an_agent_session" || *reads != 1 || *writes != 0 {
		t.Fatalf("unheld shell: %d %s, reads %d, writes %d", w.Code, w.Body, *reads, *writes)
	}
}

func TestALaunchThatNeverBecomesAnAssistantIsRefusedWhenItsWindowCloses(t *testing.T) {
	svc, handler, reads, writes := launchFixture(t, 0)
	svc.launches.until["%0"] = time.Now().Add(400 * time.Millisecond)
	w := postSend(handler)
	if w.Code != http.StatusConflict || codeOf(t, w) != "not_an_agent_session" || *reads < 2 || *writes != 0 {
		t.Fatalf("expired launch: %d %s, reads %d, writes %d", w.Code, w.Body, *reads, *writes)
	}
}

// The record forgets the launch remembered longest ago past its bound.
func TestLaunchHoldsForgetTheOldestPastTheirBound(t *testing.T) {
	clock := time.Unix(1_800_000_000, 0)
	h := &launchHolds{until: map[string]time.Time{}, now: func() time.Time { return clock }}
	for i := 0; i <= httptransport.MaxLaunchHoldRows; i++ {
		h.opened("%" + string(rune('A'+i%26)) + strings.Repeat("x", i/26))
		clock = clock.Add(time.Millisecond)
	}
	if len(h.until) != httptransport.MaxLaunchHoldRows {
		t.Fatalf("remembered %d launches", len(h.until))
	}
	if h.remaining("%A") != 0 {
		t.Fatal("the oldest launch is still remembered")
	}
	clock = clock.Add(httptransport.LaunchHoldSecondsLimit * time.Second)
	if h.remaining("%B") != 0 {
		t.Fatal("a launch is remembered after its window")
	}
}
