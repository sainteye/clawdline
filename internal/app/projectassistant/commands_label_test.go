package projectassistant

import (
	"strings"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A command line is shown on the phone through Cloud; the values a person
// passes as secrets on it are not.
func TestCommandLabelsCarryNoSecrets(t *testing.T) {
	// Synthetic values, assembled so this file itself carries none.
	value := "abcdefghijklmnopqrstuvwx"
	for _, line := range []string{
		"GITHUB_TOKEN=ghp" + "_" + value + " gh pr list",
		`curl -H "Authorization: Bearer ` + "ey" + "J" + value + `.payload.signature" https://api.example.com`,
		"deploy --password " + value + " --region x",
		"deploy --api-key=" + value,
		"git clone https://person:" + value + "@example.com/repo.git",
		"OPENAI_API_KEY='sk" + "-proj-" + value + "' node run.js",
		"echo xox" + "b-123456789012-" + value,
	} {
		got := commandLabel(line)
		for _, secret := range []string{value, "abcdefghijkl"} {
			if strings.Contains(got, secret) {
				t.Errorf("commandLabel(%q) = %q, still shows %q", line, got, secret)
			}
		}
	}
	for _, plain := range []string{"clawdline dev install --rev 107b44177", "go test ./internal/... -run TestKey", "make build TARGET=linux"} {
		if got := commandLabel(plain); got != plain {
			t.Errorf("commandLabel(%q) = %q, want it unchanged", plain, got)
		}
	}
}

func TestCommandNoticeSurvivesInterveningNonChatTurn(t *testing.T) {
	fence := pa.Fence{Key: pa.BotKey{MachineID: "machine", BotID: "bot"}, ConversationID: "chat", BindingID: "original", Generation: 1}
	fence.Project = pa.ProjectScope{MachineID: fence.Key.MachineID, ProjectID: "project"}
	now := time.Now()
	origin := pa.Turn{ID: "origin", Fence: fence, State: pa.TurnSucceeded, MemoryRevision: 1}
	notice := pa.Message{ID: "native-command-test", TurnID: origin.ID, Fence: fence, Seq: 2, At: now,
		Kind: pa.NoticeMessage, Notice: &pa.NoticeRef{Key: stoppedCommandNotice, CommandID: "logs"}, Text: "Stopped command logs"}
	afterNotice := now.Add(time.Second)
	intervening := pa.Turn{ID: "routine", Fence: fence, State: pa.TurnSucceeded, RoutineRunID: "scheduled", StartedAt: &afterNotice}
	next := fence
	next.BindingID, next.Generation = "new", 3
	s := &attemptStart{turn: pa.Turn{ID: "next", Fence: next}, export: Export{
		Conversation: pa.Conversation{ID: fence.ConversationID, BindingID: "scheduled", Generation: 2},
		Turns:        []pa.Turn{origin, intervening}, Messages: []pa.Message{notice},
	}}
	memory := pa.MemoryRevision{Key: fence.Key, Project: fence.Project, Revision: 1}
	if got := previousCommandNotice(s, memory); !strings.Contains(got, notice.Notice.CommandID) || strings.Contains(got, notice.Text) {
		t.Fatalf("intervening scheduled turn swallowed a command outcome: %q", got)
	}
	s.export.Conversation.SessionResetAfter = notice.Seq
	if got := previousCommandNotice(s, memory); got != "" {
		t.Fatalf("command outcome crossed a native reset: %q", got)
	}
	s.export.Conversation.SessionResetAfter = 0
	memory.ForgottenThrough = 2
	if got := previousCommandNotice(s, memory); got != "" {
		t.Fatalf("command outcome crossed a forget fence: %q", got)
	}
}
