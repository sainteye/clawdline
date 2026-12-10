package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/productcopy"
)

// The push names the Bot, previews the message addressed to the person and
// leads to that message, so the tap never lands on a chat with nothing new.
func TestBotMessagePushRecoversOnceAndLeadsToItsMessage(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	earlier, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := botCompletedPush{Bot: "bot", Conversation: "chat", Turn: "turn", Message: "reply-turn", Seq: 2, Name: "Synthetic Bot", Preview: "The report is ready", Tag: "bot-message-machine-bot-reply-turn"}
	payload, _ := json.Marshal(p)
	_, err = earlier.Tasks.Outbox.RecordIntent(ctx, nil, []ledger.Effect{{Kind: botsvc.EffectBotCompletedPush, Subject: p.Tag, Payload: payload}})
	if err != nil {
		t.Fatal(err)
	}
	earlier.Close()
	later, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer later.Close()
	pushes := 0
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(later),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Dir:       dir,
			Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: &brokerstate.NotificationPortFuncs{OnSend: func(_ context.Context, title, body, terminal, tag string, dest outboxsvc.PushDestination) (int, int, error) {
				pushes++
				if dest.Bot != p.Bot || dest.Conversation != p.Conversation || dest.Message != p.Message || terminal != "" || tag != p.Tag {
					t.Fatalf("wrong destination %q %q %q %q", dest.Bot, dest.Conversation, terminal, tag)
				}
				if title != productcopy.Format("en", "bot.message.title", map[string]string{"name": p.Name}) || title != "Synthetic Bot" || body != "The report is ready" {
					t.Fatalf("push reads %q / %q", title, body)
				}
				return 1, 0, nil
			}}},
		},
		Host: brokerstate.SessionHost{
			Settings: testSettingsFromDir(dir),
		},
	})
	if n := b.RecoverEffects(ctx); n != 1 {
		t.Fatalf("recovery settled %d", n)
	}
	if n := b.RecoverEffects(ctx); n != 0 || pushes != 1 {
		t.Fatalf("replayed %d / %d", n, pushes)
	}
	effects, _ := later.Tasks.Outbox.Effects(ctx, botsvc.EffectBotCompletedPush, p.Tag)
	if len(effects) != 1 || effects[0].Outcome != "pushed" {
		t.Fatalf("effects %+v", effects)
	}
	b.testNotifications().OnPushEnabled = func(key string) bool {
		if key != "push_on_bot_done" {
			t.Fatalf("wrong preference %s", key)
		}
		return false
	}
	h, _ := b.effectHooks().Handler(botsvc.EffectBotCompletedPush)
	if got := h.Run(ctx, ledger.Effect{Kind: botsvc.EffectBotCompletedPush, Payload: payload}); got.Outcome != "disabled_by_user" || pushes != 1 {
		t.Fatalf("mute %+v / %d", got, pushes)
	}
}

// An effect an earlier build queued for a plain completion names no message;
// it is settled without a push rather than leading to nothing.
func TestAQueuedCompletionWithoutAMessageDoesNotPush(t *testing.T) {
	payload, _ := json.Marshal(botCompletedPush{Bot: "bot", Conversation: "chat", Turn: "turn", Name: "Synthetic Bot", Tag: "bot-completed-machine-bot-turn"})
	pushes := 0
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: &brokerstate.NotificationPortFuncs{OnPush: func(context.Context, string, string, string, string) (int, int, error) { pushes++; return 1, 0, nil }}},
		},
	})
	h, _ := b.effectHooks().Handler(botsvc.EffectBotCompletedPush)
	if got := h.Run(context.Background(), ledger.Effect{Kind: botsvc.EffectBotCompletedPush, Payload: payload}); got.Outcome != "superseded_no_message" || pushes != 0 {
		t.Fatalf("legacy completion %+v / %d", got, pushes)
	}
}

