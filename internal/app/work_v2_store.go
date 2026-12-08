package app

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/workv2"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// WorkGateRepository is the consumer-owned persistence boundary for
// WorkGateCoordinator. Its writer shares the same transaction as item updates.
type WorkGateRepository interface {
	WorkV2Writer
	WorkV2Item(ctx context.Context, id string) (work.ItemV2, error)
	DueWorkGateAttempts(ctx context.Context, now time.Time, limit int) ([]ledger.WorkGateDue, error)
	DueWorkGateFeedback(ctx context.Context, limit int) ([]ledger.WorkGateFeedback, error)
	SetWorkGateFeedbackState(ctx context.Context, id, from, to string, at time.Time) error
	OpenWorkGateEscalations(ctx context.Context) ([]ledger.WorkGateEscalationRecord, error)
	DueWorkGateCleanup(ctx context.Context, limit int) ([]string, error)
	CompleteWorkGateCleanup(ctx context.Context, taskID string, at time.Time) error
}

// WorkV2Repository is the consumer-owned persistence boundary for WorkSystemV2.
type WorkV2Repository interface {
	workv2.ItemReader

	WorkV2Writer
	WorkV2ItemsPage(ctx context.Context, project, owner, status, search string, afterUpdated int64, afterID string, limit int) ([]work.ItemV2, bool, error)
	WorkV2Assignment(ctx context.Context, id string) (work.AssignmentV2, error)
	WorkV2CardProgress(ctx context.Context, workIDs []string) (map[string]ledger.WorkV2CardProgress, error)
	WorkV2CardRelations(ctx context.Context, workIDs []string) (ledger.WorkV2Relations, error)
	WorkV2Relations(ctx context.Context, workIDs []string) (ledger.WorkV2Relations, error)
	WorkV2Tasks(ctx context.Context, workID string) ([]ledger.BrokerRow, error)
	CompletedWorkV2ForSession(ctx context.Context, session string, limit int) ([]work.ItemV2, bool, error)
	IssueLinks(ctx context.Context, ids []string) (map[string]ledger.IssueLink, error)
	RootLandings(ctx context.Context, workID string, limit int) ([]ledger.RootLanding, error)

	// Direct session to-dos
	DirectTodosV2(ctx context.Context, session string, includeCompleted bool, markRead bool, limit int) ([]work.DirectTodoV2, bool, error)
	DirectTodoV2Images(ctx context.Context, todoID string) ([]work.DirectTodoImageV2, error)

	// Verification gate read projections
	WorkGateDetail(ctx context.Context, item work.ItemV2) (contract.WorkGateDetailRead, error)
	WorkGateCompactDetails(ctx context.Context, items []work.ItemV2) (map[string]contract.WorkGateCompactRead, error)
}

// NewWorkSystemV2WithRepository constructs WorkSystemV2 against a consumer-owned
// WorkV2Repository.
func NewWorkSystemV2WithRepository(repo WorkV2Repository) *WorkSystemV2 {
	return &WorkSystemV2{
		Store: repo,
		Now:   time.Now,
		GateSettings: func(context.Context) (WorkV2GateSettings, error) {
			return WorkV2GateSettings{Planning: true, Verify: false}, nil
		},
	}
}

// WorkV2Ports composes the work projections without exposing their storage.
// Each fragment can be backed by the same database transaction writer.
type WorkV2Ports struct {
	WorkItemRepository
	WorkAssignmentRepository
	WorkVerificationRepository
	WorkMediaRepository
	WorkTodoRepository
	WorkLandingReader
}

type WorkLandingReader interface {
	RootLandings(ctx context.Context, workID string, limit int) ([]ledger.RootLanding, error)
}

type WorkItemRepository interface {
	WorkV2Writer
	WorkV2Item(ctx context.Context, id string) (work.ItemV2, error)
	WorkV2Items(ctx context.Context, project, owner, status, search string, limit int) ([]work.ItemV2, bool, error)
	WorkV2ItemsPage(ctx context.Context, project, owner, status, search string, afterUpdated int64, afterID string, limit int) ([]work.ItemV2, bool, error)
	WorkV2Documents(ctx context.Context, workID string) ([]work.DocumentV2, error)
	WorkV2Steps(ctx context.Context, workID string) ([]work.StepV2, error)
	WorkV2Tasks(ctx context.Context, workID string) ([]ledger.BrokerRow, error)
	CompletedWorkV2ForSession(ctx context.Context, session string, limit int) ([]work.ItemV2, bool, error)
}

type WorkAssignmentRepository interface {
	WorkV2Assignment(ctx context.Context, id string) (work.AssignmentV2, error)
	WorkV2Assignments(ctx context.Context, workID string) ([]work.AssignmentV2, error)
	WorkV2AwaitedAssignments(ctx context.Context) ([]work.AssignmentV2, error)
	WorkV2Events(ctx context.Context, workID string, after int64, limit int) ([]work.EventV2, error)
	WorkV2CardProgress(ctx context.Context, workIDs []string) (map[string]ledger.WorkV2CardProgress, error)
	WorkV2CardRelations(ctx context.Context, workIDs []string) (ledger.WorkV2Relations, error)
	WorkV2Relations(ctx context.Context, workIDs []string) (ledger.WorkV2Relations, error)
}

type WorkVerificationRepository interface {
	WorkV2Proposals(ctx context.Context, state string, limit int) ([]work.ProposalV2, bool, error)
	IssueLinks(ctx context.Context, ids []string) (map[string]ledger.IssueLink, error)
	WorkGateDetail(ctx context.Context, item work.ItemV2) (contract.WorkGateDetailRead, error)
	WorkGateCompactDetails(ctx context.Context, items []work.ItemV2) (map[string]contract.WorkGateCompactRead, error)
	DueWorkGateAttempts(ctx context.Context, now time.Time, limit int) ([]ledger.WorkGateDue, error)
	DueWorkGateFeedback(ctx context.Context, limit int) ([]ledger.WorkGateFeedback, error)
	SetWorkGateFeedbackState(ctx context.Context, id, from, to string, at time.Time) error
	OpenWorkGateEscalations(ctx context.Context) ([]ledger.WorkGateEscalationRecord, error)
	DueWorkGateCleanup(ctx context.Context, limit int) ([]string, error)
	CompleteWorkGateCleanup(ctx context.Context, taskID string, at time.Time) error
}

type WorkMediaRepository interface {
	WorkV2Images(ctx context.Context, workID string) ([]work.ImageV2, error)
	DirectTodoV2Images(ctx context.Context, todoID string) ([]work.DirectTodoImageV2, error)
}

type WorkTodoRepository interface {
	DirectTodosV2(ctx context.Context, session string, includeCompleted bool, markRead bool, limit int) ([]work.DirectTodoV2, bool, error)
}

var (
	_ WorkV2Repository   = WorkV2Ports{}
	_ WorkGateRepository = WorkV2Ports{}
)
