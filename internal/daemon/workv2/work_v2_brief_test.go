package workv2

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func TestBoardDesignGuidanceFollowsTheAssignedKindAndLanguage(t *testing.T) {
	for _, kind := range []work.Kind{work.KindEpic, work.KindFeature, work.KindIssue, work.KindRefactor} {
		item := work.ItemV2{ID: "item-1", Kind: kind, Cycle: 1, GateSnapshotCycle: 1}
		want := kind == work.KindEpic || kind == work.KindFeature
		for name, brief := range map[string]string{
			"existing":     workV2AssignmentBriefForItem(item, "zh-Hant-TW"),
			"reassignment": workV2ReassignmentBriefForItem(item, "zh-Hant-TW"),
			"new":          workV2RootConstraints(item.ID, kind, "zh-Hant-TW"),
		} {
			if strings.Contains(brief, "設計與交付指引") != want {
				t.Errorf("%s %s: guidance presence should be %t", kind, name, want)
			}
		}
	}
}

func TestBoardAssignmentDeliversDesignGuidanceToANewRoot(t *testing.T) {
	for _, kind := range []work.Kind{work.KindFeature, work.KindEpic} {
		t.Run(string(kind), func(t *testing.T) {
			s, p, v := newAssignedRouteFixture(t, session.StateIdle)
			var opened brokerstate.RootAssignmentRequest
			s.runtime.Broker.Coordination = stubWorkCoordination{
				WorkCoordination: s.runtime.Broker.Coordination,
				onOpen: func(_ context.Context, _ string, req brokerstate.RootAssignmentRequest) (model.RootAssignment, bool, error) {
					opened = req
					raw, err := json.Marshal(map[string]any{
						"id":       "10000000-0000-4000-8000-000000000021",
						"state":    model.AssignmentAwaitingDialog,
						"executor": map[string]string{"terminal_id": p.s.ID},
					})
					if err != nil {
						return model.RootAssignment{}, false, err
					}
					var a model.RootAssignment
					return a, false, json.Unmarshal(raw, &a)
				},
			}
			ctx := context.Background()
			item, err := s.workV2().Create(ctx, app.NewWorkV2{
				ProjectID: v.Item.ProjectID, ProjectPath: v.Item.ProjectPath, Kind: kind,
				Title: "Build the feature", Description: "Verify the core operation.", Actor: "local",
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			assigned, err := s.Assign(ctx, item.Item.ID, "local", "", item.Item.Version,
				"new_session", "", "codex", "", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(assigned.Assignments) != 1 || assigned.Assignments[0].RootAssignment == "" {
				t.Fatalf("no Root Assignment was opened: %+v", assigned.Assignments)
			}
			brief := opened.Assignment
			if !strings.Contains(brief.Constraints, "Design and delivery guidance") ||
				!strings.Contains(brief.Constraints, "normal operation that must still succeed") {
				t.Fatalf("new Root lacks design and delivery guidance: %q", brief.Constraints)
			}
		})
	}
}

type stubWorkCoordination struct {
	daemonports.WorkCoordination
	onOpen func(context.Context, string, brokerstate.RootAssignmentRequest) (model.RootAssignment, bool, error)
}

func (s stubWorkCoordination) OpenRootAssignment(ctx context.Context, requestID string, req brokerstate.RootAssignmentRequest) (model.RootAssignment, bool, error) {
	return s.onOpen(ctx, requestID, req)
}
