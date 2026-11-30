package http

import (
	"context"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func TestBoardAssignmentDeliversDesignGuidanceToANewRoot(t *testing.T) {
	for _, kind := range []work.Kind{work.KindFeature, work.KindEpic} {
		t.Run(string(kind), func(t *testing.T) {
			s, _, v, _, _ := dialogServer(t)
			ctx := context.Background()
			item, err := s.workV2().Create(ctx, app.NewWorkV2{
				ProjectID: v.Item.ProjectID, ProjectPath: v.Item.ProjectPath, Kind: kind,
				Title: "Build the feature", Description: "Verify the core operation.", Actor: "local",
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			assigned, err := s.assignWorkV2(ctx, item.Item.ID, "local", item.Item.Version,
				"new_session", "", "codex", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(assigned.Assignments) != 1 || assigned.Assignments[0].RootAssignment == "" {
				t.Fatalf("no Root Assignment was opened: %+v", assigned.Assignments)
			}
			root, err := s.broker.RootAssignmentByID(ctx, assigned.Assignments[0].RootAssignment)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(root.Assignment.Constraints, "Design and delivery guidance") ||
				!strings.Contains(root.Assignment.Constraints, "normal operation that must still succeed") {
				t.Fatalf("new Root lacks design and delivery guidance: %q", root.Assignment.Constraints)
			}
		})
	}
}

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
