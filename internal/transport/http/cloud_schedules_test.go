package http

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/cloud"
)

// The two words a hosted page could not ask this Mac for, end to end and in
// one process: the plaintext the console seals, decoded by the bridge, carried
// by the in-process router with this daemon's own credentials stamped on it —
// and therefore through the gate, the capability checks and the routes a
// paired browser on this machine's own network reaches.
//
// Nothing here is a fake but the transport: the store is real, the gate is
// real, the schedule files are written and read back through the parser, and
// the places are a recorded `~/.claude/projects` folder under a made-up home.

// standIn is that whole stack, plus the place the hosted page would name.
type standIn struct {
	bridge  cloudops.Bridge
	handler http.Handler
	server  *Server
	machine string
	place   string
}

func cloudStandIn(t *testing.T) *standIn {
	t.Helper()
	home := placesHome(t)
	project := filepath.Join(home, "code", "clawdline-go")
	recordPlace(t, home, project)
	recordConversation(t, home, project, "c6000003-0000-4000-8000-000000000003", "look at the overnight runs")
	state := filepath.Join(home, ".config", "clawdline-next")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := &Server{cfg: config.Config{Dir: state, Port: 7757}, store: st,
		broker: &orchestrator.Broker{Store: st, Tasks: taskdir.New(state), Git: git.New(), Dir: state,
			Launcher: oneTmuxPane{pane: "%99"},
			Live: func(context.Context) []session.Session {
				return []session.Session{{ID: "%99", Assistant: session.AssistantClaude}}
			},
			TerminalIO: &orchestrator.TerminalPortFuncs{
				OnType: func(context.Context, string, string) error { return nil },
			}}}
	bindFixtureProjects(s, &icon.Registry{})

	place := ""
	for _, p := range s.listProjectPlaces(nil, 40) {
		if p.Path == project {
			place = p.ID
		}
	}
	if place == "" {
		t.Fatalf("the recorded project is not one of this machine's places")
	}
	handler := s.Handler()
	local, machineToken, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	return &standIn{
		bridge: cloudops.Bridge{MachineID: "mac-01",
			Router:        cloud.Router{Handler: handler, Authorize: cloud.LocalAuthorizer(local, machineToken)},
			AllowCommands: func() bool { return true }},
		handler: handler,
		server:  s,
		machine: machineToken,
		place:   place,
	}
}

// recordConversation is one transcript somebody had in dir: a user turn with
// words in it, which is what makes a `.jsonl` a conversation the resume list
// offers rather than a file it steps over.
func recordConversation(t *testing.T, home, dir, id, said string) {
	t.Helper()
	slug, _ := transcript.ClaudeProjectSlugs(dir)
	folder := filepath.Join(home, ".claude", "projects", slug)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	line, err := json.Marshal(map[string]any{"type": "user", "cwd": dir,
		"message": map[string]any{"role": "user", "content": said}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, id+".jsonl"), append(line, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ask seals nothing and decrypts nothing: it hands the bridge the plaintext a
// viewer's envelope would have carried.
func (s *standIn) ask(t *testing.T, seq uint64, body map[string]any) (cloudops.Answer, map[string]any) {
	t.Helper()
	plaintext, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	answer := s.bridge.Handle(context.Background(), cloudops.Command{
		Channel: "ctl/mac-01", Class: cloudops.ClassCtl, Sender: "web_viewer-01",
		Sequence: seq, Plaintext: plaintext})
	var payload map[string]any
	if len(answer.Payload) > 0 {
		if err := json.Unmarshal(answer.Payload, &payload); err != nil {
			t.Fatalf("payload %s: %v", answer.Payload, err)
		}
	}
	return answer, payload
}

func bodyOf(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	out, ok := payload["body"].(map[string]any)
	if !ok {
		t.Fatalf("that answer carries no body: %v", payload)
	}
	return out
}

// dailySchedule is the form's own fields for one that runs every day, which is
// the case this whole exercise is about.
func dailySchedule(place, title, at string) map[string]any {
	return map[string]any{"title": title, "at": at, "days": []any{"mon", "tue", "wed", "thu", "fri"},
		"place_id": place, "assistant": "claude", "instructions": "read the overnight runs"}
}

// TestACloudViewerCanListTheEarlierSessionsOfAPlace: the resume list the
// hosted console draws, answered by this Mac instead of refused as a word it
// does not know.
func TestACloudViewerCanListTheEarlierSessionsOfAPlace(t *testing.T) {
	s := cloudStandIn(t)

	answer, payload := s.ask(t, 1, map[string]any{"type": "past-sessions",
		"session": cloudops.MachineReplySession, "request": "req-past",
		"place": s.place, "assistant": ""})
	if !answer.OK() {
		t.Fatalf("the resume list was refused: %d/%q %s", answer.Status, answer.Code, answer.Payload)
	}
	body := bodyOf(t, payload)
	if body["place"] != s.place {
		t.Fatalf("the answer is about %v, not the place that was asked for", body["place"])
	}
	rows, ok := body["sessions"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("the recorded conversation is not in the list: %v", body)
	}

	// And a place this machine does not have is the route's own refusal,
	// carried with its own code — not silence, and not a shrug.
	answer, payload = s.ask(t, 2, map[string]any{"type": "past-sessions",
		"session": cloudops.MachineReplySession, "request": "req-nowhere",
		"place": "place-nobody-has", "assistant": ""})
	if answer.Status != http.StatusNotFound || answer.Code != "not_found" {
		t.Fatalf("answered %d/%q, wanted 404/not_found", answer.Status, answer.Code)
	}
	failure, _ := payload["error"].(map[string]any)
	if failure["layer"] != "mac_route" {
		t.Fatalf("the refusal was not the route's: %v", failure)
	}
}
