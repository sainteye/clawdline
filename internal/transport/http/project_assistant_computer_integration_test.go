package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestComputerNotePersistsForALiveSession(t *testing.T) {
	const conv = "20000000-0000-4000-8000-0000000000c1"
	live := session.Session{ID: "pane-computer", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: conv, State: session.StateWorking, Label: "Computer test", PID: 7,
		Observation: session.Observation{ObservedAt: time.Now(), Freshness: session.FreshnessCurrent}}
	s := paneServer(t, &pane{s: live})
	s.broker.Live = func(context.Context) []session.Session { return []session.Session{live} }
	s.cfg = config.Config{Dir: t.TempDir(), Port: 7757}
	local, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, token string, body map[string]string) *httptest.ResponseRecorder {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(string(data)))
		if method == http.MethodPost {
			req.Header.Set(machineHeader, token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", "create-computer-note")
		} else {
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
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
		Note humanInterventionWire `json:"note"`
	}
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &answer) != nil ||
		answer.Note.ID == "" || answer.Note.Kind != "computer" || answer.Note.TargetConversation != conv {
		t.Fatalf("create computer Note: %d %s", created.Code, created.Body)
	}
	listed := do(http.MethodGet, "/v1/work/v2/human-interventions/conversation:"+conv, local, nil)
	var page struct {
		Rows []humanInterventionWire `json:"rows"`
	}
	if listed.Code != http.StatusOK || json.Unmarshal(listed.Body.Bytes(), &page) != nil || len(page.Rows) != 1 ||
		page.Rows[0].ID != answer.Note.ID || page.Rows[0].Kind != "computer" {
		t.Fatalf("list computer Note: %d %s", listed.Code, listed.Body)
	}
}
