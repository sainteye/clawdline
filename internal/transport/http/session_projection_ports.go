package http

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// SessionRowWire preserves known zero values and menu checkboxes in list responses.
type SessionRowWire struct {
	contract.SessionRow
	ProcessPID       int                `json:"-"`
	ProcessStart     time.Time          `json:"-"`
	AttentionCount   *int64             `json:"attention_count,omitempty"`
	ContextPercent   *int64             `json:"context_percent,omitempty"`
	WorkPersonNeeded *bool              `json:"work_person_needed,omitempty"`
	Menu             any                `json:"menu,omitempty"`
	Waiting          []*ownrecords.Task `json:"-"`
}

// SessionsSnapshot is the shared Session list and the scan that produced it.
type SessionsSnapshot struct {
	At       int64            `json:"at"`
	Scan     contract.Scan    `json:"scan"`
	Sessions []SessionRowWire `json:"sessions"`
}

type sessionRowWire = SessionRowWire
type sessionsSnapshotWire = SessionsSnapshot

// LiveContextRefreshSecondsLimit is how often one Session's window reading is
// renewed for the list. The window fills over minutes, and a working record
// changes every second, so without it each list pass would reread every
// working conversation's tail.
const LiveContextRefreshSecondsLimit = 15

// MaxLiveContextRows is how many Sessions' readings are kept. A Session that
// leaves the list is forgotten at the next renewal past the bound.
const MaxLiveContextRows = 256

var epoch = time.Now().Unix()
var generation atomic.Int64

func SessionEpoch() int64          { return epoch }
func NextSessionGeneration() int64 { return generation.Add(1) }

// The compact Cloud list covers the sources this person enabled. The merged
// local scan remains partial while a source is deliberately turned off, but
// that source is outside the Cloud list's promised set. A failed enabled
// source still makes the list partial. This matches the signed ss/ publisher.
func cloudListComplete(scan contract.Scan) bool {
	if scan.Complete || scan.EmptyAuthoritative {
		return true
	}
	if len(scan.Sources) == 0 {
		return false
	}
	disabled := false
	for _, source := range scan.Sources {
		if source.Complete {
			continue
		}
		if source.Disabled == "" {
			return false
		}
		disabled = true
	}
	return disabled
}

// changeIdentity is the part of a list that a reader would read differently,
// which is what a stream compares before it sends a frame.
//
// Three things move on every build and say nothing new, and they are the
// paths the Cloud publisher has always left out of its own comparison
// (internal/transport/cloud freshnessOnlySessionRowFields). The working line's
// own clock moves every second a session works ("Thinking… (1m 12s)"): a page
// that has `working_since` draws that clock itself, and one that does not gets
// the line again on the next real change. Each row's closeability names the
// build it came from (`session_generation`), which nothing on a page reads.
// And a current row's reading clock (`observed_at`) moves with every reading:
// a page reads it only as the age of a row that is not current — the retained
// reading's note — so on an unverified row it is still compared. Measured on
// 2026-10-09 over five minutes, the reading clock alone made every one of 150
// frames differ from the last; without it, 80 did.
func changeIdentity(rows []sessionRowWire) ([]byte, error) {
	copied := make([]sessionRowWire, len(rows))
	for i, row := range rows {
		if row.State == contract.SessionStateWorking && row.Line != "" {
			row.Line = session.WithoutElapsed(row.Line)
		}
		row.Closeability.SessionGeneration = 0
		if row.Source != nil && row.Source.Freshness == contract.SourceFreshnessCurrent {
			source := *row.Source
			source.ObservedAt = 0
			row.Source = &source
			row.Closeability.ObservedAt = 0
			row.Closeability.Source.ObservedAt = 0
		}
		copied[i] = row
	}
	return json.Marshal(copied)
}

func sourceComplete(inv session.Inventory, backend session.Backend) bool {
	proves, _ := inv.ProvesAbsence(session.SourceFor(backend))
	return proves
}

