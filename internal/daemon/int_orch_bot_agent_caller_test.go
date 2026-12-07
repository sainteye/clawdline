package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// intOrchBotAgentConversation is a Bot agent's native session id; no terminal has it.
const intOrchBotAgentConversation = "20000000-0000-4000-8000-000000000001"

type intOrchBotOutputs struct{ paths []string }

func (o *intOrchBotOutputs) PublishOutput(_ context.Context, id string, q app.OutputRequest) (pa.Output, error) {
	if !strings.HasPrefix(id, "image-send-") || q.HTML {
		return pa.Output{}, &pa.Failure{Code: pa.Invalid, Field: "output_request"}
	}
	o.paths = append(o.paths, q.Path)
	return pa.Output{ID: id, Bytes: 3}, nil
}
func (o *intOrchBotOutputs) ListArtifacts(context.Context) ([]app.ArtifactInfo, error) {
	return nil, nil
}

type intOrchBotRuntime struct {
	daemonports.ProjectAssistantRuntime
	dir     string
	outputs *intOrchBotOutputs
}

func (b intOrchBotRuntime) BrokerBotAgent(_ context.Context, conversation string) (orchestrator.BotCaller, bool) {
	if conversation != intOrchBotAgentConversation {
		return orchestrator.BotCaller{}, false
	}
	return orchestrator.BotCaller{Name: "Scout", Assistant: "claude", Directory: b.dir}, true
}

func (b intOrchBotRuntime) BotImageOutputs(conversation string) (app.OutputTools, bool) {
	return b.outputs, conversation == intOrchBotAgentConversation
}

func intOrchBotAgentServer(t *testing.T) (*Server, *intOrchBotOutputs) {
	t.Helper()
	source := &intOrchPane{item: session.Session{ID: "pane-source", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		ConversationID: "10000000-0000-4000-8000-000000000001", State: session.StateWorking, Label: "Manager"}}
	target := &intOrchPane{item: session.Session{ID: "pane-target", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "10000000-0000-4000-8000-000000000002", State: session.StateWorking, Label: "Delivery"}}
	s := intOrchPaneServer(t, source, target)
	outputs := &intOrchBotOutputs{}
	s.ext.projectAssistants = intOrchBotRuntime{ProjectAssistantRuntime: s.ext.projectAssistants, dir: t.TempDir(), outputs: outputs}
	return s, outputs
}

func intOrchBotNote(source string) string {
	return `{"source_conversation":"` + source + `","target_session":"pane-target","kind":"answer",
		"title":"Choose a date","summary":"The schedule needs a date.","action":"Choose one date before release.",
		"reason":"Only the person knows their schedule.","options":[{"label":"Tuesday","draft":"Tuesday works."},{"label":"Wednesday","draft":"Wednesday works."}]}`
}

func intOrchBotTodo(text string) string {
	raw, _ := json.Marshal(map[string]any{"todos": []map[string]string{{"text": text}}})
	return string(raw)
}

