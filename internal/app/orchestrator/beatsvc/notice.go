package beatsvc

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

var ZeroTime time.Time

type NoticeBody = outboxsvc.NoticeBody

type noticeTask = outboxsvc.NoticeTask

func CarriedByHand(id string) string { return outboxsvc.CarriedByHand(id) }

func LandCommand(id string, state brokerstate.LandingState) string {
	return outboxsvc.LandCommand(id, state)
}

const (
	SeenByLanding    = outboxsvc.SeenByLanding
	SeenByProposal   = outboxsvc.SeenByProposal
	SeenInTranscript = outboxsvc.SeenInTranscript
)

func (b *Service) noticePump() outboxsvc.NoticePump[brokerstate.Record] {
	return outboxsvc.NoticePump[brokerstate.Record]{
		Memory: &b.tasks.Outbox, Store: b.tasks.Store, Delivery: noticeDelivery{b},
		Policy: outboxsvc.NoticePolicy{
			Attempts: brokerstate.AttemptLimit, HoldStep: NoticeHoldStep, MaxHold: MaxNoticeHold,
			MaxChoosing: MaxChoosingHold, RetypeAge: maxRetypeAge, PageSize: brokerstate.CompletionsPage,
			AckWait: brokerstate.AckWaitDelay,
		},
		Now: b.tasks.Now, Language: b.host.ProductLanguage, RawLanguage: b.host.Language, RunRecorded: b.runtime.RunRecorded,
	}
}

func (b *Service) PumpNotices(ctx context.Context) int { return b.noticePump().Pump(ctx) }

func (b *Service) NoticeSeen(ctx context.Context, taskID, how string) {
	b.noticePump().Seen(ctx, taskID, how)
}

func (b *Service) MoveNotice(ctx context.Context, taskID string, seen brokerstate.Notice, kind string, change func(*brokerstate.Notice)) bool {
	return b.noticePump().Move(ctx, taskID, seen, kind, change)
}

func (b *Service) RetypeIfIdle(ctx context.Context, r brokerstate.Record, live []session.Session, now time.Time) bool {
	return b.noticePump().RetypeIfIdle(ctx, noticeSubject(r), live, now)
}

func noticeSubject(r brokerstate.Record) outboxsvc.NoticeSubject[brokerstate.Record] {
	return outboxsvc.NoticeSubject[brokerstate.Record]{Record: r, ID: r.ID, Notice: r.Notice, Root: r.Root}
}

type noticeDelivery struct{ b *Service }

func (d noticeDelivery) Load(ctx context.Context, id string) (outboxsvc.NoticeSubject[brokerstate.Record], error) {
	r, _, err := d.b.tasks.Record(ctx, id)
	return noticeSubject(r), err
}

func (d noticeDelivery) TerminalFor(ctx context.Context, id, assistant string) (session.Session, error) {
	return d.b.host.TerminalFor(ctx, id, assistant)
}

func (d noticeDelivery) Choosing(ctx context.Context, id string) bool {
	return d.b.host.IsChoosing(ctx, id)
}

func (d noticeDelivery) NoticeRead(ctx context.Context, target session.Session, id string) (bool, error) {
	if d.b.host.Sessions == nil || !d.b.host.Sessions.SupportsNoticeRead() {
		return false, nil
	}
	return d.b.host.Sessions.NoticeRead(ctx, target, id)
}

func (d noticeDelivery) Composer(ctx context.Context, id, assistant string) (brokerstate.ComposerState, string) {
	state, screen := d.b.readComposer(ctx, id, assistant)
	if state != brokerstate.ComposerDraft {
		return state, ""
	}
	return state, ComposerHolds(screen, session.Assistant(assistant))
}

func (d noticeDelivery) MayStash(assistant string) bool { return d.b.MayStash(assistant) }

func (d noticeDelivery) StashDraft(text string, composer *string) brokerstate.Prepare {
	return StashDraft(text, composer)
}

func (d noticeDelivery) SettleEmpty(ctx context.Context, r brokerstate.Record) bool {
	settled, _ := d.b.maintenance.settleEmpty(ctx, r)
	return settled
}

func (d noticeDelivery) Wire(ctx context.Context, r brokerstate.Record) (string, error) {
	return d.b.completionWire(ctx, r)
}

