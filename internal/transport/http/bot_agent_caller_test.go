package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// botAgentConversation is a Bot agent's native session id; no terminal has it.
const botAgentConversation = "20000000-0000-4000-8000-000000000001"

type botOutputs struct{ paths []string }

func (o *botOutputs) PublishOutput(_ context.Context, id string, q app.OutputRequest) (pa.Output, error) {
	if !strings.HasPrefix(id, "image-send-") || q.HTML {
		return pa.Output{}, &pa.Failure{Code: pa.Invalid, Field: "output_request"}
	}
	o.paths = append(o.paths, q.Path)
	return pa.Output{ID: id, Bytes: 3}, nil
}
func (o *botOutputs) ListArtifacts(context.Context) ([]app.ArtifactInfo, error) { return nil, nil }

// botAgentServer is the note fixture with A Bot's agent running a turn.
func botAgentServer(t *testing.T) (*Server, *botOutputs) {
	t.Helper()
	s, _, _ := humanInterventionTestServer(t)
	outputs := &botOutputs{}
	s.botAgents = func(conversation string) (projectassistanthost.AgentCaller, bool) {
		if conversation != botAgentConversation {
			return projectassistanthost.AgentCaller{}, false
		}
		return projectassistanthost.AgentCaller{Name: "Scout", Assistant: "claude", Directory: t.TempDir(), Outputs: outputs}, true
	}
	s.broker.BotHost = &orchestrator.BotLifecycleHostFuncs{OnBotAgent: s.brokerBotAgent}
	return s, outputs
}

// A Bot's agent was refused session_not_found for a note and
// session_unresolved-style errors for its to-dos; both are now its own.
func TestABotAgentWritesNotesAndToDosAsTheBot(t *testing.T) {
	s, _ := botAgentServer(t)
	path := "/v1/work/v2/agent/human-interventions"
	created := httptest.NewRecorder()
	s.workV2Route(created, agentWorkV2Request(http.MethodPost, path, humanInterventionBody(botAgentConversation), "bot-note"))
	var answer struct {
		Note humanInterventionWire `json:"note"`
	}
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &answer) != nil {
		t.Fatalf("Bot note: %d %s", created.Code, created.Body)
	}
	if answer.Note.SourceLabel != "Scout" || answer.Note.SourceConversation != botAgentConversation {
		t.Fatalf("note not attributed to the Bot: %+v", answer.Note)
	}
	listed := httptest.NewRecorder()
	s.workV2Route(listed, agentWorkV2Request(http.MethodGet, path+"?source_conversation="+botAgentConversation, "", ""))
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), answer.Note.ID) {
		t.Fatalf("Bot note list: %d %s", listed.Code, listed.Body)
	}

	todos := httptest.NewRecorder()
	s.workV2Route(todos, agentWorkV2Request(http.MethodPost, "/v1/work/v2/agent/session-todos/"+botAgentConversation,
		todoBatch("check the release notes"), "bot-todos"))
	if todos.Code/100 != 2 || !strings.Contains(todos.Body.String(), "check the release notes") {
		t.Fatalf("Bot to-dos: %d %s", todos.Code, todos.Body)
	}

	const unknown = "20000000-0000-4000-8000-000000000099"
	refused := httptest.NewRecorder()
	s.workV2Route(refused, agentWorkV2Request(http.MethodPost, path, humanInterventionBody(unknown), "unknown-note"))
	if refused.Code != http.StatusNotFound || codeOf(t, refused) != "session_not_found" {
		t.Fatalf("unknown note source: %d %s", refused.Code, refused.Body)
	}
	refused = httptest.NewRecorder()
	s.workV2Route(refused, agentWorkV2Request(http.MethodPost, "/v1/work/v2/agent/session-todos/"+unknown, todoBatch("x"), "unknown-todos"))
	if refused.Code != http.StatusNotFound || codeOf(t, refused) != "session_not_found" {
		t.Fatalf("unknown to-do caller: %d %s", refused.Code, refused.Body)
	}
}

// `clawdline image send` from a Bot's agent shows the pictures in the Bot's
// own chat through its running turn's send_file.
func TestABotAgentSendsImagesIntoItsOwnChat(t *testing.T) {
	s, outputs := botAgentServer(t)
	s.pictures.store = artifacts.NewStore(t.TempDir())
	gate, _ := newGateFixture(t)
	handler := gate.g.wrap(http.HandlerFunc(s.imagesRoute))
	post := func(conversation string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"conversation": conversation, "images": []map[string]string{{"path": "/repo/shot.png"}}})
		return (call{path: "/v1/artifacts/images", body: string(body),
			headers: map[string]string{machineHeader: gate.machine, "Content-Type": "application/json"}}).do(handler)
	}
	rec := post(botAgentConversation)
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
	if rec := post("20000000-0000-4000-8000-000000000099"); rec.Code != http.StatusNotFound || codeOf(t, rec) != "session_not_found" {
		t.Fatalf("unknown image caller: %d %s", rec.Code, rec.Body)
	}
	if len(outputs.paths) != 1 {
		t.Fatalf("an unknown caller reached the Bot: %v", outputs.paths)
	}
}

func TestWhoAmIDistinguishesLiveBotTerminalAndUnknownThroughTheGate(t *testing.T) {
	s, _ := botAgentServer(t)
	gate, _ := newGateFixture(t)
	handler := gate.g.wrap(http.HandlerFunc(s.brokerWhoAmI))
	for _, tc := range []struct {
		label, conversation, expected string
		status                        int
	}{
		{"Bot", botAgentConversation, "bot_turn_has_no_terminal", http.StatusConflict},
		{"terminal", "10000000-0000-4000-8000-000000000001", "pane-source", http.StatusOK},
		{"unknown", "20000000-0000-4000-8000-000000000099", "conversation_not_found", http.StatusNotFound},
	} {
		t.Run(tc.label, func(t *testing.T) {
			rec := (call{method: http.MethodGet, path: "/v1/orchestrator/whoami?conversation_id=" + tc.conversation,
				headers: map[string]string{machineHeader: gate.machine}}).do(handler)
			got := codeOf(t, rec)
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
