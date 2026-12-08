package projectassistant

import (
	"context"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Each round report keeps the outcome it reported, so an older report still
// shows that round's result after the link has moved on to the next one.
func TestWorkMessagesRecordTheirOwnEvent(t *testing.T) {
	bridge, _, repo, _, q, _ := newBridgeFixture(t)
	ctx := context.Background()
	x, _ := repo.Export(ctx, q.Command.Key)
	fence := pa.Fence{Key: q.Command.Key, Project: x.Bot.Project, ConversationID: x.Conversation.ID, Generation: 1, BindingID: "binding"}
	round1 := pa.WorkLink{ID: "task", TaskID: "task", Fence: fence, TurnID: "turn", Title: "Read-only lookup", State: pa.WorkAwaitingDispatcher,
		ResultMessageID: "work-result-task-report-1", ContinuationEnabled: true, ReportRound: 1, ReportStatus: "failure",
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
	if err := bridge.SyncWorkCloseBlocked(ctx, botsvc.WorkCloseBlocked{ID: "cb", Link: round2, Code: "work_landing_pending", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	x, _ = repo.Export(ctx, q.Command.Key)
	got := map[string]*pa.WorkEvent{}
	for _, m := range x.Messages {
		if m.Kind == pa.WorkMessage {
			got[m.ID] = m.Work
		}
	}
	first, second, blocked := got["work-result-task-report-1"], got["work-result-task-report-2"], got["work-close-blocked-cb"]
	if first == nil || first.Kind != pa.WorkEventReport || first.Round != 1 || first.Status != "failure" || first.Summary != "Expired cookies still create sessions." || first.Close.Decision != "keep" {
		t.Fatalf("round 1 = %+v", first)
	}
	if second == nil || second.Round != 2 || second.Status != "success" || second.Commit != round2.DeliveryCommit || len(second.ReportFiles) != 1 || second.Title != "Read-only lookup" {
		t.Fatalf("round 2 = %+v", second)
	}
	if blocked == nil || blocked.Kind != pa.WorkEventCloseBlocked || blocked.CloseBlocker != "work_landing_pending" || blocked.TaskID != "task" {
		t.Fatalf("close blocked = %+v", blocked)
	}
}