func (d noticeDelivery) CanType() bool { return d.b.host.CanType() }

func (d noticeDelivery) Type(ctx context.Context, terminal, text string, prepare brokerstate.Prepare) error {
	return d.b.typeNotice(ctx, terminal, text, prepare)
}

func (d noticeDelivery) NothingTyped(err error) bool { return brokerstate.NothingTyped(err) }

func (d noticeDelivery) StashWithheld(err error) bool {
	return errors.Is(err, ErrStashWithheld)
}

func (d noticeDelivery) Live(ctx context.Context) []session.Session {
	if d.b.host.Live == nil {
		return nil
	}
	return d.b.host.Live(ctx)
}

// NoticeHoldStep is how long one hold lasts before the root is looked at again.
// Short, because what it is waiting for — a menu answered, a lane released, a
// draft sent — is over in seconds and the notice should go the moment it is.
const NoticeHoldStep = 20 * time.Second

// MaxNoticeHold is how long one notice may be held for one reason before the
// hold stops being free.
//
// A hold has to be bounded, and both ways of bounding it are wrong on their
// own: holding for ever is how a notice quietly never arrives, and typing
// anyway is the draft this hold exists to protect. So at the limit the hold
// spends an attempt instead — the record says the machine tried and could not,
// the budget walks toward dead letter as it does for any other reason nothing
// was typed, and the person is pushed when it gets there. Ten minutes: three
// rungs of the acknowledgement ladder, and somebody who has not touched a
// half-written line in ten minutes is not about to. A menu is the exception,
// with a ceiling of its own (maxChoosingHold).
const MaxNoticeHold = 10 * time.Minute

// MaxChoosingHold is how long one notice may be held because its root is
// showing something waiting to be answered.
//
// A menu is not like the other holds. A lane is released in seconds and a draft
// is sent or abandoned in minutes, but a question is answered when its person
// comes back, and on 2026-09-25 that was two hours and fourteen minutes: a root
// showed a question from 19:54 to 22:08, its child finished at 20:07, and ten
// minutes of holding at a time spent all eight attempts by 21:27. The notice
// was a dead letter when the person answered, and the root carried on not
// knowing. So a menu holds for free, for hours — nobody is at fault and nothing
// was tried — and at this ceiling the notice goes to dead letter in one step,
// saying so, with the push that owes the person. Twelve hours covers a night
// away from the machine; past it the person is told rather than kept waiting
// on a machine that is. A dead letter is still typed once more when its root
// next reads idle (retypeDeadLetters).
const MaxChoosingHold = 12 * time.Hour

// maxRetypeAge is how old a dead letter may be and still be typed once more
// when its root reads idle. A day: the case this exists for is a root that was
// busy when its notice gave up and is back within the same working day. Older
// ones stay listed — on the completions list and the root's own session-todos —
// and are re-armed only by a person (Rearm), so a root that has been open for a
// week is not handed last week's notices the first time it goes quiet.
const maxRetypeAge = 24 * time.Hour

// FinishedLine is the sentence typed into the root's tab.
func (b *Service) FinishedLine(r brokerstate.Record, noticeID string) string {
	if r.Callback != nil {
		short := r.ID
		if len(short) > 8 {
			short = short[:8]
		}
		return brokerstate.CallbackFinishedLine(r, short, noticeID)
	}
	task := outboxsvc.FinishedTask{
		ID: r.ID, State: r.State, Verdict: r.Verdict, Claims: len(r.Lease()) > 0,
		Stalled: r.Stalled(), Leftovers: len(leftoversOf(r)),
	}
	if r.Landing != nil {
		if r.Landing.State == brokerstate.LandingPending {
			task.PendingLanding = landingLine(r)
		}
		task.EmptyLanding = r.Landing.State == brokerstate.LandingNothingToLand && r.Landing.Note == brokerstate.LandingEmptyNote
	}
	return outboxsvc.FinishedLine(task, noticeID)
}

