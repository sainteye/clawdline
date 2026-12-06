package app

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type fakeWorkV2Repository struct {
	items         map[string]work.ItemV2
	pageItems     []work.ItemV2
	pageTruncated bool
	assignments   map[string][]work.AssignmentV2
	documents     map[string][]work.DocumentV2
	images        map[string][]work.ImageV2
	steps         map[string][]work.StepV2
	events        map[string][]work.EventV2
	awaited       []work.AssignmentV2
	relations     store.WorkV2Relations
	cardRelations store.WorkV2Relations
	usedCardRel   bool
	usedDetailRel bool
	itemErr       error
	gateDetail    contract.WorkGateDetailRead
	gateCompacts  map[string]contract.WorkGateCompactRead
	issueLinks    map[string]store.IssueLink
	cardProgress  map[string]store.WorkV2CardProgress
	tasks         map[string][]store.BrokerRow
	rootLandings  map[string][]store.RootLanding
}

func (f *fakeWorkV2Repository) WriteWorkV2(context.Context, func(*store.WorkV2Tx) error) error {
	return errors.New("unexpected write in read-only fake")
}

func (f *fakeWorkV2Repository) WorkV2Item(_ context.Context, id string) (work.ItemV2, error) {
	if f.itemErr != nil {
		return work.ItemV2{}, f.itemErr
	}
	item, ok := f.items[id]
	if !ok {
		return work.ItemV2{}, store.ErrNoWorkV2
	}
	return item, nil
}

func (f *fakeWorkV2Repository) WorkV2Items(context.Context, string, string, string, string, int) ([]work.ItemV2, bool, error) {
	return f.pageItems, f.pageTruncated, nil
}

func (f *fakeWorkV2Repository) WorkV2ItemsPage(context.Context, string, string, string, string, int64, string, int) ([]work.ItemV2, bool, error) {
	return f.pageItems, f.pageTruncated, nil
}

func (f *fakeWorkV2Repository) WorkV2Assignment(context.Context, string) (work.AssignmentV2, error) {
	return work.AssignmentV2{}, nil
}

func (f *fakeWorkV2Repository) WorkV2Assignments(_ context.Context, workID string) ([]work.AssignmentV2, error) {
	return f.assignments[workID], nil
}

func (f *fakeWorkV2Repository) WorkV2Documents(_ context.Context, workID string) ([]work.DocumentV2, error) {
	return f.documents[workID], nil
}

func (f *fakeWorkV2Repository) WorkV2Images(_ context.Context, workID string) ([]work.ImageV2, error) {
	return f.images[workID], nil
}

func (f *fakeWorkV2Repository) WorkV2Steps(_ context.Context, workID string) ([]work.StepV2, error) {
	return f.steps[workID], nil
}

func (f *fakeWorkV2Repository) WorkV2Events(_ context.Context, workID string, _ int64, _ int) ([]work.EventV2, error) {
	return f.events[workID], nil
}

func (f *fakeWorkV2Repository) WorkV2Proposals(context.Context, string, int) ([]work.ProposalV2, bool, error) {
	return nil, false, nil
}

func (f *fakeWorkV2Repository) WorkV2AwaitedAssignments(context.Context) ([]work.AssignmentV2, error) {
	return f.awaited, nil
}

func (f *fakeWorkV2Repository) WorkV2CardProgress(context.Context, []string) (map[string]store.WorkV2CardProgress, error) {
	return f.cardProgress, nil
}

func (f *fakeWorkV2Repository) WorkV2CardRelations(context.Context, []string) (store.WorkV2Relations, error) {
	f.usedCardRel = true
	return f.cardRelations, nil
}

func (f *fakeWorkV2Repository) WorkV2Relations(context.Context, []string) (store.WorkV2Relations, error) {
	f.usedDetailRel = true
	return f.relations, nil
}

func (f *fakeWorkV2Repository) WorkV2Tasks(_ context.Context, workID string) ([]store.BrokerRow, error) {
	return f.tasks[workID], nil
}

func (f *fakeWorkV2Repository) CompletedWorkV2ForSession(context.Context, string, int) ([]work.ItemV2, bool, error) {
	return f.pageItems, f.pageTruncated, nil
}

func (f *fakeWorkV2Repository) IssueLinks(context.Context, []string) (map[string]store.IssueLink, error) {
	return f.issueLinks, nil
}

func (f *fakeWorkV2Repository) RootLandings(_ context.Context, workID string) ([]store.RootLanding, error) {
	return f.rootLandings[workID], nil
}

func (f *fakeWorkV2Repository) Effects(context.Context, string, string) ([]store.Effect, error) {
	return nil, nil
}

func (f *fakeWorkV2Repository) DirectTodosV2(context.Context, string, bool, bool, int) ([]work.DirectTodoV2, bool, error) {
	return nil, false, nil
}

func (f *fakeWorkV2Repository) DirectTodoV2Images(context.Context, string) ([]work.DirectTodoImageV2, error) {
	return nil, nil
}

func (f *fakeWorkV2Repository) WorkGateDetail(context.Context, work.ItemV2) (contract.WorkGateDetailRead, error) {
	return f.gateDetail, nil
}

func (f *fakeWorkV2Repository) WorkGateCompactDetails(context.Context, []work.ItemV2) (map[string]contract.WorkGateCompactRead, error) {
	return f.gateCompacts, nil
}

