package brokerstate

import (
	"encoding/json"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

const (
	EffectSessionDeliveryPush   = outboxsvc.EffectSessionDeliveryPush
	EffectFanoutCompletedPush   = outboxsvc.EffectFanoutCompletedPush
	EffectCapacityPush          = outboxsvc.EffectCapacityPush
	EffectWaitingPush           = outboxsvc.EffectWaitingPush
	EffectWorkItemCompletedPush = outboxsvc.EffectWorkItemCompletedPush
	EffectHumanInterventionPush = outboxsvc.EffectHumanInterventionPush
	EffectArchiveConversation   = outboxsvc.EffectArchiveConversation
)

type (
	CompletionPush        = outboxsvc.CompletionPush
	CapacityPush          = outboxsvc.CapacityPush
	WaitingPush           = outboxsvc.WaitingPush
	WorkItemCompletedPush = outboxsvc.WorkItemCompletedPush
	HumanInterventionPush = outboxsvc.HumanInterventionPush
	Completion            = outboxsvc.Completion[Record]
	ErrOwedIncomplete     = outboxsvc.ErrOwedIncomplete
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

const CompletionsPage = outboxsvc.CompletionsPage

// MilestoneSummaryLimit is the maximum number of bytes in a milestone summary.
const MilestoneSummaryLimit = 6 << 10

// MilestoneSections are the required section headings of a milestone summary.
var MilestoneSections = []string{"Goal", "Verified decisions", "Blockers", "Evidence", "Next step"}

type MilestoneProblem = outboxsvc.MilestoneProblem

func CheckMilestoneSummary(data []byte) []MilestoneProblem {
	return outboxsvc.CheckMilestoneSummary(data, MilestoneSummaryLimit, MilestoneSections)
}

func MilestoneHandoffLine(dir string) string {
	return outboxsvc.MilestoneHandoffLine(dir)
}

func ReadBounded(path string, limit int64) ([]byte, error) {
	return outboxsvc.ReadBounded(path, limit)
}

func WriteMilestoneObligations(dir, body string) error {
	return outboxsvc.WriteMilestoneObligations(dir, body)
}

func RenderMilestoneObligations(from string, o outboxsvc.MilestoneObligations) string {
	return outboxsvc.RenderMilestoneObligations(from, o)
}

type (
	Graph         = outboxsvc.Graph
	GraphNode     = outboxsvc.GraphNode
	GraphNodeView = outboxsvc.GraphNodeView
	GraphView     = outboxsvc.GraphView
)

const (
	graphNodeLimit        = 32
	graphDestinationLimit = 500
	graphTitleLimit       = 120
	graphListLimit        = 8
	graphLineLimit        = 300
)

// GraphKinds are the node kinds admitted by the broker.
var GraphKinds = []string{"decision", "delivery", "review", "correction", "verification", "landing"}

func AdmitGraph(raw json.RawMessage) (*Graph, error) {
	limits := outboxsvc.GraphLimits{
		Nodes: graphNodeLimit, DestinationRunes: graphDestinationLimit, TitleRunes: graphTitleLimit,
		ListItems: graphListLimit, LineRunes: graphLineLimit,
	}
	return outboxsvc.AdmitGraph(raw, limits, GraphKinds, UuidShape.MatchString)
}

// InventoryPayload is the body of GET /v1/orchestrator/inventory.
func InventoryPayload(inv Inventory) map[string]any {
	return outboxsvc.InventoryPayload(inv, DigestSealed, DigestExcluded, StateUnreadable)
}

func nullable(v string) any { return outboxsvc.Nullable(v) }

func SupportPermissionArgs(r Record, cwd, executable string) []string {
	return outboxsvc.SupportPermissionArgs(r.Dir, cwd, executable)
}
