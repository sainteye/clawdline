package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestIntSessNewCodexInfoShowsModelWithoutTranscript(t *testing.T) {
	screen, err := os.ReadFile("../domain/session/testdata/menu-codex-composer.txt")
	if err != nil {
		t.Fatal(err)
	}
	p := &intSessPane{s: session.Session{ID: "%19", Backend: session.BackendTmux,
		Assistant: session.AssistantCodex, State: session.StateIdle}, screen: string(screen)}
	s := intSessPaneServer(t, p)
	for _, parts := range []string{"summary", "all"} {
		req := httptest.NewRequest("GET", "/v1/sessions/%2519/info?parts="+parts, nil)
		rec := httptest.NewRecorder()
		s.intSessReadRoute(rec, req)
		var reply struct {
			Info struct {
				Session struct {
					Model  string `json:"model"`
					Effort string `json:"effort"`
				} `json:"session"`
				Usage   any `json:"usage"`
				Context any `json:"context"`
			} `json:"info"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 || reply.Info.Session.Model != "gpt-5.6-sol" || reply.Info.Session.Effort != "high" || reply.Info.Usage != nil || reply.Info.Context != nil {
			t.Fatalf("new session info: %d %s", rec.Code, rec.Body.String())
		}
	}
}

func TestIntSessClaudeInfoCarriesLiveStatusEffortWithoutATranscript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".claude", "statusline-cache")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session-test-effort.json"), []byte(`{"effort":{"level":"high"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &intSessPane{s: session.Session{ID: "%19", Backend: session.BackendTmux,
		Assistant: session.AssistantClaude, ConversationID: "test-effort", State: session.StateIdle}}
	s := intSessPaneServerWithHome(t, p, home)
	for _, parts := range []string{"summary", "all"} {
		rec := httptest.NewRecorder()
		s.intSessReadRoute(rec, httptest.NewRequest("GET", "/v1/sessions/%2519/info?parts="+parts, nil))
		var reply struct {
			Info struct {
				Session struct {
					Effort string `json:"effort"`
				} `json:"session"`
			} `json:"info"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 || reply.Info.Session.Effort != "high" {
			t.Fatalf("Claude effort: %d %s", rec.Code, rec.Body.String())
		}
	}
}

func TestIntSessSessionInfoReportsTheWholeProviderFileSize(t *testing.T) {
	for _, assistant := range []session.Assistant{session.AssistantCodex, session.AssistantClaude} {
		t.Run(string(assistant), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
			conversation := "10000000-0000-4000-8000-000000000001"
			p := &intSessPane{s: session.Session{ID: "%19", Backend: session.BackendTmux,
				Assistant: assistant, ConversationID: conversation, CWD: home, State: session.StateIdle}}
			s := intSessPaneServerWithHome(t, p, home)
			path := transcript.ClaudePath(home, home, conversation)
			if assistant == session.AssistantCodex {
				path = filepath.Join(home, ".codex", "sessions", "rollout-"+conversation+".jsonl")
			}
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			data := []byte("{}\n")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			for _, parts := range []string{"summary", "all"} {
				rec := httptest.NewRecorder()
				s.intSessReadRoute(rec, httptest.NewRequest("GET", "/v1/sessions/%2519/info?parts="+parts, nil))
				var reply contract.SessionInfoReply
				if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
					t.Fatal(err)
				}
				if rec.Code != 200 || reply.Info.Record == nil || reply.Info.Record.Bytes != int64(len(data)) || reply.Info.Rotation == nil || reply.Info.Rotation.RecordBytesLimit != capacity.Default("session.rotation_bytes") {
					t.Fatalf("%s: %d %s", parts, rec.Code, rec.Body.String())
				}
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != string(data) {
				t.Fatalf("provider file changed: %v", err)
			}
		})
	}
}
