package workv2

import (
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/work"
)

func TestChineseBoardBriefKeepsEpicAndFeatureGates(t *testing.T) {
	item := work.ItemV2{ID: "item-1", Kind: work.KindEpic, Cycle: 1, GateSnapshotCycle: 1, PlanningGate: true, VerifyGate: true}
	for _, compose := range []func(work.ItemV2, ...string) string{workV2AssignmentBriefForItem, workV2ReassignmentBriefForItem, workV2RootAssignmentAcceptanceForItem} {
		text := compose(item, "zh-Hant")
		for _, want := range []string{"planning_gate=true", "verify_gate=true", "clawdline dispatch --kind plan_review", "clawdline guide epic", "clawdline item acceptance item-1", "completion_report"} {
			if !strings.Contains(text, want) {
				t.Fatalf("Chinese Epic lost %q: %s", want, text)
			}
		}
	}
	item.Kind = work.KindFeature
	without := workV2AssignmentBriefForItem(item, "zh-Hant")
	if !strings.Contains(without, "未勾選") || strings.Contains(without, "--kind plan_review") {
		t.Fatalf("unreviewed Feature: %s", without)
	}
	item.ReviewRequired = true
	with := workV2AssignmentBriefForItem(item, "zh-Hant")
	if !strings.Contains(with, "已勾選") || !strings.Contains(with, "--role plan") || !strings.Contains(with, "new_risk_boundary=false") {
		t.Fatalf("reviewed Feature: %s", with)
	}
}
