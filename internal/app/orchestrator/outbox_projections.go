package orchestrator

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/productcopy"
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
	completionPush        = outboxsvc.CompletionPush
	CapacityPush          = outboxsvc.CapacityPush
	WaitingPush           = outboxsvc.WaitingPush
	WorkItemCompletedPush = outboxsvc.WorkItemCompletedPush
	HumanInterventionPush = outboxsvc.HumanInterventionPush
	Completion            = outboxsvc.Completion[Record]
	ErrOwedIncomplete     = outboxsvc.ErrOwedIncomplete
)

func (b *Broker) notificationLanguage() string {
	return productcopy.Resolve(b.ProductLanguage())
}

func (b *Broker) botNotificationLanguage() string {
	if lang, ok := b.botReplyLanguageSetting(); ok {
		return productcopy.Resolve(lang)
	}
	return b.notificationLanguage()
}

func outboxReading(rd reading) outboxsvc.TerminalReading {
	return outboxsvc.TerminalReading{Sessions: rd.sessions, SourceComplete: rd.sourceComplete, At: rd.at}
}

func (b *Broker) settleDeliveryPush(ctx context.Context, e ledger.Effect, rd reading) int {
	return b.Outbox.SettleDeliveryPush(ctx, b.Store, b.effectHooks(), e, outboxReading(rd))
}

func runCompletionPush(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return b.Outbox.RunCompletionPush(ctx, e)
}

func runCapacityPush(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return b.Outbox.RunCapacityPush(ctx, e)
}

func runWaitingPush(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return b.Outbox.RunWaitingPush(ctx, e)
}

func runWorkItemCompletedPush(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return b.Outbox.RunWorkItemCompletedPush(ctx, e)
}

func runHumanInterventionPush(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return b.Outbox.RunHumanInterventionPush(ctx, e)
}

// RunEffects runs effects in order after the commit that recorded them.
func (b *Broker) RunEffects(ctx context.Context, ids []int64) {
	b.runRecorded(ctx, ids)
}

func batchTask(r Record) outboxsvc.BatchTask {
	return outboxsvc.BatchTask{ID: r.ID, BatchID: r.BatchID, RootTerminalID: r.RootTerminalID, Title: r.Title, State: r.State}
}

func (b *Broker) batchFinishedEffects(tx ports.BrokerTaskTx, finished Record) ([]ledger.Effect, error) {
	return outboxsvc.BatchFinishedEffects(tx, batchTask(finished), b.notificationLanguage, func(raw json.RawMessage) (outboxsvc.BatchTask, error) {
		r, err := Decode(raw)
		return batchTask(r), err
	})
}

func archiveTask(r Record) outboxsvc.ArchiveTask {
	return outboxsvc.ArchiveTask{
		ID: r.ID, ScheduleID: r.ScheduleID, Assistant: r.Assistant, ScheduleArchiveConversation: r.ScheduleArchiveConversation,
		ChildConversationID: r.ChildConversationID, ChildBackend: r.ChildBackend, ChildTerminalID: r.ChildTerminalID,
		ChildConversationArchivedAt: r.ChildConversationArchivedAt,
	}
}

func archiveEffectFor(r Record) (ledger.Effect, bool) {
	return outboxsvc.ArchiveEffectFor(archiveTask(r))
}

func runArchiveConversation(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	return b.Outbox.RunArchiveConversation(ctx, e, outboxsvc.ArchiveHost{
		Task: func(ctx context.Context, taskID string) (outboxsvc.ArchiveTask, error) {
			r, _, err := b.Record(ctx, taskID)
			return archiveTask(r), err
		},
		Read:         func(ctx context.Context) outboxsvc.TerminalReading { return outboxReading(b.read(ctx)) },
		MarkArchived: b.markConversationArchived,
		Now:          b.now,
	})
}

func (b *Broker) markConversationArchived(ctx context.Context, taskID, conversation string, at time.Time) error {
	_, err := b.mutate(ctx, taskID, "task.child.conversation.archived", func(t *Record) error {
		if t.ChildConversationID != conversation || !t.ChildConversationArchivedAt.IsZero() {
			return errUnchanged
		}
		t.ChildConversationArchivedAt = at
		return nil
	})
	return err
}

const completionsPage = outboxsvc.CompletionsPage