// A tty-named assistant came only from ps, even if its provisional backend
// is iTerm2. Its evidence must follow ps; an unrelated Apple Event failure
// cannot make the process reading stale (session.OwningSource).
func rowSource(item session.Session) string { return session.OwningSource(item) }

func sourceCompleteRow(inv session.Inventory, item session.Session) bool {
	proves, _ := inv.ProvesAbsence(rowSource(item))
	return proves
}

// scanSources orders the per-source answers by name, because this snapshot is
// compared byte for byte against the last one published (the Cloud publisher
// skips a row nobody would read differently) and a map's order is not stable.
//
// A source turned off (disabled) travels as one more entry, incomplete and
// saying why, so a client can say "iTerm2 scanning is off" instead of drawing
// those tabs as nothing.
const recordsBudget = 2 * time.Second

// recordsContext is that budget, and it deliberately does not inherit the
// request's deadline.
//
// **A read that was never given any time did not find nothing; it was not
// asked.** The session list's request carried one eight-second deadline for
// everything, the terminal scan spent all of it, and the record reads that
// follow then ran on a context that was already dead. Every one of them failed
// at once, the response carried `obligation_list_unreadable` and
// `own_records_unreadable`, and the rows lost the broker's task titles and
// fell back to `Clawdline task <id>` — while the titles sat in the database,
// readable, a millisecond away.
//
// So the records are taken off that clock. The cancellation is dropped with
// it, which is the right trade for reads of this daemon's own store: they are
// local, they are bounded here, and a client that hung up costs at most this
// long. What it buys is that "unreadable" in the answer means the store could
// not be read — never that the scan in front of it was slow.
func recordsContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), recordsBudget)
}

// liveOf is a session reduced to the identity the Swift store's records are
// compared with. The start time is asked of the kernel here, once per row per
// reading: it is one sysctl, and a cached one would be the one fact that could
// be wrong about a process that replaced another in the same second.
func liveOf(item session.Session) ownrecords.Live {
	return ownrecords.Live{
		TerminalID:     item.ID,
		TTY:            item.TTY,
		Assistant:      string(item.Assistant),
		PID:            int64(item.PID),
		ProcessStart:   ownrecords.ProcessStart(item.PID),
		ConversationID: item.ConversationID,
	}
}

// rowLabel picks the first display name available for the Session.
func rowLabel(item session.Session, titles ownrecords.Titles, project string) string {
	rungs := item.Rungs
	rungs.Manual = titles.Manual
	rungs.Orchestrator = titles.Orchestrator
	if titles.AgentNamedBoard && item.CustomTitle != "" && rungs.Manual == "" {
		rungs.Orchestrator = ""
		rungs.Conversation = item.CustomTitle
	}
	if rungs.Thread == "" {
		rungs.Thread = titles.Automatic
	}
	if rungs.Manual == "" && rungs.Orchestrator == "" && rungs.Conversation == "" &&
		rungs.Thread == "" && rungs.Handle == "" && project != "" {
		assistant := session.Coordinate(session.Session{Assistant: item.Assistant})
		if assistant != "" {
			return assistant + " · " + project
		}
		return project
	}
	if label := session.PreferredLabel(rungs); label != "" {
		return label
	}
	return item.Label
}

func WireShells(shells []session.Shell) []contract.SessionShell {
	if len(shells) == 0 {
		return nil
	}
	out := make([]contract.SessionShell, 0, len(shells))
	for _, sh := range shells {
		out = append(out, contract.SessionShell{
			ID:      sh.ID,
			At:      sh.At.Unix(),
			Command: sh.Command,
			What:    sh.What,
			Doing:   sh.Doing,
		})
	}
	return out
}

func wireIcon(g icon.Grid) *contract.Icon {
	if len(g.Cells) == 0 && g.SVG == "" {
		return nil
	}
	cells := g.Cells
	if cells == nil {
		cells = [][]*string{}
	}
	return &contract.Icon{Accent: g.Accent, Cells: cells, Svg: g.SVG}
}

