package http

import (
	"context"
	"net/http"
	"testing"

	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/contract"
)

type MountSessions func(*testing.T, *Server) http.Handler

type testScreenAnswer struct {
	Screen struct {
		Text             *string                    `json:"text"`
		PromptSuggestion *contract.PromptSuggestion `json:"prompt_suggestion"`
	} `json:"screen"`
}

func RunAFullTerminalLaneLeavesAgentSessionsAlone(t *testing.T, mount MountSessions) {
	p := waitingPane("%4", "")
	s, _, local, _ := wholeServer(t, touchPane{p}, touchPane{p})
	h := mount(t, s)
	svc, err := s.CloudTerminalService()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < terminals.LaneLimit; i++ {
		release, err := svc.Lanes().Acquire(context.Background(), "filler-"+string(rune('a'+i)))
		if err != nil {
			t.Fatalf("filling slot %d: %v", i, err)
		}
		defer release()
	}
	rec := call{method: http.MethodPost, path: "/v1/sessions/%254/send", body: `{"text":"hello"}`,
		headers: map[string]string{"Authorization": "Bearer " + local, "Content-Type": "application/json"}}.do(h)
	if rec.Code != http.StatusOK {
		t.Fatalf("an Agent Session send with the terminal lane full: %d %s", rec.Code, rec.Body)
	}
}
