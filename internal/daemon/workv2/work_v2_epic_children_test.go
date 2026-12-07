package workv2

import (
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/work"
)

// An Epic's owner is told, in every brief, that it may break the Epic into
// children after the reviewed plan and stays responsible for them; every
// other owner is still told to create no Board items.
func TestAnEpicsOwnerIsToldItMayCreateAndAssignChildren(t *testing.T) {
	const id = "0e0e0e0e-0000-4000-8000-000000000001"
	for name, brief := range map[string]string{
		"Root Assignment constraints": workV2RootConstraints(id, work.KindEpic),
		"assignment":                  workV2AssignmentBrief(id, "Big", work.KindEpic),
		"reassignment":                workV2ReassignmentBrief(id, "Big", work.KindEpic, work.PhaseImplementing),
	} {
		for _, want := range []string{"clawdline item child " + id, "clawdline item assign", "--assign-terminal",
			"clawdline guide send", "remain responsible", "all its children are closed",
			"track its Session after Board completion", "closeability", "A Session report is not a close",
			"Board items and to-dos are complete", "use the supported Session close action"} {
			if !strings.Contains(brief, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, brief)
			}
		}
		if strings.Contains(brief, "Do not create Board items.") {
			t.Errorf("%s still forbids creating the Epic's children:\n%s", name, brief)
		}
	}
	for name, brief := range map[string]string{
		"Root Assignment constraints": workV2RootConstraints(id, work.KindFeature),
		"assignment":                  workV2AssignmentBrief(id, "Small", work.KindFeature),
		"reassignment":                workV2ReassignmentBrief(id, "Small", work.KindIssue, work.PhaseImplementing),
	} {
		if !strings.Contains(brief, "Do not create Board items.") || strings.Contains(brief, "item child") {
			t.Errorf("%s of a Feature/Issue:\n%s", name, brief)
		}
	}
}