func (f *fakeWorkV2Repository) WorkGateRound(context.Context, string) (contract.WorkGateRound, error) {
	return contract.WorkGateRound{}, nil
}

func (f *fakeWorkV2Repository) WorkGateFeedbacks(context.Context, string) ([]store.WorkGateFeedback, error) {
	return nil, nil
}

func (f *fakeWorkV2Repository) ObserveWorkGateFeedback(context.Context, string, time.Time) error {
	return nil
}

func (f *fakeWorkV2Repository) OpenWorkGateEscalations(context.Context) ([]store.WorkGateEscalationRecord, error) {
	return nil, nil
}

func (f *fakeWorkV2Repository) DueWorkGateAttempts(context.Context, time.Time, int) ([]store.WorkGateDue, error) {
	return nil, nil
}

func (f *fakeWorkV2Repository) DueWorkGateFeedback(context.Context, int) ([]store.WorkGateFeedback, error) {
	return nil, nil
}

func (f *fakeWorkV2Repository) SetWorkGateFeedbackState(context.Context, string, string, string, time.Time) error {
	return nil
}

func (f *fakeWorkV2Repository) DueWorkGateCleanup(context.Context, int) ([]string, error) {
	return nil, nil
}

func (f *fakeWorkV2Repository) CompleteWorkGateCleanup(context.Context, string, time.Time) error {
	return nil
}

func (f *fakeWorkV2Repository) ExportWorkGateDetails(context.Context, string) (store.WorkGateExport, error) {
	return store.WorkGateExport{}, nil
}

func (f *fakeWorkV2Repository) PurgeWorkGateDetails(context.Context, string, int64, string, time.Time) (int64, error) {
	return 0, nil
}

func TestWorkSystemV2WorksWithPureRepositoryFake(t *testing.T) {
	now := time.Unix(1730000000, 0).UTC()
	itemID := "11111111-1111-4111-8111-111111111111"
	item := work.ItemV2{
		ID:        itemID,
		ProjectID: "proj-1",
		Kind:      work.KindFeature,
		Title:     "Pure fake item",
		Phase:     work.PhaseCreated,
		Cycle:     1,
		Version:   2,
		UpdatedAt: now,
	}
	fake := &fakeWorkV2Repository{
		items:         map[string]work.ItemV2{itemID: item},
		pageItems:     []work.ItemV2{item},
		pageTruncated: true,
		steps: map[string][]work.StepV2{
			itemID: {
				{ID: "s1", WorkID: itemID, Title: "Done", Done: true},
				{ID: "s2", WorkID: itemID, Title: "Open", Done: false},
			},
		},
		awaited: []work.AssignmentV2{{ID: "a1", WorkID: itemID, State: "assigning"}},
		issueLinks: map[string]store.IssueLink{
			itemID: {WorkID: itemID, Target: work.IssueTarget{Provider: "github", Repo: "owner/repo"}},
		},
		cardRelations: store.WorkV2Relations{
			StepCounts: map[string]store.WorkV2StepCounts{itemID: {Total: 2, Done: 1}},
		},
	}

	ws := NewWorkSystemV2WithRepository(fake)
	ws.Now = func() time.Time { return now }
	ws.GateSettings = func(context.Context) (WorkV2GateSettings, error) {
		return WorkV2GateSettings{Planning: false, Verify: true}, nil
	}

	view, err := ws.Item(context.Background(), itemID)
	if err != nil {
		t.Fatalf("Item failed: %v", err)
	}
	if view.Item.Title != "Pure fake item" || view.StepCounts.Done != 1 || view.StepCounts.Total != 2 || view.IssueLink == nil || view.IssueLink.Target.Repo != "owner/repo" {
		t.Fatalf("unexpected view: %+v", view)
	}

	if _, err := ws.Item(context.Background(), "missing"); err == nil {
		t.Fatal("expected work_not_found error")
	} else {
		var we *WorkError
		if !errors.As(err, &we) || we.Status != http.StatusNotFound || we.Code != "work_not_found" {
			t.Fatalf("expected 404 work_not_found, got %v", err)
		}
	}

	cards, err := ws.ListCardsPage(context.Background(), "proj-1", "open", "", "")
	if err != nil {
		t.Fatalf("ListCardsPage failed: %v", err)
	}
	if !fake.usedCardRel || fake.usedDetailRel || len(cards.Rows) != 1 || cards.Next == "" {
		t.Fatalf("unexpected cards page: usedCard=%v usedDetail=%v rows=%d next=%q", fake.usedCardRel, fake.usedDetailRel, len(cards.Rows), cards.Next)
	}

	preview, err := ws.PreviewAssignment(context.Background(), item)
	if err != nil {
		t.Fatalf("PreviewAssignment failed: %v", err)
	}
	if !preview.HasGateSnapshot() || preview.PlanningGate || !preview.VerifyGate {
		t.Fatalf("unexpected preview gate snapshot: %+v", preview)
	}

	awaited, err := ws.AwaitedAssignments(context.Background())
	if err != nil || len(awaited) != 1 || awaited[0].ID != "a1" {
		t.Fatalf("unexpected awaited assignments: %+v err=%v", awaited, err)
	}
}
