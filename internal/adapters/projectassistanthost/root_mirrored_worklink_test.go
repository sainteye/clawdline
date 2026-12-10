package projectassistanthost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// TestMirroredPeerRootWorkLinkSettlesWhenRootEnds reproduces the incident where
// a private thread Bot owns a Root Assignment while the dispatching team Bot's
// main chat holds a mirrored peer-dispatch WorkLink for the same Root.
// Delivery, closure without delivery, failure, and startup reconciliation must
// all settle every Bot's WorkLink so the team Bot's strip count becomes nil.
func TestMirroredPeerRootWorkLinkSettlesWhenRootEnds(t *testing.T) {
	t.Run("live delivered and closed", func(t *testing.T) {
		ctx := t.Context()
		f, opener, worker, roots := openPeerRootsWithMirroredLinks(t, "mirrored-delivered")
		a := roots[0]
		row := fixtureRootSession(a, time.Now().UTC().Add(time.Second))
		now := row.Observation.ObservedAt
		f.rawBroker.Ledger.Clock = func() time.Time { return now }
		f.rawBroker.Host.Live = func(context.Context) []session.Session { return []session.Session{row} }

		// Sanity check: before settlement, the team Bot's strip shows 1 running work.
		before := botSummary(t, f, opener.Key)
		if before.DispatchedWork == nil || before.DispatchedWork.Running != 1 {
			t.Fatalf("before delivery, team Bot DispatchedWork = %+v, want Running=1", before.DispatchedWork)
		}

		// Deliver via session report with close=ready, then record Root closure.
		closeDecision := session.ReportClose{Decision: "ready"}
		if _, err := f.rawBroker.ReportSessionDeliveryWithClose(ctx, row.ID, "Delivered the fix on main.", "", contract.BrokerSessionDeliveryLanding{}, closeDecision); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
		f.rawBroker.RecoverEffects(ctx)
		completion := fixtureReceive(t, f.p.sessions)
		completionPrompt := fixtureReceive(t, f.p.sent)
		if completion.q.Bot.Key != worker.Key {
			t.Fatalf("delivery review went to %s, want thread worker %s", completion.q.Bot.Key.BotID, worker.Key.BotID)
		}
		completion.reply <- app.PromptResult{FinalText: "Reviewed the Root delivery."}
		fixtureEventually(t, func() bool {
			turn, err := f.h.store.Turn(ctx, worker.Key, completionPrompt.Turn.ID)
			return err == nil && turn.State == pa.TurnSucceeded
		})
		now = now.Add(5 * time.Second)
		if err := f.rawBroker.Beat.RecordRootClosure(ctx, a.ID, row, "close", false); err != nil {
			t.Fatal(err)
		}

		assertMirroredRootSettled(t, f, opener.Key, worker.Key, a.ID, pa.WorkCompleted, pa.WorkCompleted)
		// The team Bot must not receive a delivery result message or wake a review turn.
		teamExport, err := f.h.store.Export(ctx, opener.Key)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range teamExport.Messages {
			if m.Kind == pa.WorkMessage {
				t.Fatalf("team Bot unexpectedly received a work result message: %+v", m)
			}
		}
	})

	t.Run("live closed without delivery", func(t *testing.T) {
		ctx := t.Context()
		f, opener, worker, roots := openPeerRootsWithMirroredLinks(t, "mirrored-closed")
		a := roots[0]
		row := fixtureRootSession(a, time.Now().UTC().Add(time.Second))
		f.rawBroker.Ledger.Clock = func() time.Time { return row.Observation.ObservedAt }
		f.rawBroker.Host.Live = func(context.Context) []session.Session { return []session.Session{row} }

		if err := f.rawBroker.Beat.RecordRootClosure(ctx, a.ID, row, "close", false); err != nil {
			t.Fatal(err)
		}

		assertMirroredRootSettled(t, f, opener.Key, worker.Key, a.ID, pa.WorkUnknown, pa.WorkUnknown)
	})

	t.Run("startup repair settles already stuck delivered and closed mirrored links", func(t *testing.T) {
		ctx := t.Context()
		f, opener, worker, roots := openPeerRootsWithMirroredLinks(t, "mirrored-repair-delivered", "mirrored-repair-closed")
		aDelivered, aClosed := roots[0], roots[1]

		now := time.Now().UTC().Add(time.Minute)
		f.rawBroker.Ledger.Clock = func() time.Time { return now }

		// Simulate the exact on-Mac DB state before our fix:
		// 1) aDelivered: owner (thread) is already completed, team Bot is still executing,
		//    broker_root_assignments has delivered_at > 0 and closure set.
		markOwnerLinkState(t, f, worker.Key, aDelivered.ID, pa.WorkCompleted, now)
		markRootRowTerminal(t, f, aDelivered, now.Unix(), true, false)

		// 2) aClosed: owner (thread) is already unknown, team Bot is still executing,
		//    broker_root_assignments has delivered_at == 0 and closure set.
		markOwnerLinkState(t, f, worker.Key, aClosed.ID, pa.WorkUnknown, now)
		markRootRowTerminal(t, f, aClosed, 0, true, false)

		ids, err := workRepairStore(f.h).ClosedRootWorkRepairs(ctx, opener.Key.MachineID, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(ids) != 2 {
			t.Fatalf("ClosedRootWorkRepairs before repair = %v, want 2 IDs (%s, %s)", ids, aDelivered.ID, aClosed.ID)
		}

		f.h.reconcileSettledWork(ctx)

		assertMirroredRootSettled(t, f, opener.Key, worker.Key, aDelivered.ID, pa.WorkCompleted, pa.WorkCompleted)
		assertMirroredRootSettled(t, f, opener.Key, worker.Key, aClosed.ID, pa.WorkUnknown, pa.WorkUnknown)

		if ids, err = workRepairStore(f.h).ClosedRootWorkRepairs(ctx, opener.Key.MachineID, ""); err != nil || len(ids) != 0 {
			t.Fatalf("ClosedRootWorkRepairs after repair = %v %v, want empty", ids, err)
		}
	})

	t.Run("legacy ResolveRootOpener transfer on delivery settles team Bot link", func(t *testing.T) {
		ctx := t.Context()
		f, opener, worker, roots := openPeerRootsWithMirroredLinks(t, "mirrored-legacy-transfer")
		a := roots[0]
		// Rewrite broker_root_assignments.bot_owner back to the pre-4051daf6
		// main-chat owner so ResolveRootOpener runs live during delivery.
		a.BotOwner.Fence.Key, a.BotOwner.Fence.ConversationID = opener.Key, opener.ConversationID
		a.BotOwner.TurnID = app.PeerDispatchNoticePrefix + a.RequestID
		if _, err := f.rawBroker.Ledger.Store.Handovers.UpdateOpened(ctx, ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
			var err error
			o.Record, err = json.Marshal(a)
			return &o, nil, err
		}); err != nil {
			t.Fatal(err)
		}

		row := fixtureRootSession(a, time.Now().UTC().Add(time.Second))
		now := row.Observation.ObservedAt
		f.rawBroker.Ledger.Clock = func() time.Time { return now }
		f.rawBroker.Host.Live = func(context.Context) []session.Session { return []session.Session{row} }

		// Inject a failure before invoking the host delivery sink on attempt 1 to
		// verify outbox retry converges both Bots (mid-settlement partial-write retry
		// is covered directly in internal/app/projectassistant/work_receipt_test.go).
		over := cloneAssistantBridge(f.rawBroker.Bots.CurrentAssistantBridge())
		origDelivered := over.OnRootDelivered
		attempts := 0
		over.OnRootDelivered = func(ctx context.Context, d botsvc.AssistantRootDelivery) error {
			attempts++
			if attempts == 1 {
				return errors.New("injected transient delivery effect failure")
			}
			return origDelivered(ctx, d)
		}
		f.rawBroker.Bots.SetAssistantBridge(over)

		closeDecision := session.ReportClose{Decision: "ready"}
		if _, err := f.rawBroker.ReportSessionDeliveryWithClose(ctx, row.ID, "Legacy Root delivered.", "", contract.BrokerSessionDeliveryLanding{}, closeDecision); err != nil {
			t.Fatal(err)
		}
		// First immediate delivery attempt failed; team Bot link stays executing until retry succeeds.
		if got := botSummary(t, f, opener.Key); got.DispatchedWork == nil || got.DispatchedWork.Running != 1 {
			t.Fatalf("after failed attempt 1, team Bot DispatchedWork = %+v, want Running=1", got.DispatchedWork)
		}

		now = now.Add(time.Minute)
		f.rawBroker.RecoverEffects(ctx)
		completion := fixtureReceive(t, f.p.sessions)
		completionPrompt := fixtureReceive(t, f.p.sent)
		if completion.q.Bot.Key != worker.Key {
			t.Fatalf("delivery review went to %s, want thread worker %s", completion.q.Bot.Key.BotID, worker.Key.BotID)
		}
		completion.reply <- app.PromptResult{FinalText: "Reviewed legacy delivery."}
		fixtureEventually(t, func() bool {
			turn, err := f.h.store.Turn(ctx, worker.Key, completionPrompt.Turn.ID)
			return err == nil && turn.State == pa.TurnSucceeded
		})
		now = now.Add(5 * time.Second)
		if err := f.rawBroker.Beat.RecordRootClosure(ctx, a.ID, row, "close", false); err != nil {
			t.Fatal(err)
		}
		if attempts != 2 {
			t.Fatalf("delivery attempts = %d, want 2", attempts)
		}
		assertMirroredRootSettled(t, f, opener.Key, worker.Key, a.ID, pa.WorkCompleted, pa.WorkCompleted)
	})

	t.Run("closing already delivered Root settles stuck mirrored team link immediately", func(t *testing.T) {
		ctx := t.Context()
		f, opener, worker, roots := openPeerRootsWithMirroredLinks(t, "close-old-del")
		a := roots[0]
		now := time.Now().UTC().Add(time.Minute)
		f.rawBroker.Ledger.Clock = func() time.Time { return now }

		// Simulate an older binary having already delivered to owner (DeliveredAt > 0,
		// owner link completed) while leaving the team Bot's mirrored link executing.
		markOwnerLinkState(t, f, worker.Key, a.ID, pa.WorkCompleted, now)
		markRootRowTerminal(t, f, a, now.Unix(), false, false)

		row := fixtureRootSession(a, now)
		if err := f.rawBroker.Beat.RecordRootClosure(ctx, a.ID, row, "close", false); err != nil {
			t.Fatal(err)
		}
		// Must settle immediately via EffectAssistantRootReconciled without needing restart,
		// without waking another review turn, and without posting a work message in opener.
		assertMirroredRootSettled(t, f, opener.Key, worker.Key, a.ID, pa.WorkCompleted, pa.WorkCompleted)
		teamExport, err := f.h.store.Export(ctx, opener.Key)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range teamExport.Messages {
			if m.Kind == pa.WorkMessage {
				t.Fatalf("team Bot unexpectedly received a work result message on close: %+v", m)
			}
		}
		select {
		case unexpected := <-f.p.sessions:
			t.Fatalf("unexpected review turn woken on close of delivered Root: %s", unexpected.q.Bot.Key.BotID)
		default:
		}
	})

	t.Run("replaying SyncRootOpening on legacy delivered Root without result message settles both Bots", func(t *testing.T) {
		ctx := t.Context()
		f, opener, worker, roots := openPeerRootsWithMirroredLinks(t, "replay-del")
		a := roots[0]
		now := time.Now().UTC().Add(time.Minute)
		f.rawBroker.Ledger.Clock = func() time.Time { return now }

		// Also verify a stale WorkUnknown on owner upgrades to WorkCompleted on replay.
		markOwnerLinkState(t, f, worker.Key, a.ID, pa.WorkUnknown, now.Add(-time.Second))

		// Rewrite broker_root_assignments to a pre-4051daf6 main-chat owner with
		// DeliveredAt > 0 while worker's link is still executing (and has no result message).
		a.BotOwner.Fence.Key, a.BotOwner.Fence.ConversationID = opener.Key, opener.ConversationID
		a.BotOwner.TurnID = app.PeerDispatchNoticePrefix + a.RequestID
		a.BotOwner.DeliveredAt = now.Unix()
		a.BotOwner.DeliveryID = "legacy-report-1"
		if _, err := f.rawBroker.Ledger.Store.Handovers.UpdateOpened(ctx, ledger.TableRootAssignments, a.ID, func(o ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
			var err error
			o.Record, err = json.Marshal(a)
			return &o, nil, err
		}); err != nil {
			t.Fatal(err)
		}

		// SyncRootOpening runs ResolveRootOpener -> moves owner to worker -> must
		// delegate to terminal reconciliation so missing result message is cleared
		// instead of failing validateAggregate with pa_scope_denied: work_message.
		if err := f.h.bridge.SyncRootOpening(ctx, a.ID); err != nil {
			t.Fatalf("SyncRootOpening on legacy delivered Root failed: %v", err)
		}
		assertMirroredRootSettled(t, f, opener.Key, worker.Key, a.ID, pa.WorkCompleted, pa.WorkCompleted)
	})
}

