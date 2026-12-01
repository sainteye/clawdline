package projectassistantstore

import (
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// One Bot whose stored chat no longer decodes does not hide every other Bot's
// question cards: its row is skipped, and the card is still found.
func TestAnUnreadableBotDoesNotHideAnotherBotsCard(t *testing.T) {
	db, s, _ := testDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	fence := pa.Fence{Key: pa.BotKey{MachineID: "m", BotID: "xavia"}, Project: pa.ProjectScope{MachineID: "m", ProjectID: "p", CanonicalID: "/code/p"},
		ConversationID: "chat-1", BindingID: "b1", Generation: 1}
	a := aggregate{
		Bot:          pa.Bot{Key: fence.Key, Lead: true},
		Conversation: pa.Conversation{ID: "chat-1", BindingID: "b1"},
		Bindings:     map[string]pa.ExecutionBinding{"b1": {Fence: fence, NativeSessionID: "native-1"}},
		Permissions: map[string]pa.PermissionOffer{"card-1": {ID: "card-1", Fence: fence, Kind: pa.DecisionOfferKind, State: pa.PermissionResolved,
			Decision: &pa.DecisionRequest{Question: "Open it?", AnswerText: "Yes"}}},
		Messages: []pa.Message{{ID: "reply-1", Seq: 1, Kind: pa.UserMessage, At: now.Add(-time.Minute), DecisionReply: &pa.DecisionReply{OfferID: "card-1", Answer: "Yes"}}},
	}
	insertStoredAggregate(t, db, a)
	// "atlas" sorts before "xavia" and also names card-1, so the broken row
	// is read first.
	if _, err := db.ExecContext(testContext, `INSERT INTO project_assistant_bots(machine,bot,version,data) VALUES('m','atlas',1,'{not json')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(testContext, `INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data) VALUES('m','atlas','Permissions','card-1',0,'{}')`); err != nil {
		t.Fatal(err)
	}
	got, err := s.DecisionAuthority(testContext, "m", "native-1", "card-1", now, time.Hour)
	if err != nil || got.OfferID != "card-1" || got.BotID != "xavia" || !got.Lead {
		t.Fatalf("the card behind an unreadable Bot = %+v, %v", got, err)
	}
	if _, err := s.DecisionAuthority(testContext, "other-machine", "native-1", "card-1", now, time.Hour); !isDecisionRefusal(err, pa.DecisionUnknown) {
		t.Fatalf("another machine's card = %v", err)
	}
	if _, err := db.ExecContext(testContext, `UPDATE project_assistant_bots SET data=json_set(CAST(data AS TEXT),'$.Bot.lead',json('false')) WHERE machine='m' AND bot='xavia'`); err != nil {
		t.Fatal(err)
	}
	got, err = s.DecisionAuthority(testContext, "m", "native-1", "card-1", now, time.Hour)
	if err != nil || got.Lead {
		t.Fatalf("a former lead's answered card = %+v, %v", got, err)
	}
	if _, err := s.DecisionAuthority(testContext, "m", "native-1", "card-2", now, time.Hour); !isDecisionRefusal(err, pa.DecisionUnknown) {
		t.Fatalf("an unknown card beside an unreadable Bot = %v", err)
	}
}

func isDecisionRefusal(err error, code string) bool {
	r, ok := err.(*pa.DecisionRefusal)
	return ok && r.Code == code
}