// landingLine is the clause the completion notice spends on the landing this
// delivery has just opened.
//
// **It used to ask for an action that had already happened.** "claimed work
// may still be in the shared tree; mark landing pending so other roots can see
// it" was typed at a root whose child's landing the broker had itself just
// opened as pending — so the only thing it asked for was already done, and the
// one thing worth saying was left unsaid. Measured on 2026-09-20: sixteen
// deliveries were refused `nothing_delivered` four hours after this line went
// out, every one of them for a branch that was empty at the moment it was
// typed and that nobody had been told was empty (work-system-review §2.3,
// W1-a; G3: knowing and not saying is the most expensive silence here).
//
// So it says what this broker knew at that moment and nothing else, and for an
// empty branch it says it while the checkout is still on disk — which is the
// whole point of saying it now. Why each state asks for what it asks is the
// guide's §6; the clause keeps the fact and the action. It never refuses the
// delivery and it never commits anything itself: rejecting finished work does
// not bring the work back, and a daemon committing somebody's changes is an
// irreversible act it has no standing to take (§2.3, the two paths
// deliberately not taken).
//
// **Every action it names is a command that works** (2026-10-02). It said
// "merge it, then record the landing" to a root whose merge the broker records
// by itself (landing_detect.go); the root that did as told POSTed a landing by
// hand and was refused. And "record abandoned" named a route no command
// reached. So a merge is said to be enough, and anything a root still records
// by hand is spelled as `clawdline task land`, which carries the orchestrator
// token; landLine is the one place that spells it.
func landingLine(r brokerstate.Record) string {
	branch, path := "", ""
	if r.Worktree != nil {
		branch, path = r.Worktree.Branch, r.Worktree.Path
	}
	if r.State == brokerstate.StateCancelled && r.Landing.Settlement == brokerstate.SettlementCarried {
		// What a cancelled child committed is not thrown away: the branch
		// stays, and the note counts what is on it (cancelledBranchNote).
		return r.Landing.Note + "; merge what you want of it, or " + LandCommand(r.ID, brokerstate.LandingAbandoned)
	}
	switch r.Landing.Settlement {
	case brokerstate.SettlementEmpty:
		return "nothing is committed on branch " + branch + "; commit in " + path +
			" before the sweep takes it, or " + LandCommand(r.ID, brokerstate.LandingAbandoned)
	case brokerstate.SettlementCarried:
		// The cherry-pick alternative is `clawdline task show`'s to print
		// (CarriedByHand), not every notice's: it was a third of this clause,
		// typed at every root for the rare one that does not merge.
		return "committed on branch " + branch + "; a merge records its landing by itself"
	case brokerstate.SettlementUnreadable:
		return "branch " + branch + " could not be read; look at it, then run " +
			LandCommand(r.ID, brokerstate.LandingLanded) + " or " + LandCommand(r.ID, brokerstate.LandingAbandoned)
	}
	return "it wrote the shared checkout; record the landing with " + LandCommand(r.ID, brokerstate.LandingLanded) +
		", or run " + LandCommand(r.ID, brokerstate.LandingAbandoned)
}

