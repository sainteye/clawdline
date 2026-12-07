package http

import (
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/coordinator"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestMachineSessionRowKeepsPendingRegistrationVisible(t *testing.T) {
	state := t.TempDir()
	s := &Server{cfg: config.Config{Dir: state}}
	bindFixtureProjects(s, icon.NewRegistry())
	item := session.Session{ID: "machine-terminal", CWD: projects.MachineWorkspace(state),
		Assistant: session.AssistantCodex, Backend: session.BackendTmux}
	row := s.sessionRow(rowInput{item: item}).SessionRow
	if !row.MachineScope || row.Coordinator != nil {
		t.Fatalf("unregistered machine row = %+v", row)
	}
	item.CWD = t.TempDir()
	if s.sessionRow(rowInput{item: item}).MachineScope {
		t.Fatal("an ordinary Project row was labelled a machine Session")
	}
}

func TestOnlyTheBoundMachineSessionMayCreateProjectWork(t *testing.T) {
	sess := session.Session{ID: "terminal-a", ConversationID: "conversation-a"}
	state := app.State{Record: &coordinator.Record{Identity: coordinator.Identity{
		TerminalID: sess.ID, ConversationID: sess.ConversationID}}, Liveness: coordinator.Online}
	if !machineMayCreateItem(state, sess) {
		t.Fatal("the registered steward was refused")
	}
	for _, changed := range []app.State{
		{Liveness: coordinator.Online},
		{Record: state.Record, Liveness: coordinator.Unknown},
		{Record: state.Record, Liveness: coordinator.Offline},
	} {
		if machineMayCreateItem(changed, sess) {
			t.Fatalf("an unregistered or unverified role was accepted: %+v", changed)
		}
	}
	sess.ConversationID = "another-conversation"
	if machineMayCreateItem(state, sess) {
		t.Fatal("a different conversation impersonated the machine steward")
	}
}