// Only a message addressed to the person is pushed: a routine's or another
// Bot's reply, a background report and a work result are not.
func TestOnlyAMessageForThePersonEnqueuesAPush(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(s),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Dir:       dir,
		},
	})
	bot := pa.Bot{Key: pa.BotKey{MachineID: "machine", BotID: "bot"}, Name: "Synthetic Bot"}
	f := pa.Fence{Key: bot.Key, ConversationID: "chat"}
	cases := []struct {
		msg  pa.Message
		push bool
	}{
		{pa.Message{ID: "routine-reply", Fence: f, Kind: pa.AssistantMessage, Text: "Checked", ForPerson: pa.ForPersonFlag(false)}, false},
		{pa.Message{ID: "work", Fence: f, Kind: pa.WorkMessage, Text: "Done", ForPerson: pa.ForPersonFlag(false)}, false},
		{pa.Message{ID: "mine", Fence: f, Kind: pa.UserMessage, Text: "Hi", ForPerson: pa.ForPersonFlag(true)}, false},
		{pa.Message{ID: "notice", Fence: f, Kind: pa.AssistantMessage, Text: "Deployment failed; needs you:\nPrivate follow-up detail.", ForPerson: pa.ForPersonFlag(true)}, true},
	}
	tx, err := s.ProjectAssistantDatabase().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if err = botsvc.BotPersonMessageIntent(ctx, b.Ledger.Store.Outbox, tx, bot, c.msg, false, MaxBotDecisionPushRunes); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		effects, err := s.Tasks.Outbox.Effects(ctx, botsvc.EffectBotCompletedPush, botsvc.BotMessageTag("machine", "bot", c.msg.ID))
		if err != nil || (len(effects) == 1) != c.push || len(effects) > 1 {
			t.Fatalf("%s: %d effects (want push=%v) %v", c.msg.ID, len(effects), c.push, err)
		}
	}
	effects, _ := s.Tasks.Outbox.Effects(ctx, botsvc.EffectBotCompletedPush, botsvc.BotMessageTag("machine", "bot", "notice"))
	var p botCompletedPush
	if json.Unmarshal(effects[0].Payload, &p) != nil || p.Preview != "Deployment failed; needs you:" || p.Message != "notice" {
		t.Fatalf("payload %+v", p)
	}
}

func TestBotCompletionIntentSharesThePrimaryTransaction(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(s),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Dir:       dir,
		},
	})
	bot := pa.Bot{Key: pa.BotKey{MachineID: "machine", BotID: "bot"}, Name: "Synthetic Bot"}
	reply := pa.Message{ID: "reply-turn", TurnID: "turn", Seq: 2, Kind: pa.AssistantMessage, Text: "已開始驗證。接下來：\n- 重跑檢查\n- 回報結果\n\n這段是聊天室詳情。", Fence: pa.Fence{ConversationID: "chat"}, ForPerson: pa.ForPersonFlag(true)}
	tx, err := s.ProjectAssistantDatabase().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = botsvc.BotPersonMessageIntent(ctx, b.Ledger.Store.Outbox, tx, bot, reply, true, MaxBotDecisionPushRunes); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	subject := botsvc.BotMessageTag("machine", "bot", "reply-turn")
	effects, err := s.Tasks.Outbox.Effects(ctx, botsvc.EffectBotCompletedPush, subject)
	if err != nil || len(effects) != 0 {
		t.Fatalf("rollback %+v %v", effects, err)
	}
	tx, err = s.ProjectAssistantDatabase().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = botsvc.BotPersonMessageIntent(ctx, b.Ledger.Store.Outbox, tx, bot, reply, true, MaxBotDecisionPushRunes); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	effects, err = s.Tasks.Outbox.Effects(ctx, botsvc.EffectBotCompletedPush, subject)
	if err != nil || len(effects) != 1 {
		t.Fatalf("commit %+v %v", effects, err)
	}
	var payload botCompletedPush
	if json.Unmarshal(effects[0].Payload, &payload) != nil || payload.Bot != "bot" || payload.Conversation != "chat" || payload.Turn != "turn" || payload.Message != "reply-turn" || payload.Seq != 2 {
		t.Fatalf("payload %+v", payload)
	}
	const wantPreview = "已開始驗證。接下來：重跑檢查 · 回報結果"
	b.testNotifications().OnSend = func(_ context.Context, _, body, _, _ string, dest outboxsvc.PushDestination) (int, int, error) {
		if body != wantPreview || dest.Message != reply.ID {
			t.Fatalf("push body = %q, destination message = %q", body, dest.Message)
		}
		message, shortened, ok := adapterpush.Build(adapterpush.Notification{Title: bot.Name, Body: body}, adapterpush.Subscription{
			Endpoint: "https://web.push.apple.com/synthetic", Origin: "https://console.example",
		})
		var apple struct {
			Notification struct{ Body string }
		}
		if !ok || shortened || message.ContentType != "application/notification+json" ||
			json.Unmarshal(message.Plaintext, &apple) != nil || apple.Notification.Body != wantPreview {
			t.Fatalf("Apple push: %s, shortened=%v", message.Plaintext, shortened)
		}
		return 1, 0, nil
	}
	if result, err := b.Ledger.Outbox.Run(ctx, b.Ledger.Store.EffectStore(), b.effectHooks(), effects[0].ID); err != nil || result.Outcome != "pushed" {
		t.Fatalf("push outcome = %q, error = %v", result.Outcome, err)
	}
}