// outstandingFor is how many other tasks of one root are still running: the
// `outstanding` field, which nothing wrote until now.
//
// A store that cannot answer refuses rather than answering 0. The number
// would be indistinguishable from "nothing else of yours is running", which
// is the sentence this field existed to say wrongly; the attempt is spent as
// any other failure to put the line on the root's screen is, and retried.
func (b *Service) outstandingFor(ctx context.Context, r brokerstate.Record) (int, error) {
	if r.Root == nil || r.Root.SessionID == "" {
		return 0, nil
	}
	live, err := b.tasks.LiveTasks(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, other := range live {
		if other.ID == r.ID || other.Root == nil {
			continue
		}
		if other.Root.SessionID == r.Root.SessionID {
			n++
		}
	}
	return n, nil
}

// NoticeWire is the whole line typed into the root, wrapper and all.
func (b *Service) NoticeWire(ctx context.Context, r brokerstate.Record) (string, error) {
	if r.Notice == nil {
		return "", fmt.Errorf("this task has no completion envelope")
	}
	outstanding, err := b.outstandingFor(ctx, r)
	if err != nil {
		return "", fmt.Errorf("this machine could not count the root's other running tasks: %w", err)
	}
	return outboxsvc.WrapNotice(NoticeBody{
		Protocol:  brokerstate.NoticeProtocol,
		Version:   brokerstate.CompletionNoticeVersion,
		Kind:      NoticeKind(r),
		Task:      noticeTask{ID: r.ID, Title: r.Title},
		State:     string(r.State),
		NoticeID:  r.Notice.ID,
		Outstand:  outstanding,
		Leftovers: len(leftoversOf(r)),
		Released:  (r.State == brokerstate.StateTimeout || r.State == brokerstate.StateCancelled) && len(r.Lease()) > 0,
		Body:      b.FinishedLine(r, r.Notice.ID),
	})
}

func ReminderWire(r brokerstate.Record) (string, error) {
	return outboxsvc.ReminderWire(r.ID, r.Notice)
}

// completionWire is what one attempt types: the whole notice the first time
// it reaches the root's screen, and the reminder after that. DeliveredAt is
// the ledger's, so a daemon restarted between the two still knows which.
func (b *Service) completionWire(ctx context.Context, r brokerstate.Record) (string, error) {
	if r.Notice != nil && !r.Notice.DeliveredAt.IsZero() {
		return ReminderWire(r)
	}
	return b.NoticeWire(ctx, r)
}

// leftoversOf is what a task's delivery said it did not do, or nothing at all
// for a task that has no result — a timeout, a tab that never opened. A
// broker's own verdict never names leftovers: it is not the child speaking.
func leftoversOf(r brokerstate.Record) []work.Leftover {
	if r.Result == nil {
		return nil
	}
	return r.Result.Leftovers
}

// RootCompletions is every completion notice nobody has acknowledged whose
// root is this conversation — pending, delivered or dead — newest first. It is
// the pull path: a root reads its own list at every turn boundary, so a line it
// never saw typed still reaches it at its next one.
func (b *Service) RootCompletions(ctx context.Context, conversation string) ([]brokerstate.Completion, error) {
	all, err := b.runtime.Completions(ctx, false)
	if err != nil {
		return nil, err
	}
	out := []brokerstate.Completion{}
	for _, c := range all {
		if c.Notice.State == brokerstate.NoticeAcknowledged || c.Record.Root == nil || c.Record.Root.SessionID != conversation {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// ResultPath is where a task's result.json is, as the notice names it.
func (b *Service) ResultPath(taskID string) string {
	return filepath.Join(b.tasks.Resources.Tasks.Path(taskID), "result.json")
}

// readComposer asks the root's own screen what is in its composer.
//
// A daemon with no screen reader at all answers empty, as the briefing path
// does (composerReady): the machines where that is true are the ones this broker
// can only drive blind, and a notice that is never typed there is a promise
// broken to keep a draft that may not exist.
//
// A reader that is there and did not answer this time also answers empty, and
// the direction is the opposite of the briefing's on purpose. A briefing's
// Return can answer a workspace-trust dialog and kill the task; a notice typed
// onto a draft submits that draft, which is a person's sentence lost and not the
// machine's state corrupted. Weighed against holding every notice on a Mac whose
// root terminal cannot be captured — which would turn every completion into a
// dead letter and a push — the notice goes.
func (b *Service) readComposer(ctx context.Context, terminalID, assistant string) (brokerstate.ComposerState, string) {
	if !b.host.CanReadScreen() {
		return brokerstate.ComposerEmpty, ""
	}
	// The look belongs to the notice about to be typed, not to a poll: a
	// root whose terminal's polling is switched off is still read for it
	// (ports.Asked), so a draft there is stashed rather than submitted.
	screen, ok := b.host.CaptureScreen(ports.Asked(ctx), terminalID)
	if !ok {
		return brokerstate.ComposerEmpty, ""
	}
	return brokerstate.ReadComposer(screen, session.Assistant(assistant)), screen
}

// MayStash is whether a root's composer text may be put to Claude Code's stash
// (stash.go): a Claude Code root, a daemon that can press a key inside the
// send's lane turn, and a ctrl+s that still means what was measured.
func (b *Service) MayStash(assistant string) bool {
	if session.Assistant(assistant) != session.AssistantClaude || !b.host.CanTypePrepared() {
		return false
	}
	return !b.host.StashRebound()
}

// typeNotice is typeLine, with prepare run first inside the same lane turn when
// there is one.
func (b *Service) typeNotice(ctx context.Context, terminalID, text string, prepare brokerstate.Prepare) error {
	if prepare == nil {
		return b.host.TypeLine(ctx, terminalID, text)
	}
	if err := brokerstate.Outside(); err != nil {
		return err
	}
	return b.host.TerminalIO.TypePrepared(ctx, terminalID, text, prepare)
}