func openPeerRootsWithMirroredLinks(t *testing.T, keys ...string) (*hostFixture, pa.Bot, pa.Bot, []model.RootAssignment) {
	t.Helper()
	ctx := t.Context()
	f := newHostFixture(t)
	f.o.Reader = f.o.Database
	f.o.ReadViewByteLimit = cloudops.ReadPlaintextBytesLimit
	f.setBrokerType(func(context.Context, string, string) error { return nil })
	f.start(t)
	f.enable(t)
	opener, requester := f.create(t, "Atlas"), f.create(t, "Xavia")
	useBackgroundPeerWorker(t, f, opener.Key)
	if _, err := f.send(t, requester, "Please ask Atlas to open a Root."); err != nil {
		t.Fatal(err)
	}
	asker := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	x, err := asker.q.Tools.(peerWorkTools).MessageBot(ctx, pa.BotMessageRequest{
		TargetBotID: opener.Key.BotID, Text: "Open independent Roots for this fix.", IdempotencyKey: "ask-" + keys[0],
	})
	if err != nil {
		t.Fatal(err)
	}
	asker.reply <- app.PromptResult{FinalText: "Asked Atlas."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, requester.Key, x.SourceTurnID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	f.h.tickBackgroundTasks(ctx)
	workerSess := fixtureReceive(t, f.p.sessions)
	request := fixtureReceive(t, f.p.sent)
	if workerSess.q.Bot.Key == opener.Key || request.Turn.Origin != pa.BotRequestOrigin {
		t.Fatalf("wanted private thread worker, got %+v", request.Turn)
	}
	choice := pa.WithDispatchChoice(ctx, pa.DispatchChoice{Mode: pa.DispatchModeRoot})
	roots := make([]model.RootAssignment, 0, len(keys))
	for _, key := range keys {
		link, err := workerSess.q.Tools.(peerWorkTools).Dispatch(choice, key, "Fix mirrored Root work links "+key, "Settle every Bot link.", []string{})
		if err != nil {
			t.Fatal(err)
		}
		waitHostRootBrief(t, f.rawBroker, link.ID)
		a, err := f.rawBroker.Coordination.RootAssignmentByID(ctx, link.ID)
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, a)
	}
	workerSess.reply <- app.PromptResult{FinalText: "Opened the Roots."}
	fixtureEventually(t, func() bool {
		turn, err := f.h.store.Turn(ctx, workerSess.q.Bot.Key, request.Turn.ID)
		return err == nil && turn.State == pa.TurnSucceeded
	})
	peerReply := fixtureReceive(t, f.p.sessions)
	fixtureReceive(t, f.p.sent)
	peerReply.reply <- app.PromptResult{FinalText: "Noted."}
	for _, a := range roots {
		seedMirroredTeamRootLink(t, f, opener, a)
	}
	return f, opener, workerSess.q.Bot, roots
}

