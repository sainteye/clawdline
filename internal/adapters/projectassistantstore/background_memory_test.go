package projectassistantstore

import (
	"strings"
	"testing"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestBackgroundWorkerInheritsOwnerMemoryAndRejectsStaleUpdates(t *testing.T) {
	_, s, _ := testDB(t)
	owner := seed(t, s, "owner")
	fence := populate(t, s, owner, pa.EffectAccepted)
	first := pa.MemoryEntry{
		ID: "rule-1", Key: owner.Key, Project: owner.Project,
		Text: "Escalate ambiguous studio photos to the user.", Revision: 1,
		Sources: []pa.MemorySource{{ID: "src-1", Key: owner.Key, Project: owner.Project, Kind: "human", Revision: 1}},
	}
	rev, err := s.Save(testContext, app.MemoryWrite{Command: command(owner.Key, pa.MemorySaveOperation, "save-1"), Entry: first, ExpectedRevision: 1})
	if err != nil {
		t.Fatal(err)
	}
	second := pa.MemoryEntry{
		ID: "rule-2", Key: owner.Key, Project: owner.Project,
		Text: "Temporary rule that will be forgotten.", Revision: rev.Revision,
		Sources: []pa.MemorySource{{ID: "src-2", Key: owner.Key, Project: owner.Project, Kind: "human", Revision: rev.Revision}},
	}
	rev, err = s.Save(testContext, app.MemoryWrite{Command: command(owner.Key, pa.MemorySaveOperation, "save-2"), Entry: second, ExpectedRevision: rev.Revision})
	if err != nil {
		t.Fatal(err)
	}
	rev, err = s.Forget(testContext, app.ForgetRequest{
		Command: command(owner.Key, pa.ForgetOperation, "forget-2"), Project: owner.Project,
		ExpectedRevision: rev.Revision, SourceIDs: []string{"rule-2"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Start a background worker for the owner via add_work.
	now := time.Now().UTC()
	task := pa.BackgroundTask{ID: "bg-1", Fence: fence, OriginTurnID: "turn", Title: "Check rules", Brief: "Review using saved rules.", CreatedAt: now}
	if _, err = s.AdmitBackgroundTask(testContext, command(owner.Key, pa.DispatchOperation, "admit-bg"), task); err != nil {
		t.Fatal(err)
	}
	exported, err := s.Export(testContext, owner.Key)
	if err != nil {
		t.Fatal(err)
	}
	finishTurn := exported.Turns[0]
	finishTurn.State = pa.TurnSucceeded
	exported.Conversation.ActiveTurnID = ""
	if _, err = s.Commit(testContext, app.Mutation{
		Command: command(owner.Key, pa.SendOperation, "finish-origin"), ExpectedVersion: exported.Bot.Version,
		Conversation: &exported.Conversation, Turn: &finishTurn,
		Receipt: pa.Receipt{ID: "finish-origin", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	worker, err := s.StartBackgroundTask(testContext, owner.Key, now)
	if err != nil || worker.BotID != "thread-bg-1" {
		t.Fatalf("worker = %+v, %v", worker, err)
	}

	cur, err := s.Current(testContext, worker)
	if err != nil || cur.Key != worker || cur.Revision != rev.Revision || cur.ForgottenThrough != rev.ForgottenThrough {
		t.Fatalf("worker current memory = %+v, want rev=%d forgotten=%d (err=%v)", cur, rev.Revision, rev.ForgottenThrough, err)
	}
	snap, err := s.Snapshot(testContext, worker)
	if err != nil || !strings.Contains(snap.Text, first.Text) || strings.Contains(snap.Text, second.Text) {
		t.Fatalf("worker snapshot = %q, err=%v", snap.Text, err)
	}
	var seen string
	if err = s.WithCurrent(testContext, worker, rev.Revision, func(got pa.ContextSnapshot) error {
		seen = got.Text
		return nil
	}); err != nil || !strings.Contains(seen, first.Text) || strings.Contains(seen, second.Text) {
		t.Fatalf("WithCurrent = %q, err=%v", seen, err)
	}

	// Owner adds another rule after worker creation: stale revision is refused,
	// current revision delivers the updated owner memory.
	third := pa.MemoryEntry{
		ID: "rule-3", Key: owner.Key, Project: owner.Project,
		Text: "Notify user after rejecting high-probability AI photos.", Revision: rev.Revision,
		Sources: []pa.MemorySource{{ID: "src-3", Key: owner.Key, Project: owner.Project, Kind: "human", Revision: rev.Revision}},
	}
	nextRev, err := s.Save(testContext, app.MemoryWrite{Command: command(owner.Key, pa.MemorySaveOperation, "save-3"), Entry: third, ExpectedRevision: rev.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.WithCurrent(testContext, worker, rev.Revision, func(pa.ContextSnapshot) error { return nil }); pa.Code(err) != pa.ContextStale {
		t.Fatalf("stale worker WithCurrent = %v, want pa_context_stale", err)
	}
	seen = ""
	if err = s.WithCurrent(testContext, worker, nextRev.Revision, func(got pa.ContextSnapshot) error {
		seen = got.Text
		return nil
	}); err != nil || !strings.Contains(seen, third.Text) {
		t.Fatalf("updated worker WithCurrent = %q, err=%v", seen, err)
	}

	// Direct store reads on the worker key match owner memory; direct memory
	// writes on a worker key are refused so the worker cannot diverge.
	idx, err := s.MemoryIndex(testContext, worker)
	if err != nil || idx.Revision != nextRev.Revision || len(idx.Entries) != 2 {
		t.Fatalf("worker direct MemoryIndex = %+v, %v", idx, err)
	}
	viewState, _, detailText, err := s.ReadMemory(testContext, worker, "rule-1")
	if err != nil || viewState.Key != worker || detailText != first.Text {
		t.Fatalf("worker direct ReadMemory = %+v %q %v", viewState, detailText, err)
	}
	workerWrite := pa.MemoryEntry{
		ID: "bad-worker-write", Key: worker, Project: owner.Project,
		Text: "Must never write directly to worker.", Revision: nextRev.Revision,
		Sources: []pa.MemorySource{{ID: "src-w", Key: worker, Project: owner.Project, Kind: "bot", Revision: nextRev.Revision}},
	}
	if _, err = s.Save(testContext, app.MemoryWrite{Command: command(worker, pa.MemorySaveOperation, "save-worker"), Entry: workerWrite, ExpectedRevision: nextRev.Revision}); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("direct worker Save = %v, want pa_scope_denied", err)
	}
	if _, err = s.Forget(testContext, app.ForgetRequest{Command: command(worker, pa.ForgetOperation, "forget-worker"), Project: owner.Project, ExpectedRevision: nextRev.Revision, SourceIDs: []string{"rule-1"}}); pa.Code(err) != pa.ScopeDenied {
		t.Fatalf("direct worker Forget = %v, want pa_scope_denied", err)
	}
}

func TestInstallerMigratesSchema18ToMainPeerRequests(t *testing.T) {
	db, s, _ := testDB(t)
	visible := seed(t, s, "visible")
	hidden := seed(t, s, "hidden")
	hidden.Hidden = true
	hidden.Version++
	if _, err := s.Commit(testContext, app.Mutation{
		Command: command(hidden.Key, pa.EditOperation, "hide"), ExpectedVersion: hidden.Version - 1,
		Bot: &hidden, Receipt: pa.Receipt{ID: "hide", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	// Seed a real background worker row alongside visible and hidden Bots.
	now := time.Now().UTC()
	fence := populate(t, s, visible, pa.EffectAccepted)
	task := pa.BackgroundTask{ID: "mig-bg", Fence: fence, OriginTurnID: "turn", Title: "Check", Brief: "Brief", CreatedAt: now}
	if _, err := s.AdmitBackgroundTask(testContext, command(visible.Key, pa.DispatchOperation, "admit-mig"), task); err != nil {
		t.Fatal(err)
	}
	exported, err := s.Export(testContext, visible.Key)
	if err != nil {
		t.Fatal(err)
	}
	doneTurn := exported.Turns[0]
	doneTurn.State = pa.TurnSucceeded
	exported.Conversation.ActiveTurnID = ""
	if _, err = s.Commit(testContext, app.Mutation{
		Command: command(visible.Key, pa.SendOperation, "done-mig"), ExpectedVersion: exported.Bot.Version,
		Conversation: &exported.Conversation, Turn: &doneTurn, Receipt: pa.Receipt{ID: "done-mig", State: pa.EffectDelivered},
	}); err != nil {
		t.Fatal(err)
	}
	worker, err := s.StartBackgroundTask(testContext, visible.Key, now)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate pre-v19 states: visible=0, hidden=1, worker=1.
	useBackgroundPeerWorker(t, s, visible.Key)
	if _, err := db.ExecContext(testContext, `UPDATE project_assistant_bots SET peer_requests_in_main=1 WHERE machine=? AND bot IN (?,?)`,
		visible.Key.MachineID, hidden.Key.BotID, worker.BotID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(testContext, `UPDATE project_assistant_schema SET version=18 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err := (Installer{}).Install(testContext, db); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := db.QueryRowContext(testContext, `SELECT version FROM project_assistant_schema WHERE id=1`).Scan(&version); err != nil || version != pa.SchemaVersion {
		t.Fatalf("schema version = %d, %v", version, err)
	}
	for _, tc := range []struct {
		key  pa.BotKey
		want int
	}{
		{visible.Key, 1},
		{hidden.Key, 0},
		{worker, 0},
	} {
		var main int
		if err := db.QueryRowContext(testContext, `SELECT peer_requests_in_main FROM project_assistant_bots WHERE machine=? AND bot=?`, tc.key.MachineID, tc.key.BotID).Scan(&main); err != nil || main != tc.want {
			t.Fatalf("bot %s peer_requests_in_main = %d, want %d (err=%v)", tc.key.BotID, main, tc.want, err)
		}
	}
}
