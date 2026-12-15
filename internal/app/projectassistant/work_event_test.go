package projectassistant

import (
	"context"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Each round report keeps the outcome it reported, so an older report still
// shows that round's result after the link has moved on to the next one.
func TestWorkMessagesRecordTheirOwnEvent(t *testing.T) {
	bridge, broker, repo, _, q, _ := newBridgeFixture(t)
	ctx := context.Background()
	x, _ := repo.Export(ctx, q.Command.Key)
	fence := pa.Fence{Key: q.Command.Key, Project: x.Bot.Project, ConversationID: x.Conversation.ID, Generation: 1, BindingID: "binding"}
	round1 := pa.WorkLink{ID: "task", TaskID: "task", Fence: fence, TurnID: "turn", Title: "Read-only lookup", State: pa.WorkAwaitingDispatcher,
		WorkerTerminal: "%42", ResultMessageID: "work-result-task-report-1", ContinuationEnabled: true, ReportRound: 1, ReportStatus: "failure",
		Close: session.ReportClose{Decision: "keep", Reason: "fixing"}}
	round2 := round1
	round2.ResultMessageID, round2.ReportRound, round2.ReportStatus, round2.DeliveryCommit = "work-result-task-report-2", 2, "success", "58c4da47ebce9cb2a2c47c3b26d70b6a0012d924"
	round2.ReportFiles = []pa.WorkReportFile{{Name: "findings.md", Bytes: 10, SHA256: "x"}}
	for _, step := range []struct {
		link    pa.WorkLink
		summary string
	}{{round1, "Expired cookies still create sessions."}, {round2, "Both fixes pass."}} {
		if err := bridge.persistLink(ctx, fence, step.link, step.summary, nil); err != nil {
			t.Fatal(err)
		}
	}
	journal := broker.Ledger.RootSweepJournal()
	record := func(code string) botsvc.WorkCloseBlocked {
		t.Helper()
		if err := botsvc.RecordWorkCloseBlocked(ctx, journal, time.Now, "%42", "worker", "round-2", code, round2); err != nil {
			t.Fatal(err)
		}
		delivery, err := botsvc.LatestWorkCloseNotice(ctx, journal, "%42")
		if err != nil {
			t.Fatal(err)
		}
		if err := bridge.SyncWorkCloseBlocked(ctx, delivery); err != nil {
			t.Fatal(err)
		}
		current, _ := repo.Export(ctx, q.Command.Key)
		if len(current.WorkLinks) != 1 || current.WorkLinks[0].CloseBlocker != delivery.VisibleCode() {
			t.Fatalf("current close card: %+v", current.WorkLinks)
		}
		return delivery
	}
	firstNotice := record("work_checkout_dirty")
	round2.Landing = "landed"
	if err := bridge.persistLink(ctx, fence, round2, "", nil); err != nil {
		t.Fatal(err)
	}
	x, _ = repo.Export(ctx, q.Command.Key)
	if x.WorkLinks[0].CloseBlocker != "work_checkout_dirty" {
		t.Fatal("refreshing the same delivery's landing erased its current close card")
	}
	record("work_acceptance_pending")
	record("")
	if err := bridge.SyncWorkCloseBlocked(ctx, firstNotice); err != nil {
		t.Fatal(err)
	}
	x, _ = repo.Export(ctx, q.Command.Key)
	got := map[string]*pa.WorkEvent{}
	for _, m := range x.Messages {
		if m.Kind == pa.WorkMessage {
			got[m.ID] = m.Work
		}
	}
	first, second := got["work-result-task-report-1"], got["work-result-task-report-2"]
	if first == nil || first.Kind != pa.WorkEventReport || first.Round != 1 || first.Status != "failure" || first.Summary != "Expired cookies still create sessions." || first.Close.Decision != "keep" {
		t.Fatalf("round 1 = %+v", first)
	}
	if second == nil || second.Round != 2 || second.Status != "success" || second.Commit != round2.DeliveryCommit || len(second.ReportFiles) != 1 || second.Title != "Read-only lookup" {
		t.Fatalf("round 2 = %+v", second)
	}
	if len(got) != 2 || len(x.WorkLinks) != 1 || x.WorkLinks[0].CloseBlocker != "" {
		t.Fatalf("close left a card or appended work messages: %+v, %+v", x.WorkLinks, got)
	}
}

func TestLateCloseNoticeCannotRestoreAClosedRootsCard(t *testing.T) {
	bridge, broker, repo, _, q, _ := newBridgeFixture(t)
	ctx := t.Context()
	awaitOpening := observeBridgeRootOpening(t, broker)
	q.Choice.Mode = pa.DispatchModeRoot
	opened, err := bridge.Dispatch(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	awaitOpening()
	a, err := broker.Coordination.RootAssignmentByID(ctx, opened.TaskID)
	if err != nil || a.Executor == nil {
		t.Fatalf("Root did not open: %+v %v", a, err)
	}
	link := botsvc.RootDeliveryLink(botsvc.AssistantRootLink(a), "report", session.ReportClose{Decision: "ready"})
	link.State = pa.WorkCompleted
	if err := bridge.persistLink(ctx, link.Fence, link, "", nil); err != nil {
		t.Fatal(err)
	}
	journal := broker.Ledger.RootSweepJournal()
	if err := botsvc.RecordWorkCloseBlocked(ctx, journal, time.Now, link.WorkerTerminal, "worker", "report", "work_checkout_dirty", link); err != nil {
		t.Fatal(err)
	}
	d, err := botsvc.LatestWorkCloseNotice(ctx, journal, link.WorkerTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = broker.Coordination.UpdateAssignment(ctx, a.ID, "root_assignment.closed", func(a *model.RootAssignment) {
		a.Closure = &model.RootAssignmentClosure{TerminalID: link.WorkerTerminal, Method: "close", Safe: true, ClosedAt: time.Now().Unix()}
	}); err != nil {
		t.Fatal(err)
	}
	if err := bridge.SyncWorkCloseBlocked(ctx, d); err != nil {
		t.Fatal(err)
	}
	export, err := repo.Export(ctx, link.Fence.Key)
	if err != nil || len(export.WorkLinks) != 1 || export.WorkLinks[0].CloseBlocker != "" {
		t.Fatalf("a delayed notice revived the closed Root's card: %+v %v", export.WorkLinks, err)
	}
}
