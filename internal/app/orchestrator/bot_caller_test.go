package orchestrator

import (
	"context"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// botConversation is the native session id of a Bot's agent: what its shell
// commands carry in CLAUDE_CODE_SESSION_ID. No terminal claims it.
const botConversation = "20000000-0000-4000-8000-000000000001"

func withBotAgent(b *Broker) {
	testBotHost(b).OnBotAgent = func(_ context.Context, conversation string) (botsvc.BotCaller, bool) {
		if conversation != botConversation {
			return botsvc.BotCaller{}, false
		}
		return botsvc.BotCaller{Name: "Scout", Assistant: "claude", Directory: "/repo"}, true
	}
}

// `clawdline send` from a Bot's agent answered source_not_found: its agent is
// no terminal row. A running Bot agent is now the sender, under its own name
// and conversation; an unknown conversation is still refused.
func TestABotAgentSendsAsTheBot(t *testing.T) {
	b, _ := w2Broker(t, t.TempDir())
	withBotAgent(b)
	b.testSessions().OnMessageSourceLabel = func(session.Session) string {
		t.Fatal("a Bot sender has no published Session title to read")
		return ""
	}
	typed := 0
	termIO(b).OnType = func(_ context.Context, terminal, text string) error {
		message, ok := transcript.SessionMessage(text, 1)
		if !ok || terminal != w2Target || message.SourceConversation != botConversation ||
			message.Source != "Scout" || message.SourceAssistant != "claude" {
			t.Fatalf("unexpected sender or target: %v %q %+v", ok, terminal, message)
		}
		typed++
		return nil
	}
	if _, err := b.Relay(t.Context(), outboxsvc.Message{From: botConversation, To: w2Target, Text: "ready"}, "k"); err != nil {
		t.Fatal(err)
	}
	if typed != 1 {
		t.Fatalf("typed %d time(s)", typed)
	}
	_, err := b.Relay(t.Context(), outboxsvc.Message{From: "20000000-0000-4000-8000-000000000099", To: w2Target, Text: "ready"}, "k2")
	if refusalCode(err) != "source_not_found" {
		t.Fatalf("unknown sender answered %v", err)
	}
	// The Bot is never a target: nothing can be typed into it.
	_, err = b.Relay(t.Context(), outboxsvc.Message{From: w2Source, To: botConversation, Text: "ready"}, "k3")
	if refusalCode(err) != "target_not_found" {
		t.Fatalf("a Bot target answered %v", err)
	}
}

func TestLiveCallerAdmitsARunningBotAgentWithoutATerminal(t *testing.T) {
	b, _ := w2Broker(t, t.TempDir())
	withBotAgent(b)
	for _, resolve := range []func(context.Context, string) (session.Session, error){b.LiveCaller, b.LiveRootCaller} {
		s, err := resolve(t.Context(), botConversation)
		if err != nil || s.ID != "" || s.ConversationID != botConversation || s.Label != "Scout" ||
			s.Assistant != session.AssistantClaude || s.CWD != "/repo" {
			t.Fatalf("Bot caller: %+v %v", s, err)
		}
		if _, err := resolve(t.Context(), "20000000-0000-4000-8000-000000000099"); refusalCode(err) != "session_not_found" {
			t.Fatalf("unknown caller answered %v", err)
		}
		if s, err := resolve(t.Context(), rootConversation); err != nil || s.ID != w2Source {
			t.Fatalf("a terminal Session resolved to %+v %v", s, err)
		}
	}
	// A route that types into its caller still needs a terminal.
	if _, err := b.LiveSession(t.Context(), botConversation); refusalCode(err) != "session_not_found" {
		t.Fatalf("LiveSession admitted a Bot: %v", err)
	}
	if _, err := b.WhoAmI(t.Context(), botConversation); refusalCode(err) != BotTurnHasNoTerminal {
		t.Fatalf("whoami did not identify the Bot turn: %v", err)
	}
	if _, err := b.WhoAmI(t.Context(), "20000000-0000-4000-8000-000000000099"); refusalCode(err) != "conversation_not_found" {
		t.Fatalf("whoami misidentified the unknown conversation: %v", err)
	}
}

func TestABotHandlingAPeerRequestCannotRelayToASession(t *testing.T) {
	b, _ := w2Broker(t, t.TempDir())
	testBotHost(b).OnBotAgent = func(_ context.Context, conversation string) (botsvc.BotCaller, bool) {
		return botsvc.BotCaller{Assistant: "claude", PeerRequest: true}, conversation == botConversation
	}
	termIO(b).OnType = func(context.Context, string, string) error {
		t.Fatal("a peer request reached the Session's keyboard")
		return nil
	}
	_, err := b.Relay(t.Context(), outboxsvc.Message{From: botConversation, To: w2Target, Text: "ready"}, "peer-relay")
	if refusalCode(err) != "bot_request_relay" {
		t.Fatalf("peer request relay: %v", err)
	}
}

// A handoff hands the receiver a tab, which a Bot's agent cannot take over,
// so it keeps sender_is_bot. Dispatch and callback route to the Bot's own
// work instead (bot_agent_dispatch_test.go).
func TestABotAgentHandoffIsRefusedByName(t *testing.T) {
	b, _ := w2Broker(t, t.TempDir())
	withBotAgent(b)
	_, _, err := b.Coordination.OpenHandoff(t.Context(), dispatchsvc.HandoffRequest{ID: "30000000-0000-4000-8000-000000000001", FromSession: botConversation})
	if refusalCode(err) != "sender_is_bot" {
		t.Fatalf("Bot handoff answered %v", err)
	}
	_, _, err = b.Coordination.OpenHandoff(t.Context(), dispatchsvc.HandoffRequest{ID: "30000000-0000-4000-8000-000000000002", FromSession: "20000000-0000-4000-8000-000000000099"})
	if refusalCode(err) != "sender_not_found" {
		t.Fatalf("unknown handoff sender answered %v", err)
	}
}
