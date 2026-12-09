package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestComputerNotePersistsForALiveSession(t *testing.T) {
	const conv = "20000000-0000-4000-8000-0000000000c1"
	live := session.Session{ID: "pane-computer", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: conv, State: session.StateWorking, Label: "Computer test", PID: 7,
		Observation: session.Observation{ObservedAt: time.Now(), Freshness: session.FreshnessCurrent}}
	s := intProvPaneServer(t, &intProvPane{s: live})
	if _, err := settingsFile(s).Set(map[string]any{"orchestrator_agent_notify": false}); err != nil {
		t.Fatal(err)
	}
	s.broker.Host.Live = func(context.Context) []session.Session { return []session.Session{live} }
	local, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, token string, body map[string]string) *httptest.ResponseRecorder {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(string(data)))
		if method == http.MethodPost {
			req.Header.Set(intProvMachineHeader, token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", "create-computer-note")
		} else {
			req.AddCookie(&http.Cookie{Name: intProvSessionCookie, Value: token})
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, req)
		return w
	}
	const path = "/v1/work/v2/agent/human-interventions"
	created := do(http.MethodPost, path, machine, map[string]string{
		"source_conversation": conv, "target_session": "pane-computer", "kind": "computer",
		"title": "Take over the desktop", "summary": "A desktop dialog is open.",
		"action": "Review the dialog and hand back control.", "reason": "The dialog needs a decision.",
	})
	var answer struct {
		Note intProvHumanInterventionWire `json:"note"`
	}
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &answer) != nil ||
		answer.Note.ID == "" || answer.Note.Kind != "computer" || answer.Note.TargetConversation != conv {
		t.Fatalf("create computer Note: %d %s", created.Code, created.Body)
	}
	// The route records the notification in the same transaction, then runs
	// the effect asynchronously. Wait for its terminal state before closing SQLite.
	deadline := time.Now().Add(3 * time.Second)
	for {
		effects, err := s.store.Tasks.Outbox.Effects(t.Context(), outboxsvc.EffectHumanInterventionPush, answer.Note.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(effects) == 1 && effects[0].State == ledger.EffectDone {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("computer Note effect did not settle: %+v", effects)
		}
		time.Sleep(time.Millisecond)
	}
	listed := do(http.MethodGet, "/v1/work/v2/human-interventions/conversation:"+conv, local, nil)
	var page struct {
		Rows []intProvHumanInterventionWire `json:"rows"`
	}
	if listed.Code != http.StatusOK || json.Unmarshal(listed.Body.Bytes(), &page) != nil || len(page.Rows) != 1 ||
		page.Rows[0].ID != answer.Note.ID || page.Rows[0].Kind != "computer" {
		t.Fatalf("list computer Note: %d %s", listed.Code, listed.Body)
	}
}

type intProvHumanInterventionWire struct {
	ID                 string `json:"id"`
	Kind               string `json:"kind"`
	TargetConversation string `json:"target_conversation"`
}