// A Bot's agent was refused session_not_found for a note and
// session_unresolved-style errors for its to-dos; both are now its own.
func TestABotAgentWritesNotesAndToDosAsTheBot(t *testing.T) {
	s, _ := intOrchBotAgentServer(t)
	_, machine := intOrchTokens(t, s)
	h := s.Handler()
	do := func(method, path, body, key string) *httptest.ResponseRecorder {
		return intOrchServe(h, intOrchRequest(method, path, body, "", machine, key))
	}
	path := "/v1/work/v2/agent/human-interventions"
	created := do(http.MethodPost, path, intOrchBotNote(intOrchBotAgentConversation), "bot-note")
	var answer struct {
		Note struct {
			ID                 string `json:"id"`
			SourceLabel        string `json:"source_label"`
			SourceConversation string `json:"source_conversation"`
		} `json:"note"`
	}
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &answer) != nil {
		t.Fatalf("Bot note: %d %s", created.Code, created.Body)
	}
	if answer.Note.SourceLabel != "Scout" || answer.Note.SourceConversation != intOrchBotAgentConversation {
		t.Fatalf("note not attributed to the Bot: %+v", answer.Note)
	}
	listed := do(http.MethodGet, path+"?source_conversation="+intOrchBotAgentConversation, "", "")
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), answer.Note.ID) {
		t.Fatalf("Bot note list: %d %s", listed.Code, listed.Body)
	}

	todos := do(http.MethodPost, "/v1/work/v2/agent/session-todos/"+intOrchBotAgentConversation,
		intOrchBotTodo("check the release notes"), "bot-todos")
	if todos.Code/100 != 2 || !strings.Contains(todos.Body.String(), "check the release notes") {
		t.Fatalf("Bot to-dos: %d %s", todos.Code, todos.Body)
	}

	const unknown = "20000000-0000-4000-8000-000000000099"
	refused := do(http.MethodPost, path, intOrchBotNote(unknown), "unknown-note")
	if refused.Code != http.StatusNotFound || intOrchRefusal(refused) != "session_not_found" {
		t.Fatalf("unknown note source: %d %s", refused.Code, refused.Body)
	}
	refused = do(http.MethodPost, "/v1/work/v2/agent/session-todos/"+unknown, intOrchBotTodo("x"), "unknown-todos")
	if refused.Code != http.StatusNotFound || intOrchRefusal(refused) != "session_not_found" {
		t.Fatalf("unknown to-do caller: %d %s", refused.Code, refused.Body)
	}
}

// `clawdline image send` from a Bot's agent shows the pictures in the Bot's
// own chat through its running turn's send_file.
func TestABotAgentSendsImagesIntoItsOwnChat(t *testing.T) {
	s, outputs := intOrchBotAgentServer(t)
	_, machine := intOrchTokens(t, s)
	handler := s.Handler()
	post := func(conversation string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"conversation": conversation, "images": []map[string]string{{"path": "/repo/shot.png"}}})
		return intOrchServe(handler, intOrchRequest(http.MethodPost, "/v1/artifacts/images", string(body), "", machine, ""))
	}
	rec := post(intOrchBotAgentConversation)
	var out struct {
		Terminal  string `json:"terminal"`
		Artifacts []struct {
			ID string `json:"id"`
		} `json:"artifacts"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Terminal != "" ||
		len(out.Artifacts) != 1 || !strings.HasPrefix(out.Artifacts[0].ID, "image-send-") {
		t.Fatalf("Bot image send: %d %s", rec.Code, rec.Body)
	}
	if len(outputs.paths) != 1 || outputs.paths[0] != "/repo/shot.png" {
		t.Fatalf("send_file got %v", outputs.paths)
	}
	if rec := post("20000000-0000-4000-8000-000000000099"); rec.Code != http.StatusNotFound || intOrchRefusal(rec) != "session_not_found" {
		t.Fatalf("unknown image caller: %d %s", rec.Code, rec.Body)
	}
	if len(outputs.paths) != 1 {
		t.Fatalf("an unknown caller reached the Bot: %v", outputs.paths)
	}
}

func TestWhoAmIDistinguishesLiveBotTerminalAndUnknownThroughTheGate(t *testing.T) {
	s, _ := intOrchBotAgentServer(t)
	_, machine := intOrchTokens(t, s)
	handler := s.Handler()
	for _, tc := range []struct {
		label, conversation, expected string
		status                        int
	}{
		{"Bot", intOrchBotAgentConversation, "bot_turn_has_no_terminal", http.StatusConflict},
		{"terminal", "10000000-0000-4000-8000-000000000001", "pane-source", http.StatusOK},
		{"unknown", "20000000-0000-4000-8000-000000000099", "conversation_not_found", http.StatusNotFound},
	} {
		t.Run(tc.label, func(t *testing.T) {
			rec := intOrchServe(handler, intOrchRequest(http.MethodGet, "/v1/orchestrator/whoami?conversation_id="+tc.conversation, "", "", machine, ""))
			got := intOrchRefusal(rec)
			if rec.Code == http.StatusOK {
				var who struct {
					TerminalID string `json:"terminal_id"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &who); err != nil {
					t.Fatal(err)
				}
				got = who.TerminalID
			}
			if rec.Code != tc.status || got != tc.expected {
				t.Fatalf("whoami = %d %s", rec.Code, rec.Body)
			}
		})
	}
}