// seedMirroredTeamRootLink writes the pre-4051daf6 peer-dispatch notice turn
// and executing WorkLink into the team Bot's main chat, reproducing the exact
// state left behind when ResolveRootOpener moved BotOwner to the thread Bot.
func seedMirroredTeamRootLink(t *testing.T, f *hostFixture, teamBot pa.Bot, a model.RootAssignment) {
	t.Helper()
	ctx := t.Context()
	x, err := f.h.store.Export(ctx, teamBot.Key)
	if err != nil {
		t.Fatal(err)
	}
	fence := pa.Fence{
		Key:            x.Bot.Key,
		Project:        x.Bot.Project,
		ConversationID: x.Conversation.ID,
		BindingID:      x.Conversation.BindingID,
		Generation:     x.Conversation.Generation,
	}
	turnID := app.PeerDispatchNoticePrefix + a.RequestID
	now := time.Now().UTC()
	conv := x.Conversation
	conv.LastMessageSeq++
	msg := pa.Message{
		ID:     turnID,
		Fence:  fence,
		TurnID: turnID,
		Seq:    conv.LastMessageSeq,
		Kind:   pa.NoticeMessage,
		Text:   "Peer dispatch: " + a.Label,
		At:     now,
	}
	turn := pa.Turn{
		ID:             turnID,
		Fence:          fence,
		MessageID:      turnID,
		State:          pa.TurnSucceeded,
		Origin:         pa.HostNoticeOrigin,
		IdempotencyKey: turnID,
		MemoryRevision: x.Memory.Revision,
		Instructions:   x.Bot.Instructions,
	}
	link := pa.WorkLink{
		ID:             a.ID,
		TaskID:         a.ID,
		Fence:          fence,
		TurnID:         turnID,
		State:          pa.WorkExecuting,
		Title:          a.Label,
		WorkerTerminal: a.Executor.TerminalID,
		Project:        "clawdline",
		StartedAt:      now,
	}
	bot := x.Bot
	bot.Version++
	bot.UpdatedAt = now
	sum := sha256.Sum256([]byte("seed-mirrored-" + a.ID))
	cmd := pa.Command{Key: teamBot.Key, Operation: pa.DispatchOperation, IdempotencyKey: "seed-mirrored-" + a.ID, ContentHash: hex.EncodeToString(sum[:])}
	if _, err := f.h.store.Commit(ctx, app.Mutation{
		Command:         cmd,
		ExpectedVersion: x.Bot.Version,
		Bot:             &bot,
		Conversation:    &conv,
		Turn:            &turn,
		Messages:        []pa.Message{msg},
		WorkLinks:       []pa.WorkLink{link},
		Receipt:         pa.Receipt{ID: cmd.IdempotencyKey, Command: cmd, State: pa.EffectDelivered, ResourceID: a.ID},
		Events: []pa.Event{
			{Version: pa.ContractVersion, ID: "seed-msg-" + a.ID, Fence: fence, Kind: pa.MessageCreated, Message: &msg, At: now},
			{Version: pa.ContractVersion, ID: "seed-turn-" + a.ID, Fence: fence, Kind: pa.TurnUpdated, Turn: &turn, At: now},
			{Version: pa.ContractVersion, ID: "seed-work-" + a.ID, Fence: fence, Kind: pa.WorkUpdated, Work: &link, At: now},
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func markOwnerLinkState(t *testing.T, f *hostFixture, ownerKey pa.BotKey, assignmentID string, state pa.WorkState, finishedAt time.Time) {
	t.Helper()
	ctx := t.Context()
	x, err := f.h.store.Export(ctx, ownerKey)
	if err != nil {
		t.Fatal(err)
	}
	var link pa.WorkLink
	found := false
	for _, wl := range x.WorkLinks {
		if wl.ID == assignmentID {
			link = wl
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing owner WorkLink %s on %s", assignmentID, ownerKey.BotID)
	}
	link.State = state
	link.FinishedAt = finishedAt
	bot := x.Bot
	bot.Version++
	bot.UpdatedAt = finishedAt
	sum := sha256.Sum256([]byte("mark-owner-" + assignmentID + "-" + string(state)))
	cmd := pa.Command{Key: ownerKey, Operation: pa.DispatchOperation, IdempotencyKey: "mark-owner-" + assignmentID + "-" + string(state), ContentHash: hex.EncodeToString(sum[:])}
	if _, err := f.h.store.Commit(ctx, app.Mutation{
		Command:         cmd,
		ExpectedVersion: x.Bot.Version,
		Bot:             &bot,
		WorkLinks:       []pa.WorkLink{link},
		Receipt:         pa.Receipt{ID: cmd.IdempotencyKey, Command: cmd, State: pa.EffectDelivered, ResourceID: assignmentID},
		Events:          []pa.Event{{Version: pa.ContractVersion, ID: "mark-work-" + assignmentID, Fence: link.Fence, Kind: pa.WorkUpdated, Work: &link, At: finishedAt}},
	}); err != nil {
		t.Fatal(err)
	}
}

func markRootRowTerminal(t *testing.T, f *hostFixture, a model.RootAssignment, deliveredAt int64, closed, failed bool) {
	t.Helper()
	if deliveredAt > 0 {
		if _, err := f.o.Database.Exec(`UPDATE broker_root_assignments SET record=json_set(CAST(record AS TEXT),'$.bot_owner.delivered_at',?) WHERE id=?`, deliveredAt, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	if closed {
		closure := `{"terminal_id":"` + a.Executor.TerminalID + `","method":"close","forced":false,"safe":true,"closed_at":` + strconv.FormatInt(time.Now().UTC().Unix(), 10) + `}`
		if _, err := f.o.Database.Exec(`UPDATE broker_root_assignments SET record=json_set(CAST(record AS TEXT),'$.closure',json(?)) WHERE id=?`, closure, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	if failed {
		if _, err := f.o.Database.Exec(`UPDATE broker_root_assignments SET state='failed', record=json_set(CAST(record AS TEXT),'$.state','failed','$.failure','spawn failed') WHERE id=?`, a.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func fixtureRootSession(a model.RootAssignment, at time.Time) session.Session {
	return session.Session{
		ID:             a.Executor.TerminalID,
		Assistant:      session.Assistant(a.Assistant),
		Backend:        session.Backend(a.Executor.Backend),
		ConversationID: "fixture-root-" + a.ID,
		State:          session.StateIdle,
		Evidence:       session.EvidenceRegistry,
		Observation:    session.Observation{Freshness: session.FreshnessCurrent, ObservedAt: at},
	}
}

func botSummary(t *testing.T, f *hostFixture, key pa.BotKey) pa.BotSummary {
	t.Helper()
	page, err := f.h.store.List(t.Context(), pa.ListBots{MachineID: key.MachineID, PageSize: pa.MaxPageRows})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range page.Items {
		if item.Bot.Key == key {
			return item
		}
	}
	t.Fatalf("bot %s missing from List", key.BotID)
	return pa.BotSummary{}
}

func assertMirroredRootSettled(t *testing.T, f *hostFixture, teamKey, workerKey pa.BotKey, assignmentID string, wantWorkerState, wantTeamState pa.WorkState) {
	t.Helper()
	ctx := t.Context()
	find := func(key pa.BotKey) pa.WorkLink {
		x, err := f.h.store.Export(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		for _, wl := range x.WorkLinks {
			if wl.ID == assignmentID {
				return wl
			}
		}
		t.Fatalf("WorkLink %s missing on %s", assignmentID, key.BotID)
		return pa.WorkLink{}
	}
	workerLink := find(workerKey)
	if workerLink.State != wantWorkerState {
		t.Fatalf("owner thread WorkLink %s state = %s, want %s", assignmentID, workerLink.State, wantWorkerState)
	}
	teamLink := find(teamKey)
	if teamLink.State != wantTeamState {
		t.Fatalf("team Bot mirrored WorkLink %s state = %s, want %s", assignmentID, teamLink.State, wantTeamState)
	}
	if wantTeamState == pa.WorkCompleted && !pa.SettledLanding(teamLink.Landing) {
		t.Fatalf("team Bot mirrored WorkLink %s landing = %q, want settled landing so DispatchedWork is nil", assignmentID, teamLink.Landing)
	}
	summary := botSummary(t, f, teamKey)
	if summary.DispatchedWork != nil {
		t.Fatalf("team Bot DispatchedWork = %+v, want nil", summary.DispatchedWork)
	}
	if summary.ActiveWork != 0 {
		t.Fatalf("team Bot ActiveWork = %d, want 0", summary.ActiveWork)
	}
	xTeam, err := f.h.store.Export(ctx, teamKey)
	if err != nil {
		t.Fatal(err)
	}
	service, err := f.h.Service()
	if err != nil {
		t.Fatal(err)
	}
	view, err := service.View(ctx, pa.ReadViewRequest{
		Key:            teamKey,
		ConversationID: xTeam.Conversation.ID,
		Mode:           pa.ReadViewSnapshot,
		PageSize:       20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.View.Snapshot == nil || len(view.View.Snapshot.ActiveWorkLinks) != 0 {
		t.Fatalf("team Bot ReadView ActiveWorkLinks = %+v, want empty", view.View.Snapshot)
	}
}

func TestBrokerReconcilesVanishedRootWorkLinks(t *testing.T) {
	for _, tc := range []struct {
		name     string
		present  bool
		complete bool
		stale    bool
		preBrief bool
		wantGone bool
	}{
		{name: "current empty source", complete: true, wantGone: true},
		{name: "offline executor still listed", present: true, complete: true},
		{name: "unreadable source"},
		{name: "stale empty source", complete: true, stale: true},
		{name: "scan from before briefing", complete: true, preBrief: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f, opener, worker, roots := openPeerRootsWithMirroredLinks(t, "vanished-root")
			a := roots[0]
			now := time.Unix(a.BriefedAt+2, 0)
			f.rawBroker.Ledger.Clock = func() time.Time { return now }
			f.rawBroker.Beat.Reading = func(context.Context) session.Inventory {
				inv := session.Inventory{ObservedAt: now, Sources: map[string]bool{"tmux": tc.complete}}
				if tc.stale {
					inv.Observation.Freshness = session.FreshnessUnverified
				}
				if tc.preBrief {
					inv.ObservedAt = time.Unix(a.BriefedAt, 0)
				}
				if tc.present {
					row := fixtureRootSession(a, now)
					row.State = session.StateUnknown
					inv.Sessions = append(inv.Sessions, row)
				}
				return inv
			}
			if got := botSummary(t, f, opener.Key); got.DispatchedWork == nil || got.DispatchedWork.Running != 1 {
				t.Fatalf("before reconciliation, DispatchedWork = %+v, want Running=1", got.DispatchedWork)
			}

			f.rawBroker.Beat.Pass(ctx)
			got, err := f.rawBroker.Coordination.RootAssignmentByID(ctx, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.wantGone {
				if got.Closure != nil {
					t.Fatalf("unproven absence recorded closure %+v", got.Closure)
				}
				if summary := botSummary(t, f, opener.Key); summary.DispatchedWork == nil || summary.DispatchedWork.Running != 1 {
					t.Fatalf("DispatchedWork = %+v, want Running=1", summary.DispatchedWork)
				}
				owner, err := f.h.store.Export(ctx, worker.Key)
				if err != nil {
					t.Fatal(err)
				}
				for _, link := range owner.WorkLinks {
					if link.ID == a.ID && link.State == pa.WorkExecuting {
						return
					}
				}
				t.Fatalf("owner WorkLink %s did not stay executing", a.ID)
				return
			}
			if got.Closure == nil || got.Closure.Method != "vanished" || got.Closure.Forced || got.Closure.Safe ||
				got.BotOwner.DeliveredAt != 0 || got.State != model.AssignmentBriefed {
				t.Fatalf("after disappearance, closure = %+v, delivery at = %d, state = %s", got.Closure, got.BotOwner.DeliveredAt, got.State)
			}
			assertMirroredRootSettled(t, f, opener.Key, worker.Key, a.ID, pa.WorkUnknown, pa.WorkUnknown)
			f.rawBroker.Beat.Pass(ctx)
			if n, err := f.st.EventCount(ctx, "root_assignment.closed"); err != nil || n != 1 {
				t.Fatalf("after repeated reconciliation, root closure events = %d, %v, want one", n, err)
			}
		})
	}
}
