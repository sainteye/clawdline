package daemon

import (
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func TestIntSessSessionRowCarriesEpicPresentationParentOnlyForAnIndependentRoot(t *testing.T) {
	s := intSessNew(t)
	item := session.Session{ID: "terminal-child", Assistant: session.AssistantCodex,
		ConversationID: "conversation-child", State: session.StateIdle}
	at := time.Now()
	epic := work.ItemV2{ID: "10000000-0000-4000-8000-000000000101", Kind: work.KindEpic, OwnerSession: "new-owner",
		Title: "Epic", ProjectID: "p", ProjectPath: "/p", Phase: work.PhaseCreated, DeploymentPolicy: work.DeployAgentDecides, CreatedAt: at, UpdatedAt: at, Cycle: 1, Version: 1}
	child := epic
	child.ID, child.Kind, child.ParentID, child.Title = "10000000-0000-4000-8000-000000000102", work.KindFeature, epic.ID, "Child"
	child.OwnerSession = ""
	if err := s.store.Work.Items.WriteWorkV2(t.Context(), func(tx *store.WorkV2Tx) error {
		for _, card := range []work.ItemV2{epic, child} {
			if err := tx.Items().CreateItem(card, "local", "{}"); err != nil {
				return err
			}
		}
		return tx.Assignments().CreateAssignment(work.AssignmentV2{ID: "epic-child", WorkID: child.ID, Mode: "new_session",
			SessionID: item.ConversationID, TerminalID: item.ID, Assistant: "codex", State: "active",
			HumanActor: work.EpicOwnerActor("original-owner"), RootAssignment: "root-child", CreatedAt: at, UpdatedAt: at})
	}); err != nil {
		t.Fatal(err)
	}
	got := intSessRow(t, s, item).EpicParent
	if got == nil || got.OwnerSessionID != "original-owner" || got.EpicID != epic.ID {
		t.Fatalf("independent Root Epic ancestry = %+v", got)
	}
	item.ConversationID = "unassigned-conversation"
	if got := intSessRow(t, s, item).EpicParent; got != nil {
		t.Fatalf("ordinary Session received Epic ancestry: %+v", got)
	}
}