// Completions lists envelopes that still need acknowledgement and, if requested,
// envelopes acknowledged in the last week.
func (b *Broker) Completions(ctx context.Context, all bool) ([]Completion, error) {
	return outboxsvc.Completions(ctx, b.Store, b.now(), all, func(ctx context.Context, id string) (Record, error) {
		r, _, err := b.Record(ctx, id)
		return r, err
	}, func(id string) Record {
		return Record{ID: id, State: StateUnreadable}
	})
}

// Rearm restores each eligible envelope to the start of its delivery ladder.
func (b *Broker) Rearm(ctx context.Context, taskID string, includeDeadLetter bool) ([]string, bool, error) {
	if taskID != "" {
		if !IsTaskID(taskID) {
			return nil, false, refuse(http.StatusBadRequest, "bad_request", "task_id must be one lowercase UUID.")
		}
		if _, _, err := b.Record(ctx, taskID); err != nil {
			return nil, false, err
		}
	}
	return outboxsvc.Rearm(ctx, b.Store, taskID, includeDeadLetter, b.now, b.moveNotice, b.Outbox.ForgetNotice)
}

// Owed reads one obligation per task whose landing is still pending, oldest
// first, with the session that owes it named against the supplied reading.
func (b *Broker) Owed(ctx context.Context, sessions []session.Session) ([]task.Obligation, error) {
	records, unreadable, err := b.Records(ctx)
	if err != nil {
		return nil, err
	}
	return b.OwedOf(records, unreadable, sessions)
}

// OwedOf projects pending landings from a ledger read by the caller.
func (b *Broker) OwedOf(records []Record, unreadable []Unreadable, sessions []session.Session) ([]task.Obligation, error) {
	return outboxsvc.OwedOf(records, len(unreadable), sessions, func(r Record) (outboxsvc.LandingDebt, bool) {
		if r.Landing == nil || r.Landing.State != LandingPending {
			return outboxsvc.LandingDebt{}, false
		}
		return outboxsvc.LandingDebt{ID: r.ID, Note: r.Landing.Note, Root: r.Root,
			CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt, Obligation: b.Obligation(r)}, true
	})
}

// LiveRecords returns every readable task that has not finished.
func (b *Broker) LiveRecords(ctx context.Context) ([]Record, error) {
	return b.liveTasks(ctx)
}

// MilestoneSummaryLimit is the maximum number of bytes in a milestone summary.
const MilestoneSummaryLimit = 6 << 10
const MilestoneObligationsFile = outboxsvc.MilestoneObligationsFile
const milestoneVerbatimLines = outboxsvc.MilestoneVerbatimLines

// MilestoneSections are the required section headings of a milestone summary.
var MilestoneSections = []string{"Goal", "Verified decisions", "Blockers", "Evidence", "Next step"}

type MilestoneProblem = outboxsvc.MilestoneProblem

func CheckMilestoneSummary(data []byte) []MilestoneProblem {
	return outboxsvc.CheckMilestoneSummary(data, MilestoneSummaryLimit, MilestoneSections)
}

func MilestoneHandoffLine(dir string) string {
	return outboxsvc.MilestoneHandoffLine(dir)
}

func ParseMilestoneSummary(data []byte) map[string]string {
	return outboxsvc.ParseMilestoneSummary(data, MilestoneSections)
}

func MilestoneNamingText(h Handoff) (string, bool) {
	return outboxsvc.MilestoneNamingText(h.Dir, h.Milestone, MilestoneSummaryLimit, MilestoneSections)
}

func readBounded(path string, limit int64) ([]byte, error) {
	return outboxsvc.ReadBounded(path, limit)
}

func writeMilestoneObligations(dir, body string) error {
	return outboxsvc.WriteMilestoneObligations(dir, body)
}

func renderMilestoneObligations(from string, o outboxsvc.MilestoneObligations) string {
	return outboxsvc.RenderMilestoneObligations(from, o)
}

func (b *Broker) gatherMilestoneObligations(ctx context.Context, from string, items []string) outboxsvc.MilestoneObligations {
	return outboxsvc.GatherMilestoneObligations(ctx, from, items,
		func(ctx context.Context, id string) (work.ItemV2, error) { return b.Store.WorkV2Item(ctx, id) },
		func(ctx context.Context) ([]Record, int, error) {
			records, unreadable, err := b.Records(ctx)
			return records, len(unreadable), err
		}, b.RootCompletions, func(r Record) outboxsvc.MilestoneTask {
			t := outboxsvc.MilestoneTask{ID: r.ID, Title: r.Title, State: r.State}
			t.Root = r.Root
			if r.Landing != nil {
				t.Landing = r.Landing.State
			}
			return t
		})
}

