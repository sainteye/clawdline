package sessions

import (
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/workstore"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/coordinator"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// identityMatchCounts is SessionClosePolicy.identityMatchCounts: how many rows
// share each row's exact assistant/conversation identity. An unbound peer does
// not weaken a row whose process supplied one exact conversation: open-file,
// command-line and registry bindings are direct evidence about that process,
// not guesses among every anonymous process of the same assistant.
func identityMatchCounts(items []session.Session) map[string]int {
	byConversation := map[string]int{}
	for _, item := range items {
		if item.ConversationID == "" {
			continue
		}
		byConversation[string(item.Assistant)+"\x01"+item.ConversationID]++
	}
	out := make(map[string]int, len(items))
	for _, item := range items {
		switch {
		case item.ConversationID == "":
			out[item.ID] = 1
		default:
			out[item.ID] = byConversation[string(item.Assistant)+"\x01"+item.ConversationID]
		}
	}
	return out
}

type rowInput struct {
	item                session.Session
	live                ownrecords.Live
	label               string
	labelOf             func(string) string
	matches             int
	swift               ownrecords.Snapshot
	owed                []task.Obligation
	owedErr             error
	ownErr              error // this daemon's own records not all read (ownrecords.go)
	closure             []sessionstore.SessionResponsibility
	closureErr          error
	inv                 session.Inventory
	now                 time.Time
	generation          int64
	executionGeneration string
	// role is this daemon's own machine role, and ownRole whether it holds
	// one; see sessionsPayload.
	role       *coordinator.Record
	ownRole    bool
	epicParent workstore.EpicRootParent
	// acceptance is shown only beside a Session's own delivery receipt.
	acceptance        *contract.SessionAcceptance
	latestRun         ledger.Event
	latestRunErr      error
	latestDelivery    ledger.Event
	latestDeliveryErr error
}

var errBoardUnreadable = errors.New("board store is not open")

// rowAcceptance is one conversation's answer from the fleet's Board reading.
// A row with no conversation id cannot own an item, which is unknown rather
// than none: its delivery may well have one the reading could not name.
func rowAcceptance(conversation string, pending map[string]workstore.PendingAcceptance, err error) *contract.SessionAcceptance {
	if err != nil || conversation == "" {
		return &contract.SessionAcceptance{State: "unknown"}
	}
	p, ok := pending[conversation]
	if !ok {
		return &contract.SessionAcceptance{State: "none"}
	}
	return &contract.SessionAcceptance{State: "pending", WorkID: p.WorkID, Title: p.Title,
		Phase: string(p.Phase), Since: p.EnteredAt.Unix(), Count: p.Count}
}

// sessionRow renders one session in the shape the console reads.
//
// Fields that cannot be supported are left at their zero value and the
// contract marks them optional, so they are absent rather than invented.
func (s *sessionCore) sessionRow(in rowInput) daemonports.SessionRowWire {
	item := in.item
	state := string(item.State)
	var glyph *contract.Icon
	if icons := s.projectIcons(); icons != nil {
		glyph = daemonports.WireIcon(icons.For(item.CWD))
	}
	row := contract.SessionRow{
		Icon:     glyph,
		ID:       item.ID,
		Backend:  contract.Backend(item.Backend),
		State:    contract.SessionState(item.State),
		IsClaude: item.Assistant == session.AssistantClaude,
		// Not in the Swift contract: how this row's state was learned. A
		// registry reading and a screen guess are different kinds of fact.
		Evidence:            contract.Evidence(item.Evidence),
		ExecutionGeneration: in.executionGeneration,
		TTY:                 item.TTY,
		Assistant:           contract.Assistant(item.Assistant),
		ExecutionMode:       contract.SessionExecutionMode(item.ExecutionMode),
		Label:               in.label,
		Line:                item.Line,
		Source:              wireSessionObservation(item, in.inv),
		CWD:                 item.CWD,
		SessionID:           item.ConversationID,
		// How that id was obtained, or which kind of nothing took its place.
		// A row with no `sessionId` is three different situations, and only
		// one of them — a session that has not written anything yet — is
		// worth waiting out rather than acting on.
		Identity:      contract.IdentityBinding(item.Binding),
		Shells:        daemonports.WireShells(item.Shells),
		Agents:        wireAgents(item.Agents),
		AgentsReading: wireAgentReading(item.AgentReading),
		// When this row last moved, from this daemon: the list's order no
		// longer depends on what any one browser happened to have watched.
		Activity:      wireActivity(item.Activity),
		ProviderBlock: string(item.Activity.ProviderBlock),
		// Read back from the process's command line; absent for none.
		Persona:      item.Persona,
		MachineScope: projects.IsMachineWorkspace(s.dir, item.CWD),
	}
	if screens := s.screens; screens != nil && daemonports.CurrentExecution(item, in.inv) {
		item.ExpectedStart = in.live.ProcessStart
		row.PromptSuggestion = s.promptSuggestion(item, "", time.Now())
		if screens.PromptSupported(item) {
			row.PromptSuggestion = httptransport.WirePromptSuggestion(screens.Peek(item))
			if row.PromptSuggestion == nil {
				row.PromptSuggestion = &contract.PromptSuggestion{State: "none", Source: "claude-terminal", ConversationID: item.ConversationID}
			}
		}
	}
	// The Project this row would be accepted into, by the claim's own rule:
	// a subdirectory or a linked worktree of a repository is that repository.
	if key := s.runtime.Core.CachedProjectKey; key != nil {
		if value, ok := key(item.CWD); ok {
			row.ProjectKey = value
		}
	}
	out := daemonports.SessionRowWire{ContextPercent: s.contextPercent(item), ProcessPID: item.PID, ProcessStart: in.live.ProcessStart}
	// Only a waiting row says whether its screen was read: it is what tells
	// the card a terminal that is not answering from a dialog nothing
	// recognised. Elsewhere it would flicker with the terminal's health and
	// republish every row for nothing a reader looks at.
	if item.State == session.StateWaiting {
		row.ScreenReading = contract.SessionScreenReading(item.Screen)
	}

	// When this daemon's own records were read, the Swift app's rules run
	// over them. Otherwise the daemon's own projection answers with the
	// evidence marked missing.
	if in.ownErr == nil {
		work := in.swift.Work(in.live, state)
		currentReport := work.ReportCloseFromTask ||
			(in.latestRunErr == nil && in.latestDeliveryErr == nil && in.latestRun.Seq <= in.latestDelivery.Seq)
		if row.State == contract.SessionStateIdle && currentReport {
			row.ReportClose = work.ReportClose
		}
		// This daemon's own peer waits are an input the Swift store does not
		// hold; they rank where the Swift app's coordination waits do.
		if work.State != "waiting_you" && ownWaitingOnPeer(item, in.owed) {
			work = ownrecords.Work{State: "waiting_session", Provenance: "broker", Owed: work.Owed}
		}
		row.WorkState = contract.WorkState(work.State)
		row.WorkProvenance = contract.WorkProvenance(work.Provenance)
		row.WorkNote = work.Note
		row.WorkSince = work.Since
		row.WorkMovedBy = work.MovedBy
		out.WorkPersonNeeded = work.PersonNeeded
		out.Waiting = work.Waiting
		row.Owed = work.Owed
		row.Disposition = work.Disposition
		if work.Disposition != nil && work.Disposition.Scope == "session" {
			superseded, known := daemonports.SessionReceiptSuperseded(in.live, in.latestRun, in.latestDelivery, in.latestRunErr, in.latestDeliveryErr, work.Disposition)
			if !known {
				row.WorkState = contract.WorkStateUnknown
				row.Disposition = nil
			} else if superseded {
				row.WorkState = contract.WorkStateReady
				row.Disposition = nil
			}
		}
	} else {
		// Without its own records there is no reading of the task, the
		// delivery or the declaration behind a state, and the honest
		// projection is the daemon's own with that evidence marked missing.
		row.WorkState = contract.WorkState(workState(item, in.owed, in.ownErr))
		row.WorkProvenance = contract.WorkProvenanceBroker
	}
	// A Feature Root or a wait that was read is a fact whatever else could
	// not be: they are drawn from the records there are, the daemon's own
	// among them.
	// Board items waiting for the person ride on a Session's own report: a
	// task's delivery is accepted on its task, and a row with no report has
	// nothing it is saying is ready.
	if row.Disposition != nil && row.Disposition.Scope == "session" {
		row.Acceptance = in.acceptance
	}
	// A native provider refusal is actionable even when the terminal has no
	// dialog and the broker's delivery/declaration records are unavailable.
	if b := item.Activity.ProviderBlock; b == session.ProviderBlockModelCapacity || b == session.ProviderBlockSignInRequired {
		row.WorkState = contract.WorkStateWaitingYou
		row.WorkProvenance = contract.WorkProvenanceBroker
		row.WorkNote, row.WorkMovedBy, row.WorkSince = "", "", 0
		row.Disposition, row.Acceptance = nil, nil
		needed := true
		out.WorkPersonNeeded = &needed
	}
	row.RootAssignment = in.swift.RootAssignment(in.live)
	if in.epicParent.OwnerSession != "" && in.epicParent.EpicID != "" {
		row.EpicParent = &contract.EpicSessionParent{
			OwnerSessionID: in.epicParent.OwnerSession,
			EpicID:         in.epicParent.EpicID,
		}
	}
	row.Coordination = in.swift.Coordination(item.ID, in.labelOf)

	// One role, one source: this daemon's own. Without one, nobody wears the
	// crown; the retired Swift app's coordinator record is no longer read.
	if crown := s.runtime.Core.OwnCrown; in.ownRole && crown != nil {
		row.Coordinator = crown(in.role, in.live)
	}

	extra := ownCloseReasons(item, in.owed, in.owedErr)
	for _, open := range in.closure {
		extra = append(extra, contract.CloseReason{
			Code: open.Code, Kind: "obligation", SubjectKind: "work", SubjectID: open.ID,
			Mover: contract.CloseMover{Kind: "session", Self: true},
		})
	}
	if in.closureErr != nil {
		extra = append(extra, contract.CloseReason{
			Code: "session_work_unreadable", Kind: "evidence",
			Mover: contract.CloseMover{Kind: "broker"},
		})
	}
	if in.ownErr != nil {
		extra = append(extra, contract.CloseReason{
			Code: "own_records_unreadable", Kind: "evidence",
			Mover: contract.CloseMover{Kind: "broker"},
		})
	}

	row.Closeability = in.swift.Closeability(ownrecords.CloseInput{
		Live:          in.live,
		TerminalState: state,
		Bound: in.live.Assistant != "" && in.live.PID != 0 &&
			!in.live.ProcessStart.IsZero() && (in.live.ConversationID != "" ||
			item.Assistant == session.AssistantCodex && item.Binding == session.BindingNoRecord) ||
			daemonports.ProtocolOwnedConversation(item),
		Matches: in.matches,
		// The completeness that decides whether this row's reading is stale is
		// the completeness of the source that lists this row, not the AND over
		// every source (D05 ③). With the AND here, one iTerm2 window that will
		// not describe itself made every row on this machine read `unknown`
		// with `session_inventory_stale` — including ten tmux panes iTerm2 has
		// never listed and could not be hiding — and nothing on this Mac could
		// be closed for as long as that window was open.
		InventoryComplete:   daemonports.SessionSourceComplete(in.inv, item),
		InventoryObservedAt: in.inv.ObservedAt,
		Now:                 in.now,
		Generation:          in.generation,
		Extra:               extra,
	})
	if menu := wireMenu(item); menu != nil {
		out.Menu = menu
	}
	out.SessionRow = row
	return out
}

// wireInventoryObservation and wireSessionObservation put the cache's answer
// on the wire in the same four-word vocabulary the rest of the daemon uses.
// Hand-built inventories in older tests carry no Observation; their existing
// complete flag remains the fallback rather than turning every fixture into a
// missing reading.
func wireInventoryObservation(inv session.Inventory) *contract.BearingsSource {
	obs := inv.Observation
	if obs.Freshness == "" {
		obs = session.Observation{ObservedAt: inv.ObservedAt, Provenance: inv.Provenance}
		if inv.Complete {
			obs.Freshness = session.FreshnessCurrent
		} else {
			obs.Freshness = session.FreshnessMissing
		}
	}
	return wireObservation(obs)
}

func wireSessionObservation(item session.Session, inv session.Inventory) *contract.BearingsSource {
	obs := item.Observation
	if obs.Freshness == "" {
		obs = session.Observation{
			ObservedAt: inv.ObservedAt,
			Provenance: session.OwningSource(item),
		}
		if daemonports.SessionSourceComplete(inv, item) {
			obs.Freshness = session.FreshnessCurrent
		} else {
			obs.Freshness = session.FreshnessMissing
		}
	}
	return wireObservation(obs)
}

func wireObservation(obs session.Observation) *contract.BearingsSource {
	at := int64(0)
	if !obs.ObservedAt.IsZero() {
		at = obs.ObservedAt.Unix()
	}
	return &contract.BearingsSource{
		ObservedAt: at,
		Provenance: obs.Provenance,
		Freshness:  contract.SourceFreshness(obs.Freshness),
	}
}

// ownWaitingOnPeer is this daemon's own record of a session parked on another.
func ownWaitingOnPeer(item session.Session, owed []task.Obligation) bool {
	for _, o := range owed {
		if o.Mover.Kind == task.MoverOtherSession && o.Subject == item.ID {
			return true
		}
	}
	return false
}

// ownCloseReasons carries this daemon's own obligations — the broker's pending
// landings (D01) — into the closeability projection beside the Swift store's,
// as Swift's `additionalObligations`. An unreadable list is evidence, so the
// row reads unknown rather than short.
func ownCloseReasons(item session.Session, owed []task.Obligation, err error) []contract.CloseReason {
	if err != nil {
		return []contract.CloseReason{{
			Code: "obligation_list_unreadable", Kind: "evidence",
			Mover: contract.CloseMover{Kind: "broker"},
		}}
	}
	c := task.Closeability(item.ID, owed, nil)
	out := make([]contract.CloseReason, 0, len(c.Reasons))
	for _, r := range c.Reasons {
		out = append(out, contract.CloseReason{
			Kind:        "obligation",
			Code:        string(r.Kind),
			SubjectID:   r.Mover.ID,
			SubjectKind: string(r.Mover.Kind),
			Mover:       wireCloseMover(r.Mover, item.ID),
		})
	}
	return out
}

// wireActivity carries when a row last moved across to the wire.
//
// An unreadable time is sent as `known: false` with its reason, never as a
// zero or an old one: `at` is absent unless there is an answer, so a client
// cannot accidentally read "nobody could tell" as "quiet since 1970". The
// order it is owed is written into the contract beside it.
func wireActivity(a session.Activity) *contract.SessionActivity {
	out := &contract.SessionActivity{
		Evidence: contract.Evidence(a.Evidence),
		Detail:   a.Detail,
	}
	if a.Known() {
		out.Known = true
		out.At = a.At.Unix()
		if !a.ReplyAt.IsZero() {
			out.ReplyAt = a.ReplyAt.Unix()
		}
		return out
	}
	out.UnknownReason = contract.ActivityUnknownReason(a.Unknown())
	return out
}

func wireAgents(agents []session.Agent) []contract.SessionAgent {
	if len(agents) == 0 {
		return nil
	}
	out := make([]contract.SessionAgent, 0, len(agents))
	for _, agent := range agents {
		var at int64
		if !agent.At.IsZero() {
			at = agent.At.Unix()
		}
		out = append(out, contract.SessionAgent{
			ID: agent.ID, What: agent.What, Type: agent.Type, Model: agent.Model,
			Depth: int64(agent.Depth), State: contract.SessionAgentState(agent.State), At: at,
			Doing: agent.Doing, Result: agent.Result, Tokens: agent.Tokens,
			Tools: agent.Tools, Seconds: agent.Seconds,
		})
	}
	return out
}

func wireAgentReading(reading session.AgentReading) *contract.SessionAgentReading {
	if reading.State == "" {
		return nil
	}
	return &contract.SessionAgentReading{
		State:     contract.SessionAgentReadState(reading.State),
		Reason:    contract.SessionAgentUnknownReason(reading.Reason),
		Truncated: int64(reading.Truncated),
	}
}

func workState(item session.Session, owed []task.Obligation, owedErr error) task.WorkState {
	in := task.WorkInputs{
		AskedOnScreen:          item.State == session.StateWaiting,
		EvidenceMissing:        owedErr != nil || item.State == session.StateUnknown,
		Active:                 item.State == session.StateWorking,
		PromptWithoutAssistant: !item.IsAssistant() && item.State == session.StateIdle,
	}
	for _, o := range owed {
		switch {
		case o.Mover.Kind == task.MoverOtherSession && o.Subject == item.ID:
			in.WaitingOnPeer = true
		case o.Mover.Kind == task.MoverTask && o.Subject != "":
			// A task obligation belongs to whoever dispatched it; without that
			// link recorded yet this cannot claim the session, so it does not.
		}
	}
	return task.ProjectWorkState(in)
}

// wireCloseMover says who clears one reason, as the Swift app's
// CloseabilityMover.wire spells it.
//
// `self` is the distinction that matters to a reader: a thing this session has
// to do is a thing they can do now, and a thing another session has to do is
// only something to wait for — so the other session is named.
func wireCloseMover(m task.Mover, subject string) contract.CloseMover {
	switch m.Kind {
	case task.MoverPerson:
		return contract.CloseMover{Kind: "person", PersonNeeded: true}
	case task.MoverBroker:
		return contract.CloseMover{Kind: "broker"}
	case task.MoverTask:
		return contract.CloseMover{Kind: "task", TaskID: m.ID}
	}
	if m.ID == subject {
		return contract.CloseMover{Kind: "session", Self: true}
	}
	return contract.CloseMover{Kind: "session", SessionID: m.ID}
}
