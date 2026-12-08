package orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type sentPush struct{ bot, conversation, decision, title, body, terminal, tag string }

func decisionBroker(t *testing.T, s *store.Store, dir string, sent *[]sentPush) *Broker {
	var port brokerstate.BrokerStorePort
	if s != nil {
		port = store.NewBrokerStore(s)
	}
	return New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     port,
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Dir:       dir,
			Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: &brokerstate.NotificationPortFuncs{OnSend: func(_ context.Context, title, body, terminal, tag string, dest outboxsvc.PushDestination) (int, int, error) {
				*sent = append(*sent, sentPush{dest.Bot, dest.Conversation, dest.Permission, title, body, terminal, tag})
				return 1, 0, nil
			}}},
		},
		Host: brokerstate.SessionHost{
			Settings: testSettingsFromDir(dir),
		},
	})
}

func TestABotDecisionPushesOnceAndNotAgainAfterARestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	bot := pa.Bot{Key: pa.BotKey{MachineID: "m", BotID: "xavia"}, Name: "Xavia"}
	offer := pa.PermissionOffer{ID: "decision-1", State: pa.PermissionPending, Kind: pa.DecisionOfferKind,
		Decision: &pa.DecisionRequest{Question: "Merge and deploy this scope now? token=abc123def456 at /Users/someone/secret/plan.md\nDetails follow"}}
	tx, err := s.ProjectAssistantDatabase().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var sent []sentPush
	if err = botsvc.BotDecisionIntent(ctx, decisionBroker(t, s, dir, &sent).Store, tx, bot, "chat", offer, MaxBotDecisionPushRunes); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	s.Close()

	later, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer later.Close()
	b := decisionBroker(t, later, dir, &sent)
	if n := b.RecoverEffects(ctx); n != 1 {
		t.Fatalf("recovery settled %d", n)
	}
	if n := b.RecoverEffects(ctx); n != 0 || len(sent) != 1 {
		t.Fatalf("a restart sent again: %d effects, %d pushes", n, len(sent))
	}
	got := sent[0]
	if got.tag != botsvc.BotDecisionTag("m", "xavia", "decision-1") || got.bot != "xavia" || got.conversation != "chat" || got.decision != "decision-1" || got.terminal != "" {
		t.Fatalf("wrong destination %+v", got)
	}
	if got.title != "Xavia needs your decision" || !strings.HasPrefix(got.body, "Merge and deploy this scope now?") {
		t.Fatalf("wrong words %+v", got)
	}
	for _, leaked := range []string{"abc123def456", "/Users", "secret/plan", "Details follow"} {
		if strings.Contains(got.body, leaked) {
			t.Fatalf("body leaks %q: %q", leaked, got.body)
		}
	}
	t.Logf("push payload: title=%q body=%q tag=%q bot=%q conversation=%q decision=%q", got.title, got.body, got.tag, got.bot, got.conversation, got.decision)
}

func TestMemoryProposalNeverPushesThePerson(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	bot := pa.Bot{Key: pa.BotKey{MachineID: "m", BotID: "b"}}
	offer := pa.PermissionOffer{ID: "proposal", State: pa.PermissionPending, Kind: pa.DecisionOfferKind,
		Decision: &pa.DecisionRequest{Question: pa.MemoryProposalQuestion, Memory: "Use the accessible template."}}
	var sent []sentPush
	b := decisionBroker(t, s, dir, &sent)
	tx, err := s.ProjectAssistantDatabase().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = botsvc.BotDecisionIntent(ctx, b.Store, tx, bot, "chat", offer, MaxBotDecisionPushRunes); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n := b.RecoverEffects(ctx); n != 0 || len(sent) != 0 {
		t.Fatalf("proposal enqueued %d effects and sent %d pushes", n, len(sent))
	}

	// Also suppress an effect queued by a daemon that treated proposals as questions.
	b.testNotifications().OnBotPermission = func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) { return offer, nil }
	payload, _ := json.Marshal(botDecisionPush{Machine: "m", Bot: "b", Conversation: "chat", Permission: offer.ID, Name: "Bot", Tag: "tag"})
	h, _ := b.effectHooks().Handler(botsvc.EffectBotDecisionPush)
	if r := h.Run(ctx, ledger.Effect{Kind: botsvc.EffectBotDecisionPush, Payload: payload}); r.Outcome != "memory_panel" || len(sent) != 0 {
		t.Fatalf("legacy proposal effect = %+v, sent %d pushes", r, len(sent))
	}
}