func TestBotDecisionSummaryDropsMarkdown(t *testing.T) {
	if got := BotDecisionSummary("**Allow** running `make deploy`?\nDetails"); got != "Allow running make deploy?" {
		t.Fatalf("decision summary = %q", got)
	}
}

func TestBotReplyPushPreview(t *testing.T) {
	for _, c := range []struct {
		name, text, want string
	}{
		{"short opening", "The check passed.\nMore details.", "The check passed."},
		{"wrapped prose", "The remaining issue:\n\nThe build still needs approval.\n\nOther notes.", "The remaining issue: The build still needs approval."},
		{"numbered list", "Next:\r\n1. Build\r\n2) Check\r\nLater notes.", "Next: Build · Check"},
		{"redacted list", "Verify:\n- token: example-secret\n- /private/example/path\n- Confirm the result", "Verify: token … · … · Confirm the result"},
		{"code block", "Debug output:\n```text\nprivate detail\n```", "Debug output"},
		{"bare lead-in", "Next:", "Next"},
		{"bold opening", "**六項都買，我推薦酷澎買四項、iHerb 買兩項，商品小計約 NT$2,956。**\n\n| 品項 | 價格 |", "六項都買，我推薦酷澎買四項、iHerb 買兩項，商品小計約 NT$2,956。"},
		{"bold lead-in", "**Next:**\n- `go test` passes\n- [the report](https://example.com/r) is *ready*", "Next: go test passes · the report is ready"},
		{"heading and quote", "## Done\nMore.", "Done"},
		{"quoted opening", "> ~~Old~~ __new__ plan", "Old new plan"},
		{"snake_case survives", "Renamed push_on_bot_done.", "Renamed push_on_bot_done."},
		{"unbalanced marker", "Total ** pending", "Total pending"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := botReplyPushPreview(c.text); got != c.want {
				t.Fatalf("push preview = %q, want %q", got, c.want)
			}
		})
	}
	overlong := botReplyPushPreview("後續：\n- " + strings.Repeat("長", MaxBotDecisionPushRunes))
	if runes := []rune(overlong); len(runes) != MaxBotDecisionPushRunes || runes[len(runes)-1] != '…' {
		t.Fatalf("a long preview exceeded the bound or lost its ellipsis: %q", overlong)
	}
}

func TestBotEngineLimitPushOpensTheAffectedChat(t *testing.T) {
	payload := json.RawMessage(`{"bot":"bot","conversation":"chat","name":"Fixture","limit":{"code":"engine_quota_exhausted","agent":"grok","reset_at":"2026-12-11T08:00:00Z"}}`)
	pushes := 0
	b := New(Config{Ledger: &brokerstate.TaskLedger{Outbox: outboxsvc.Service[brokerstate.Record]{
		Notifications: &brokerstate.NotificationPortFuncs{
			OnPushEnabled: func(key string) bool { return key == "push_on_model_capacity" },
			OnSend: func(_ context.Context, title, body, terminal, tag string, dest outboxsvc.PushDestination) (int, int, error) {
				pushes++
				if dest.Bot != "bot" || dest.Conversation != "chat" || dest.Message != "" ||
					title != "Fixture" || !strings.Contains(body, "Grok") || !strings.Contains(body, time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC).Local().Format("2006-01-02 15:04 MST")) ||
					terminal != "" || tag != "bot-engine-limit-machine-bot" {
					t.Fatalf("incorrect limit push %q / %q to %+v tagged %q", title, body, dest, tag)
				}
				return 1, 0, nil
			},
		},
	}}})
	h, ok := b.effectHooks().Handler(botsvc.EffectBotEngineLimitPush)
	if !ok {
		t.Fatal("outbox cannot handle a Bot engine limit")
	}
	got := h.Run(context.Background(), ledger.Effect{Kind: botsvc.EffectBotEngineLimitPush, Subject: "bot-engine-limit-machine-bot", Payload: payload})
	if got.Outcome != "pushed" || pushes != 1 {
		t.Fatalf("pushes %d; outbox result %+v", pushes, got)
	}
}
