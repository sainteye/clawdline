package brokerstate

import (
	"encoding/json"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

func ArchiveTask(r Record) outboxsvc.ArchiveTask {
	return outboxsvc.ArchiveTask{
		ID: r.ID, ScheduleID: r.ScheduleID, Assistant: r.Assistant, ScheduleArchiveConversation: r.ScheduleArchiveConversation,
		ChildConversationID: r.ChildConversationID, ChildBackend: r.ChildBackend, ChildTerminalID: r.ChildTerminalID,
		ChildConversationArchivedAt: r.ChildConversationArchivedAt,
	}
}

func ArchiveEffectFor(r Record) (ledger.Effect, bool) {
	return outboxsvc.ArchiveEffectFor(ArchiveTask(r))
}

// MilestoneSummaryLimit is the maximum number of bytes in a milestone summary.
const MilestoneSummaryLimit = 6 << 10

// MilestoneSections are the required section headings of a milestone summary.
var MilestoneSections = []string{"Goal", "Verified decisions", "Blockers", "Evidence", "Next step"}

func CheckMilestoneSummary(data []byte) []outboxsvc.MilestoneProblem {
	return outboxsvc.CheckMilestoneSummary(data, MilestoneSummaryLimit, MilestoneSections)
}

const (
	graphNodeLimit        = 32
	graphDestinationLimit = 500
	graphTitleLimit       = 120
	graphListLimit        = 8
	graphLineLimit        = 300
)

// GraphKinds are the node kinds admitted by the broker.
var GraphKinds = []string{"decision", "delivery", "review", "correction", "verification", "landing"}

func AdmitGraph(raw json.RawMessage) (*outboxsvc.Graph, error) {
	limits := outboxsvc.GraphLimits{
		Nodes: graphNodeLimit, DestinationRunes: graphDestinationLimit, TitleRunes: graphTitleLimit,
		ListItems: graphListLimit, LineRunes: graphLineLimit,
	}
	return outboxsvc.AdmitGraph(raw, limits, GraphKinds, UuidShape.MatchString)
}

// InventoryPayload is the body of GET /v1/orchestrator/inventory.
func InventoryPayload(inv outboxsvc.Inventory) map[string]any {
	return outboxsvc.InventoryPayload(inv, DigestSealed, DigestExcluded, StateUnreadable)
}

func SupportPermissionArgs(r Record, cwd, executable string) []string {
	return outboxsvc.SupportPermissionArgs(r.Dir, cwd, executable)
}