// MilestoneHandoffForLine is the recorded milestone handoff whose receiver
// was typed this line, by the package directory the daemon chose for it.
func (b *Broker) MilestoneHandoffForLine(ctx context.Context, line string) (Handoff, bool) {
	text := strings.TrimSpace(line)
	if !strings.HasPrefix(text, outboxsvc.MilestoneLineOpening) {
		return Handoff{}, false
	}
	list, err := b.Handoffs(ctx)
	if err != nil {
		return Handoff{}, false
	}
	for _, h := range list {
		if h.Milestone && h.Dir != "" &&
			strings.HasPrefix(text, outboxsvc.MilestoneLineOpening+filepath.Join(h.Dir, "handoff.md")+" ") {
			return h, true
		}
	}
	return Handoff{}, false
}

// NameHandoff gives an untitled handoff the title a naming model chose. A
// title the sender gave, or one already chosen, is never replaced; the bool
// says whether this call set it.
func (b *Broker) NameHandoff(ctx context.Context, id, title string) (Handoff, bool, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > handoffTitleLimit {
		return Handoff{}, false, badHandoff("title is 1 to 200 characters.")
	}
	set := false
	h, err := b.updateHandoff(ctx, id, "handoff.named", func(x *Handoff) {
		if strings.TrimSpace(x.Title) == "" {
			x.Title, set = title, true
		}
	})
	return h, set, err
}

