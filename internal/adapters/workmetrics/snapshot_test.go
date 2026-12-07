package workmetrics

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/workmetrics"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestWorkMetricsJoinsRequestsToOpenedWorkersAndActionNotes(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	db := s.ProjectAssistantDatabase()
	if err := (projectassistantstore.Installer{}).Install(t.Context(), db); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 2, 1, 2, 0, 0, 0, time.UTC)
	handoff := at.Add(time.Minute)
	landed := at.Add(5 * time.Minute)
	dev := at.Add(7 * time.Minute)
	now := at.Add(time.Hour)
	sha := strings.Repeat("a", 40)
	key := func(bot string) pa.BotKey { return pa.BotKey{MachineID: "machine", BotID: bot} }
	fence := func(bot string) pa.Fence { return pa.Fence{Key: key(bot), ConversationID: bot + "-conversation"} }
	put := func(bot, coll, id string, data any) {
		writeFixture(t, db, `INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data) VALUES('machine',?,?,?,?,?)`, bot, coll, id, 1, encodeFixture(t, data))
	}
	put("lead", "Turns", "start", pa.Turn{ID: "start", MessageID: "message", Origin: pa.UserOrigin, Fence: fence("lead")})
	put("lead", "Messages", "message", pa.Message{ID: "message", TurnID: "start", Kind: pa.UserMessage, At: at, Text: "Fixture"})
	put("maker", "Turns", "receive", pa.Turn{ID: "receive", Fence: fence("maker"), Origin: pa.BotRequestOrigin, ExchangeID: "thread", StartedAt: &handoff})
	for _, id := range []string{"thread", "supplement"} {
		x := pa.Exchange{ID: id, Source: pa.ExchangeEndpoint{Key: key("lead")}, Target: pa.ExchangeEndpoint{Key: key("maker")}, SourceTurnID: "start", RequestTurnID: "receive"}
		writeFixture(t, db, `INSERT INTO project_assistant_exchanges(machine,id,source,target,outstanding,revision,data) VALUES('machine',?,'lead','maker',0,1,?)`, id, encodeFixture(t, x))
	}
	offer := pa.PermissionOffer{ID: "question", Kind: pa.DecisionOfferKind, TurnID: "receive", Decision: &pa.DecisionRequest{Question: "Proceed?"}}
	put("maker", "Permissions", offer.ID, offer)
	for _, id := range []string{"asked", "replayed"} {
		writeFixture(t, db, `INSERT INTO project_assistant_events(machine,bot,event_id,data) VALUES('machine','maker',?,?)`,
			id, encodeFixture(t, pa.Event{Kind: pa.PermissionOffered, Permission: &offer, At: handoff}))
	}
	writeFixture(t, db, `INSERT INTO broker_root_assignments(id,state,record,created_at,updated_at) VALUES('root','briefed',?,?,?)`,
		encodeFixture(t, map[string]any{"id": "root", "executor": map[string]any{"terminal_id": "root-terminal", "opened_at": handoff.Unix()},
			"bot_owner": map[string]any{"turn_id": "receive", "fence": fence("maker")}}), handoff.Unix(), handoff.Unix())
	for _, kind := range []string{"agent", "callback"} {
		writeFixture(t, db, `INSERT INTO broker_tasks(id,project,assistant,state,created_at,updated_at,secret_hash,record)
			VALUES(?,'/fixture','agent','success',?,?,'irrelevant',?)`, kind, handoff.Unix(), landed.Unix(),
			encodeFixture(t, map[string]any{"task_id": kind, "kind": kind, "state": "success", "root_terminal_id": "root-terminal",
				"spawned_at": handoff, "child_conversation_id": kind + "-conversation",
				"landing": map[string]any{"state": "landed", "target": "main", "commit": sha, "target_commit": sha, "at": landed}}))
	}
	for _, kind := range []string{"action", "read"} {
		writeFixture(t, db, `INSERT INTO human_interventions(id,source_conversation,source_label,target_conversation,target_session,kind,title,summary,action,reason,detail,options,document_url,created_at)
			VALUES(?,'agent-conversation','','agent-conversation','agent-terminal',?,'','','','','','[]','',?)`, kind, kind, handoff.Unix())
	}
	status := contract.UpdateStatus{Running: contract.BuildStamp{Version: "v1.0.0-dev.aaaaaaa", Stamp: sha},
		Apply: &contract.UpdateApply{State: contract.UpdateApplyStateHealthy, To: "v1.0.0-dev.aaaaaaa", At: dev.Format(time.RFC3339)}}
	got, err := NewReader(s.ProjectAssistantReader())(t.Context(), workmetrics.Window{Since: at, Until: handoff}, now, status)
	if err != nil {
		t.Fatal(err)
	}
	if got.Requests != 1 || got.Handoffs != 3 || got.Interruptions != 2 ||
		got.Main.Samples != 1 || got.Main.MedianSeconds == nil || *got.Main.MedianSeconds != 300 ||
		got.Dev.Samples != 1 || got.Dev.MedianSeconds == nil || *got.Dev.MedianSeconds != 420 {
		t.Fatalf("joined report: %+v", got)
	}
	status.Running.Stamp = strings.Repeat("b", 40)
	got, err = NewReader(s.ProjectAssistantReader())(t.Context(), got.Window, now, status)
	if err != nil || got.Dev.Samples != 0 || got.Dev.MedianSeconds != nil {
		t.Fatalf("wrong dev stamp dated a deployment: %+v, %v", got, err)
	}
}

func writeFixture(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

func encodeFixture(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
