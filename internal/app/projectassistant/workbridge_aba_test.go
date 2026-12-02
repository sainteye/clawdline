package projectassistant

import (
	"context"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A Bot's follow-up that is refused before sending returns the task to the
// exact snapshot it had before the attempt. The chat must show that state
// again, not keep the executing state the attempt projected.
func TestWorkLinkReturningToAnEarlierSnapshotIsWritten(t *testing.T) {
	bridge, _, repo, _, q, _ := newBridgeFixture(t)
	ctx := context.Background()
	x, _ := repo.Export(ctx, q.Command.Key)
	fence := pa.Fence{Key: q.Command.Key, Project: x.Bot.Project, ConversationID: "chat", Generation: 1, BindingID: "binding"}
	reported := pa.WorkLink{ID: "task", TaskID: "task", Fence: fence, TurnID: "turn", State: pa.WorkAwaitingDispatcher,
		ResultMessageID: "work-result-task-report-1", ContinuationEnabled: true, ReportRound: 1, ReportStatus: "success"}
	following := reported
	following.State = pa.WorkExecuting
	for i, link := range []pa.WorkLink{reported, following, reported} {
		if err := bridge.persistLink(ctx, fence, link, "", nil); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		x, _ = repo.Export(ctx, q.Command.Key)
		if len(x.WorkLinks) != 1 || x.WorkLinks[0].State != link.State {
			t.Fatalf("write %d left %+v, want state %s", i, x.WorkLinks, link.State)
		}
	}
	// Repeating the same transition is still one receipt.
	before := len(repo.receipts)
	if err := bridge.persistLink(ctx, fence, reported, "", nil); err != nil {
		t.Fatal(err)
	}
	if len(repo.receipts) != before {
		t.Fatalf("an unchanged link wrote another receipt")
	}
}