// DispatchPairingAgent writes the brief for one hand-off and admits it as a
// detached task.
//
// The brief is the detached door's own shape: `root.session_id: null` and
// `root.poll_only: true`, `claims: []` because it writes nothing on this
// machine, and `permission_mode: full` because nobody is at the tab to answer
// a prompt — the native confirmation the person gave before this was called
// is the consent.
//
// The inventory receipt a caller's dispatch carries is read here, by the
// broker itself, when the project directory is a repository at all: this
// caller did not read an inventory, and a state directory that happens to sit
// inside a repository must not turn the hand-off into a `stale_inventory`
// refusal.
func (b *Broker) DispatchPairingAgent(ctx context.Context, run PairingAgentRun) (Dispatched, error) {
	if !IsTaskID(run.TaskID) {
		return Dispatched{}, refuse(http.StatusUnprocessableEntity, "bad_task",
			"task_id must be a lowercase UUID.")
	}
	if strings.TrimSpace(run.Offer) == "" || strings.TrimSpace(run.MachineID) == "" {
		return Dispatched{}, refuse(http.StatusUnprocessableEntity, "bad_task",
			"A pairing hand-off names the machine and carries the offer.")
	}
	brief := outboxsvc.PairingBrief(run, Protocol)
	if err := b.writeBriefOnce(run.TaskID, brief); err != nil {
		return Dispatched{}, refuse(http.StatusInternalServerError, "internal",
			"Could not write the pairing task file.")
	}
	req := DispatchRequest{TaskID: run.TaskID, Secret: NewSecret(), Detached: true}
	if inv, err := b.ReadInventory(ctx, run.ProjectDir, nil); err == nil {
		req.Generation, req.Offered = inv.Generation, true
	}
	return b.Dispatch(ctx, req)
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

const (
	NodeReady           = outboxsvc.NodeReady
	NodeBlocked         = outboxsvc.NodeBlocked
	NodeActive          = outboxsvc.NodeActive
	NodeFailed          = outboxsvc.NodeFailed
	NodeDone            = outboxsvc.NodeDone
	NodeChangesRequired = outboxsvc.NodeChangesRequired
	NodeAwaitingLanding = outboxsvc.NodeAwaitingLanding
)

// GraphKinds are the node kinds admitted by the broker.
var GraphKinds = []string{"decision", "delivery", "review", "correction", "verification", "landing"}

func admitGraph(raw json.RawMessage) (*Graph, error) {
	limits := outboxsvc.GraphLimits{
		Nodes: graphNodeLimit, DestinationRunes: graphDestinationLimit, TitleRunes: graphTitleLimit,
		ListItems: graphListLimit, LineRunes: graphLineLimit,
	}
	return outboxsvc.AdmitGraph(raw, limits, GraphKinds, uuidShape.MatchString)
}

func graphTask(r Record) outboxsvc.GraphTask {
	t := outboxsvc.GraphTask{ID: r.ID, Graph: r.Graph, CreatedAt: r.CreatedAt, State: r.State}
	if r.Result != nil {
		t.Review = r.Result.Review
	}
	if r.Landing != nil {
		t.Landing = r.Landing.State
		t.HasLandingProof = r.Landing.TargetCommit != "" || r.Landing.DeliveryHead != ""
	}
	return t
}

func graphTasks(records []Record) []outboxsvc.GraphTask {
	var tasks []outboxsvc.GraphTask
	for _, r := range records {
		if r.Graph != nil {
			tasks = append(tasks, graphTask(r))
		}
	}
	return tasks
}

func (b *Broker) checkGraph(ctx context.Context, r Record) error {
	if r.Graph == nil {
		return nil
	}
	records, err := b.records(ctx)
	if err != nil {
		return err
	}
	return outboxsvc.CheckGraph(graphTask(r), graphTasks(records))
}

// Graphs returns the current state of the graphs named by the broker's tasks.
func (b *Broker) Graphs(ctx context.Context) ([]GraphView, error) {
	records, err := b.records(ctx)
	if err != nil {
		return nil, err
	}
	return outboxsvc.GraphViews(graphTasks(records)), nil
}

// InventoryPayload is the body of GET /v1/orchestrator/inventory.
func InventoryPayload(inv Inventory) map[string]any {
	return outboxsvc.InventoryPayload(inv, DigestSealed, DigestExcluded, StateUnreadable)
}

func nullable(v string) any { return outboxsvc.Nullable(v) }

func supportPermissionArgs(r Record, cwd, executable string) []string {
	return outboxsvc.SupportPermissionArgs(r.Dir, cwd, executable)
}

const (
	PairingAgentKind           = outboxsvc.PairingAgentKind
	PairingAgentTimeoutMinutes = outboxsvc.PairingAgentTimeoutMinutes
	PairingAgentDirName        = outboxsvc.PairingAgentDirName
	PairingAgentStarting       = outboxsvc.PairingAgentStarting
	PairingAgentDialog         = outboxsvc.PairingAgentDialog
	PairingAgentWorking        = outboxsvc.PairingAgentWorking
	PairingAgentDone           = outboxsvc.PairingAgentDone
	PairingAgentFailed         = outboxsvc.PairingAgentFailed
)

type (
	PairingAgentRun        = outboxsvc.PairingAgentRun
	PairingAgentProgress   = outboxsvc.PairingAgentProgress
	PairingAgentComparison = outboxsvc.PairingAgentComparison
)

func PairingAgentTitle(machineName string) string {
	return outboxsvc.PairingAgentTitle(machineName)
}

func PairingAgentInstructions(machineID, machineName, offer string) string {
	return outboxsvc.PairingAgentInstructions(machineID, machineName, offer)
}

func PairingAgentDir(stateDir string) (string, error) {
	return outboxsvc.PairingAgentDir(stateDir)
}

func PairingAgentProgressOf(r Record) PairingAgentProgress {
	return outboxsvc.PairingAgentProgressOf(outboxsvc.PairingTask{
		Kind: r.Kind, Instructions: r.Instructions, Verdict: r.Verdict, SpawnError: r.SpawnError,
		Result: r.Result, State: r.State, AwaitingDialogSince: r.AwaitingDialogSince, AcceptedAt: r.AcceptedAt,
	})
}

// OpenRemoteTask opens the target machine's own Agent in a locally resolved
// Project. The caller must first claim the peer receipt and save the target
// task. An uncertain opening is never retried under that claim.
func (b *Broker) OpenRemoteTask(ctx context.Context, taskID, projectDir string,
	body agenthandoff.TaskBody) (terminalID string, err error) {
	return outboxsvc.OpenRemoteTask(ctx, b.Dir, taskID, projectDir, body, outboxsvc.RemoteTaskHost{
		WriteBrief: writeFileSync,
		Open: func(ctx context.Context, projectDir, taskID, assistant, readDir string) (string, error) {
			opened, err := b.openSession(ctx, projectDir, sessionName("remote", taskID), assistant, "", "", []string{readDir})
			return opened.TerminalID, err
		},
		Wait: func(ctx context.Context, terminalID, assistant string) error {
			return b.waitComposerOrDialog(ctx, terminalID, assistant, composerWait)
		},
		Type: b.typeLine,
	})
}
