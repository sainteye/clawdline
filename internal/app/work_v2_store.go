package app

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/workv2"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// WorkGateRepository is the consumer-owned persistence boundary for
// WorkGateCoordinator. Read/maintenance queries can be faked directly; writes
// still use *store.WorkV2Tx to preserve the single-SQLite atomic transaction.
type WorkGateRepository interface {
	WriteWorkV2(ctx context.Context, fn func(*store.WorkV2Tx) error) error
	WorkV2Item(ctx context.Context, id string) (work.ItemV2, error)
	DueWorkGateAttempts(ctx context.Context, now time.Time, limit int) ([]store.WorkGateDue, error)
	DueWorkGateFeedback(ctx context.Context, limit int) ([]store.WorkGateFeedback, error)
	SetWorkGateFeedbackState(ctx context.Context, id, from, to string, at time.Time) error
	OpenWorkGateEscalations(ctx context.Context) ([]store.WorkGateEscalationRecord, error)
	DueWorkGateCleanup(ctx context.Context, limit int) ([]string, error)
	CompleteWorkGateCleanup(ctx context.Context, taskID string, at time.Time) error
}

// WorkV2Repository is the consumer-owned persistence boundary for WorkSystemV2.
// *store.Store satisfies it implicitly while preserving the single SQLite file
// and shared atomic WriteWorkV2 transaction model. Read paths can be driven by
// in-memory fakes; transactional writes still take *store.WorkV2Tx.
type WorkV2Repository interface {
	workv2.ItemReader

	WriteWorkV2(ctx context.Context, fn func(*store.WorkV2Tx) error) error
	WorkV2ItemsPage(ctx context.Context, project, owner, status, search string, afterUpdated int64, afterID string, limit int) ([]work.ItemV2, bool, error)
	WorkV2Assignment(ctx context.Context, id string) (work.AssignmentV2, error)
	WorkV2CardProgress(ctx context.Context, workIDs []string) (map[string]store.WorkV2CardProgress, error)
	WorkV2CardRelations(ctx context.Context, workIDs []string) (store.WorkV2Relations, error)
	WorkV2Relations(ctx context.Context, workIDs []string) (store.WorkV2Relations, error)
	WorkV2Tasks(ctx context.Context, workID string) ([]store.BrokerRow, error)
	CompletedWorkV2ForSession(ctx context.Context, session string, limit int) ([]work.ItemV2, bool, error)
	IssueLinks(ctx context.Context, ids []string) (map[string]store.IssueLink, error)
	RootLandings(ctx context.Context, workID string) ([]store.RootLanding, error)

	// Direct session to-dos
	DirectTodosV2(ctx context.Context, session string, includeCompleted bool, markRead bool, limit int) ([]work.DirectTodoV2, bool, error)
	DirectTodoV2Images(ctx context.Context, todoID string) ([]work.DirectTodoImageV2, error)

	// Verification gate read projections
	WorkGateDetail(ctx context.Context, item work.ItemV2) (contract.WorkGateDetailRead, error)
	WorkGateCompactDetails(ctx context.Context, items []work.ItemV2) (map[string]contract.WorkGateCompactRead, error)
}

var (
	_ WorkGateRepository = (*store.Store)(nil)
	_ WorkV2Repository   = (*store.Store)(nil)
)

// NewWorkSystemV2WithRepository constructs WorkSystemV2 against a consumer-owned
// WorkV2Repository. Read paths can be tested with pure in-memory fakes;
// transactional writes remain bound to *store.WorkV2Tx.
func NewWorkSystemV2WithRepository(repo WorkV2Repository) *WorkSystemV2 {
	return &WorkSystemV2{
		Store: repo,
		Now:   time.Now,
		GateSettings: func(context.Context) (WorkV2GateSettings, error) {
			return WorkV2GateSettings{Planning: true, Verify: false}, nil
		},
	}
}