// wireMover is the one place a mover crosses from the domain to the wire. It is
// a function rather than a literal in three handlers because a mover that means
// something different in the obligation list than in a close reason is exactly
// the drift this contract exists to prevent.
func wireMover(m task.Mover) contract.Mover {
	return contract.Mover{Kind: contract.MoverKind(m.Kind), ID: m.ID}
}

// workState is this daemon's own projection, used only when its own records
// cannot be read: it gathers this session's axes and hands them to the
// projection.
func wireWindows(windows []limits.Window) []contract.SessionLimitWindow {
	out := make([]contract.SessionLimitWindow, 0, len(windows))
	for _, w := range windows {
		row := contract.SessionLimitWindow{Name: w.Name, Hit: w.Hit}
		if w.UsedPercent != nil {
			row.UsedPercent = *w.UsedPercent
		}
		if w.ResetsAt != nil {
			row.ResetsAt = *w.ResetsAt
		}
		out = append(out, row)
	}
	return out
}

// sessionLimits is what the Swift app's `/info` puts under `limits`: the
// account-level plan windows of the session's assistant
// (`AssistantQuota.machineLimits`), stamped with the moment they were read. A
// session with no assistant has none and no stamp.
//
// The windows come with the age of the record they were read from, the line
// that age is judged against, and — when there are none — which of the four
// kinds of nothing that was. A status line that draws a percentage without
// them draws a number from three hours ago as a number from now.
func (s *Server) sessionLimits(assistant session.Assistant, now time.Time) *contract.SessionLimits {
	out := &contract.SessionLimits{Windows: []contract.SessionLimitWindow{}}
	if assistant != session.AssistantClaude && assistant != session.AssistantCodex {
		return out
	}
	read := s.quotaReader().Machine(string(assistant), now)
	out.Windows = append(out.Windows, wireWindows(read.Windows)...)
	if read.At != nil {
		out.At = *read.At
		out.AgeSeconds = ageSeconds(*read.At, now)
	}
	if read.FreshFor > 0 {
		fresh := read.FreshFor
		out.FreshForSeconds = &fresh
	}
	out.Stale = read.Stale
	out.Detail = read.Detail
	out.UnknownReason = contract.AssistantUnknownReason(read.Reason)
	out.CreditsInUse = read.CreditsInUse
	if read.CreditBalance != nil {
		out.CreditBalance = *read.CreditBalance
	}
	out.ReadAtMs = now.UnixMilli()
	return out
}

// ageSeconds is how old a provider record is now, never negative: a record
// stamped in the future is nought seconds old, not a negative age.
func ageSeconds(observedAt int64, now time.Time) *int64 {
	age := now.Unix() - observedAt
	if age < 0 {
		age = 0
	}
	return &age
}

func SessionRecordsContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return recordsContext(ctx)
}
func SessionLive(item session.Session) ownrecords.Live { return liveOf(item) }
func SessionSourceComplete(inv session.Inventory, item session.Session) bool {
	return sourceCompleteRow(inv, item)
}
func CloudListComplete(scan contract.Scan) bool                      { return cloudListComplete(scan) }
func ProtocolOwnedConversation(item session.Session) bool            { return protocolOwnedConversation(item) }
func OnScreenSessions(items []session.Session) []ownrecords.OnScreen { return onScreen(items) }

type rowInput struct {
	live                            ownrecords.Live
	latestRun, latestDelivery       store.Event
	latestRunErr, latestDeliveryErr error
}

func SessionReceiptSuperseded(live ownrecords.Live, run, delivery store.Event, runErr, deliveryErr error, receipt *contract.WorkDisposition) (bool, bool) {
	return receiptSuperseded(rowInput{live: live, latestRun: run, latestDelivery: delivery, latestRunErr: runErr, latestDeliveryErr: deliveryErr}, receipt)
}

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

// The plan-window reader lives beside the Server rather than in it so this
// process-wide, short-lived cache adds no field to server.go.
// wireWindows is a reading's windows as the wire spells them, in both places
// a window is sent.
