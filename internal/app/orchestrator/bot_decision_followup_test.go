package orchestrator

import (
	"context"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type quietPush struct {
	sentPush
	quiet bool
}

func followupBroker(t *testing.T) (*Broker, *[]quietPush, *time.Time) {
	t.Helper()
	dir := t.TempDir()
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	now := time.Now()
	var sent []quietPush
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(s),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Dir:       dir,
			Clock:     func() time.Time { return now },
			Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: &brokerstate.NotificationPortFuncs{OnSend: func(_ context.Context, title, body, terminal, tag string, dest outboxsvc.PushDestination) (int, int, error) {
				sent = append(sent, quietPush{sentPush{dest.Bot, dest.Conversation, dest.Permission, title, body, terminal, tag}, dest.Quiet})
				return 1, 0, nil
			}}},
		},
		Host: brokerstate.SessionHost{
			Settings: testSettingsFromDir(dir),
		},
		Bots: &botsvc.Service[brokerstate.Record]{BotPresence: &BotPresence{}},
	})
	return b, &sent, &now
}

// beat is the recovery beat after a Bot commit's effect is old enough to be
// this process's unattended work, which is how a Bot push is run.
func beat(b *Broker, now *time.Time) {
	*now = now.Add(unattendedPending)
	b.RecoverEffects(context.Background())
}

func commitDecision(t *testing.T, b *Broker, offer pa.PermissionOffer) {
	t.Helper()
	ctx := context.Background()
	tx, err := testSQLite(b.Ledger.Store).ProjectAssistantDatabase().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	bot := pa.Bot{Key: pa.BotKey{MachineID: "m", BotID: "xavia"}, Name: "Xavia"}
	if err = botsvc.BotDecisionIntent(ctx, b.Ledger.Store.Outbox, tx, bot, "chat", offer, MaxBotDecisionPushRunes); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func decisionOffer(state pa.PermissionState) pa.PermissionOffer {
	return pa.PermissionOffer{ID: "decision-1", State: state, Kind: pa.DecisionOfferKind,
		Decision: &pa.DecisionRequest{Question: "Ship it?"}}
}

func TestAPushedDecisionThatClosesIsReplacedQuietly(t *testing.T) {
	b, sent, now := followupBroker(t)
	commitDecision(t, b, decisionOffer(pa.PermissionPending))
	beat(b, now)
	if len(*sent) != 1 {
		t.Fatalf("pushes %d", len(*sent))
	}
	commitDecision(t, b, decisionOffer(pa.PermissionResolved))
	beat(b, now)
	if len(*sent) != 2 {
		t.Fatalf("no retraction: %+v", *sent)
	}
	got := (*sent)[1]
	if got.tag != (*sent)[0].tag || !got.quiet || got.title != "Xavia no longer needs your decision" || got.decision != "" {
		t.Fatalf("retraction %+v", got)
	}
	t.Logf("retraction payload: title=%q body=%q tag=%q quiet=%v", got.title, got.body, got.tag, got.quiet)
	beat(b, now)
	if len(*sent) != 2 {
		t.Fatalf("retracted twice")
	}
}

func TestADecisionThatWasNeverPushedIsNotRetracted(t *testing.T) {
	b, sent, now := followupBroker(t)
	ctx := context.Background()
	b.testNotifications().OnPushEnabled = func(string) bool { return false }
	commitDecision(t, b, decisionOffer(pa.PermissionPending))
	beat(b, now)
	b.testNotifications().OnPushEnabled = nil
	commitDecision(t, b, decisionOffer(pa.PermissionCancelled))
	beat(b, now)
	if len(*sent) != 0 {
		t.Fatalf("a never-shown notification was replaced: %+v", *sent)
	}
	effects, _ := testSQLite(b.Ledger.Store).Tasks.Outbox.Effects(ctx, botsvc.EffectBotDecisionRetract, botsvc.BotDecisionTag("m", "xavia", "decision-1"))
	if len(effects) != 1 || effects[0].Outcome != "never_pushed" {
		t.Fatalf("retraction effect %+v", effects)
	}
}

func TestADecisionIsHeldWhileItsChatIsOnScreenAndPushedAfterwards(t *testing.T) {
	b, sent, now := followupBroker(t)
	b.Bots.BotPresence.Report("xavia", "chat", true, *now)
	commitDecision(t, b, decisionOffer(pa.PermissionPending))
	beat(b, now)
	if len(*sent) != 0 {
		t.Fatalf("pushed while the chat was on screen")
	}
	b.Bots.BotPresence.Report("xavia", "other-chat", true, *now)
	b.Bots.BotPresence.Report("xavia", "chat", false, *now)
	beat(b, now)
	if len(*sent) != 1 || (*sent)[0].quiet {
		t.Fatalf("not pushed after leaving: %+v", *sent)
	}
}

func TestADecisionHeldForAnOpenScreenIsPushedAtTheHoldLimit(t *testing.T) {
	b, sent, now := followupBroker(t)
	commitDecision(t, b, decisionOffer(pa.PermissionPending))
	for i := 0; i < 3; i++ {
		b.Bots.BotPresence.Report("xavia", "chat", true, *now)
		beat(b, now)
	}
	if len(*sent) != 0 {
		t.Fatalf("pushed early")
	}
	*now = now.Add(MaxBotViewingHoldSeconds * time.Second)
	b.Bots.BotPresence.Report("xavia", "chat", true, *now)
	beat(b, now)
	if len(*sent) != 1 {
		t.Fatalf("held past the limit")
	}
}

func TestAnExpiredDecisionIsNotPushed(t *testing.T) {
	b, sent, now := followupBroker(t)
	offer := decisionOffer(pa.PermissionPending)
	offer.ExpiresAt = now.Add(-time.Minute)
	b.testNotifications().OnBotPermission = func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) { return offer, nil }
	commitDecision(t, b, offer)
	beat(b, now)
	if len(*sent) != 0 {
		t.Fatalf("an expired question was pushed")
	}
}

func TestBotPresenceForgetsAReportAfterItsWindow(t *testing.T) {
	p := &BotPresence{}
	at := time.Now()
	p.Report("b", "c", true, at)
	if !p.Viewing("b", "c", at.Add(MaxBotViewingSeconds*time.Second-time.Second)) || p.Viewing("b", "c", at.Add(MaxBotViewingSeconds*time.Second)) {
		t.Fatal("window")
	}
	for i := 0; i < MaxBotViewingChats+5; i++ {
		p.Report("b", string(rune('a'+i%26))+time.Duration(i).String(), true, at)
	}
	if p.Count() > MaxBotViewingChats {
		t.Fatalf("remembered %d chats", p.Count())
	}
}