func TestADecisionAnsweredBeforeItsPushIsNotPushed(t *testing.T) {
	ctx := context.Background()
	p := botDecisionPush{Machine: "m", Bot: "b", Conversation: "c", Permission: "decision-2", Name: "Bot", Summary: "Ship?", Tag: botsvc.BotDecisionTag("m", "b", "decision-2")}
	payload, _ := json.Marshal(p)
	var sent []sentPush
	b := decisionBroker(t, nil, "", &sent)
	b.testNotifications().OnBotPermission = func(_ context.Context, key pa.BotKey, id string) (pa.PermissionOffer, error) {
		if key.BotID != "b" || id != "decision-2" {
			t.Fatalf("read %v %s", key, id)
		}
		return pa.PermissionOffer{ID: id, State: pa.PermissionResolved}, nil
	}
	h, _ := b.effectHooks().Handler(botsvc.EffectBotDecisionPush)
	if r := h.Run(ctx, ledger.Effect{Kind: botsvc.EffectBotDecisionPush, Payload: payload}); r.Outcome != "already_closed" || len(sent) != 0 {
		t.Fatalf("an answered question pushed: %+v %d", r, len(sent))
	}
	b.testNotifications().OnBotPermission = nil
	b.testNotifications().OnPushEnabled = func(key string) bool { return key != "push_on_waiting" }
	if r := h.Run(ctx, ledger.Effect{Kind: botsvc.EffectBotDecisionPush, Payload: payload}); r.Outcome != "disabled_by_user" || len(sent) != 0 {
		t.Fatalf("muted push sent: %+v", r)
	}
}

func TestAToolPermissionPushHasNoQuestionText(t *testing.T) {
	p := botDecisionPush{Machine: "m", Bot: "b", Conversation: "c", Permission: "perm-1", Name: "Atlas", Tag: "t"}
	payload, _ := json.Marshal(p)
	var sent []sentPush
	h, _ := decisionBroker(t, nil, "", &sent).effectHooks().Handler(botsvc.EffectBotDecisionPush)
	if r := h.Run(context.Background(), ledger.Effect{Kind: botsvc.EffectBotDecisionPush, Payload: payload}); r.Outcome != "pushed" || len(sent) != 1 || sent[0].body != "Atlas is waiting for your permission. Open the chat to answer." {
		t.Fatalf("%+v %+v", r, sent)
	}
}

func TestADecisionSummaryIsCutToItsBound(t *testing.T) {
	long := strings.Repeat("決定", MaxBotDecisionPushRunes)
	if got := []rune(BotDecisionSummary(long)); len(got) != MaxBotDecisionPushRunes || got[len(got)-1] != '…' {
		t.Fatalf("summary is %d runes", len(got))
	}
	if got := BotDecisionSummary("Use ghp_abcdefghijklmnop or sk-live_1234567890 now"); strings.Contains(got, "ghp_") || strings.Contains(got, "sk-") {
		t.Fatalf("credential kept: %q", got)
	}
}

func TestBotDecisionPushUsesTheBotReplyLanguage(t *testing.T) {
	const question = "要開放閱覽室嗎？"
	payload, err := json.Marshal(botDecisionPush{Machine: "m", Bot: "b", Conversation: "c", Permission: "permission", Name: "Bot", Summary: question, Tag: "tag"})
	if err != nil {
		t.Fatal(err)
	}
	var sent []sentPush
	b := decisionBroker(t, nil, t.TempDir(), &sent)
	if b.ProductLanguage() != "en" {
		t.Fatal("fixture must start with an English product language")
	}
	b.testNotifications().OnBotReplyLanguage = func() string { return "zh-Hant" }
	h, _ := b.effectHooks().Handler(botsvc.EffectBotDecisionPush)
	if result := h.Run(t.Context(), ledger.Effect{Kind: botsvc.EffectBotDecisionPush, Payload: payload}); result.Outcome != "pushed" {
		t.Fatalf("decision push: %+v", result)
	}
	if len(sent) != 1 || sent[0].title != "Bot 需要你決定" || sent[0].body != question {
		t.Fatalf("push omitted the override or changed the original question: %+v", sent)
	}
}
