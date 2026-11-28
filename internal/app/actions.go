package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// Actions carries out what a person asks of one session: type into it, stop
// what it is doing, or take it away.
//
// Every one of them goes through here rather than straight to a terminal host,
// because each has a precondition that is not the terminal's to check. The
// terminal will happily close a session that still owes somebody a landing.
type Actions struct {
	// PendingTodoOwner pins the first to-do send to its recorded process.
	PendingTodoOwner string
	Inventory        Inventory
	// Reading is the machine's one reading, when the daemon wiring this holds
	// one. Find asks it for a reading taken now, because what Find answers
	// refuses a person's action by saying their session is not there; nil
	// scans through Inventory directly, which is what a test wants.
	Reading       *InventoryReading
	Terminals     []ports.TerminalHost
	RemoteControl interface {
		SendRemote(context.Context, session.Session, string, func() error) error
	}
	// Antigravity verifies the live native conversation before every terminal effect.
	Antigravity           ports.AntigravityBindings
	AntigravityFirstInput ports.AntigravityFirstInputs
	// AntigravityPolicy rechecks managed authority around every bound IO effect.
	// Isolated unmanaged adapters may omit it; server composition always sets it.
	AntigravityPolicy func(context.Context, ports.AntigravityBinding) error
	Store             *store.Store
	// Owed is what the sessions on this machine still owe — the broker's
	// pending landings, read at the moment of asking (D01). Nil is a daemon
	// that cannot say, and a close is then refused as unknown rather than
	// let through: an unanswered question is not an empty list.
	Owed func(ctx context.Context) ([]task.Obligation, error)
	// Pictures is what a send with pictures needs besides a terminal. A zero
	// value refuses pictures rather than dropping them.
	Pictures Pictures
	// Lanes is where every write to a terminal takes its turn: one writer per
	// terminal, one ceiling for the machine (lane, D22). Nil means the
	// process-wide set, so an Actions built anywhere still shares the one
	// lane per terminal — two sets of lanes would be two writers again.
	Lanes *lane.Lanes
	// Restore is told of every close, so the record of this boot's sessions
	// never offers a conversation the person closed here. Nil tells nobody.
	Restore *SessionRestore
	// Archives is the archive record Archive writes to after a close. Nil
	// refuses every archive.
	Archives *SessionArchive
	// Processes ends a session no terminal backend lists (ProcessCloser).
	Processes ports.ProcessCloser
	// ReleaseUnstarted takes the session off every Board item it owns that
	// nobody has started, before a forced close ends it (docs/work-system.md).
	// It runs only once the person has seen those items listed and pressed
	// close anyway. Nil releases nothing.
	ReleaseUnstarted func(ctx context.Context, s session.Session) error
	// ReleaseAwaitingDeploy takes the session off every Board item it owns
	// whose deploy it already put to the person as a decision, before any
	// close ends it, forced or not; the decision stays open
	// (docs/work-system.md). Nil releases nothing.
	ReleaseAwaitingDeploy func(ctx context.Context, s session.Session) error
	// StopHeavyCallbacks cancels the heavy commands the session handed to the
	// daemon, queued or running, once the session is gone: their only reader
	// was that session, and a queued one would otherwise still take the
	// machine's compile slot for nobody. It runs after the close and cannot
	// undo it, so a failure is the hook's to log. Nil stops nothing.
	StopHeavyCallbacks func(ctx context.Context, s session.Session)
}

// CloseReleaseFailed: a close could not take the session off the Board items
// it releases (unstarted ones under force, ones awaiting the person to deploy
// always), so nothing was closed.
const CloseReleaseFailed = "close_release_failed"

// laneWait is the longest a write waits for its terminal's turn.
var laneWait = 10 * time.Second

// terminalLanes is the process-wide set an Actions with no Lanes uses.
var terminalLanes = lane.New(lane.DefaultLimit)

// TerminalLanes is the process-wide set, for a daemon that wires one Lanes
// through every writer and wants it to be this one.
func TerminalLanes() *lane.Lanes { return terminalLanes }

func (a Actions) lanes() *lane.Lanes {
	if a.Lanes != nil {
		return a.Lanes
	}
	return terminalLanes
}

type remoteControlUserKey struct{}

// WithRemoteControlUserSubmission is set by an authenticated person-send
// transport. Broker and peer-agent messages must not acquire human origin.
func WithRemoteControlUserSubmission(ctx context.Context) context.Context {
	return context.WithValue(ctx, remoteControlUserKey{}, true)
}

type operationCheckKey struct{}

// WithOperationCheck attaches caller authorization to this request, never to shared Actions.
func WithOperationCheck(ctx context.Context, check func() error) context.Context {
	return context.WithValue(ctx, operationCheckKey{}, check)
}

func checkOperation(ctx context.Context) error {
	if check, ok := ctx.Value(operationCheckKey{}).(func() error); ok {
		return check()
	}
	return nil
}

// turn takes the terminal's lane for one whole write. A full machine, or a
// caller that gave up waiting, is `busy` — the Swift app's code for a full
// terminal queue, answered 429 — and nothing was typed.
func (a Actions) turn(ctx context.Context, s session.Session) (func(), error) {
	// The wait is bounded apart from the caller's own deadline: the broker's
	// notice pump runs inside its beat, and a beat held longer than three
	// ticks is reported stalled. Ten seconds is past any single send and
	// short of a picture send, which is a caller that can try again.
	wait, cancel := context.WithTimeout(ctx, laneWait)
	defer cancel()
	release, err := a.lanes().Acquire(wait, lane.TerminalKey(string(s.Backend), s.ID))
	if err != nil {
		return nil, Refusal{RawDetail: true, Code: "busy", Detail: err.Error(), Cause: err}
	}
	if err := checkOperation(ctx); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// Refusal is a typed no, in the shape every refusal on this daemon has.
type Refusal struct {
	Code   string
	Detail string
	// RawDetail marks runtime or external content that must not be keyed by
	// catalog string equality when the HTTP transport writes this refusal.
	RawDetail bool `json:"-"`
	// Reasons is filled when a close is refused, so the caller can say what is
	// in the way rather than only that something is.
	Reasons []task.CloseReason
	// Cause is the typed error underneath, when there is one — a lane.Busy,
	// so a caller that treats backpressure differently from failure can tell.
	Cause error
}

func (r Refusal) Error() string { return r.Code + ": " + r.Detail }

// Unwrap exposes Cause to errors.As.
func (r Refusal) Unwrap() error { return r.Cause }

// Find resolves one session id against a current reading of the machine.
//
// The two ways this fails are deliberately different codes. A complete reading
// that does not contain the id has proved the session is gone. An incomplete
// one has proved nothing, and answering `not_found` there would turn a terminal
// that lost accessibility for a moment into a session somebody deleted.
//
// **Which reading has to be complete is the source that would have listed this
// id, and that source alone** (D05 ③). It used to be the whole merged reading,
// whose Complete is the AND over every source — so on this Mac, where one
// iTerm2 window has answered null to `tabs()` in every reading for hours, a
// tmux pane that tmux listed completely could never be shown to have gone, and
// a session the person had closed came back from their phone as
// `session_unknown: it is not absent, it is unseen`. The id's own shape says
// which source issues it (session.SourceForID); an id in no source's shape
// falls back to the whole reading, which is where it started.
func (a Actions) Find(ctx context.Context, id string) (session.Session, error) {
	return findInInventory(a.read(ctx), id)
}

// FindForRead may use an unverified row the list already showed. It is only
// for read-only routes: a transcript remains a read of that row's provider
// file even while iTerm2 cannot enumerate tabs. Actions still call Find and
// demand a fresh terminal reading before they change anything.
func (a Actions) FindForRead(ctx context.Context, id string) (session.Session, error) {
	if a.Reading != nil {
		return findInInventory(a.Reading.Fast(ctx), id)
	}
	return findInInventory(a.Inventory.Read(ctx), id)
}

func findInInventory(inv session.Inventory, id string) (session.Session, error) {
	for _, item := range inv.Sessions {
		if item.ID == id {
			return item, nil
		}
	}
	source := session.SourceForID(id)
	if proves, why := inv.ProvesAbsence(source); !proves {
		return session.Session{}, Refusal{
			Code:      "session_unknown",
			RawDetail: true,
			Detail: fmt.Sprintf("this reading of the machine (%s) does not answer for %s, so %s is not absent, "+
				"it is unseen: %s", inv.Provenance, sourceName(source), id, why),
		}
	}
	return session.Session{}, Refusal{
		Code:      "session_not_found",
		RawDetail: true,
		Detail:    fmt.Sprintf("no session %s in a complete reading of %s on this machine", id, sourceName(source)),
	}
}

// sourceName is how a refusal names the source that owes the answer, including
// when there is none to name.
func sourceName(source string) string {
	if source == "" {
		return "this machine"
	}
	return source
}

// read is a reading taken for this call. An action names a session and then
// acts on it, so a held reading could refuse a tab opened a second ago as
// absent, or type into one that has since gone.
func (a Actions) read(ctx context.Context) session.Inventory {
	if inv, ok := useTakenReading(ctx); ok {
		return inv
	}
	if a.Reading != nil {
		return a.Reading.Fresh(ctx)
	}
	return a.Inventory.Read(ctx)
}

// host returns the terminal that owns this session.
//
// **A row only the process table saw is driven by the backend that holds its
// tty**, when one does (ports.TTYHolder). With iTerm2's listing switched off,
// every assistant in a hand-opened iTerm2 tab is such a row: refusing it as
// having no backend left a Note's reply, a send from the phone and a menu
// answer all failing with backend_unsupported, while the tab was plainly
// there. Whether the tty is iTerm2's is read from the process table, so
// asking costs no Apple Event. A tty no backend holds — another terminal
// application — is refused as before.
func (a Actions) host(ctx context.Context, s session.Session) (ports.TerminalHost, error) {
	if s.Backend == session.BackendClaudeRemote {
		return nil, Refusal{Code: "backend_unsupported", Detail: "Use Claude to answer requests, interrupt or close this Remote Control session"}
	}
	if session.SourceForID(s.ID) == "ps" {
		tty := s.TTY
		if tty == "" {
			tty = s.ID
		}
		for _, h := range a.Terminals {
			if holder, ok := h.(ports.TTYHolder); ok && holder.HoldsTTY(ctx, tty) {
				return h, nil
			}
		}
		return nil, Refusal{Code: "backend_unsupported", RawDetail: true,
			Detail: "this process has no terminal backend Clawdline can type into"}
	}
	for _, h := range a.Terminals {
		if h.Name() == string(s.Backend) {
			return h, nil
		}
	}
	return nil, Refusal{
		Code:      "backend_unsupported",
		RawDetail: true,
		Detail:    fmt.Sprintf("nothing on this machine drives a %q session", s.Backend),
	}
}

// Send types one line into a session and submits it.
//
// A nil error means the bytes reached the tty. It never means the assistant
// read them, and callers must not report it as delivery: whether a turn was
// taken is a separate fact with its own evidence, and the fleet list is where
// that answer lives.
//
// A refusal given before the first byte carries terminal.Unsent (or, for a
// lane that never came free, lane.Busy); a send_failed carries the terminal's
// own error. A caller deciding whether to type the same line again — the
// broker's briefing — reads that, and only that: after an Unsent it may, and
// after anything else the line may already be there.
func (a Actions) Send(ctx context.Context, id, text string) (session.Session, error) {
	if text == "" {
		return session.Session{}, Refusal{Code: "empty_text", Detail: "there is nothing to type",
			Cause: terminal.Unsent{Why: "there is nothing to type"}}
	}
	s, err := a.Find(ctx, id)
	if err != nil {
		return session.Session{}, beforeTheFirstByte(err)
	}
	return a.send(ctx, s, text)
}

// SendBoundWork carries the worker identity through the terminal lane. It
// rechecks the exact conversation and broker intent just before sending.
func (a Actions) SendBoundWork(ctx context.Context, target session.Session, text string, before func(context.Context) error) error {
	find := func() (session.Session, error) {
		s, err := a.Find(ctx, target.ID)
		if err != nil {
			return s, beforeTheFirstByte(err)
		}
		if s.ConversationID == "" || s.ConversationID != target.ConversationID ||
			s.Backend != target.Backend || s.Assistant != target.Assistant {
			return s, terminal.Unsent{Why: "the work Session's identity changed"}
		}
		return s, nil
	}
	s, err := find()
	if err != nil {
		return err
	}
	checked := WithOperationCheck(ctx, func() error {
		if _, err := find(); err != nil {
			return err
		}
		return before(ctx)
	})
	_, err = a.sendInput(checked, s, text, true)
	return err
}

// SendIfIdle types only when the fresh session reading positively says idle.
// It is the Board-assignment courtesy path: waiting, working and unknown all
// leave the durable assigned-item projection for the Session to pull later.
func (a Actions) SendIfIdle(ctx context.Context, id, text string) (session.Session, error) {
	if text == "" {
		return session.Session{}, Refusal{Code: "empty_text", Detail: "there is nothing to type",
			Cause: terminal.Unsent{Why: "there is nothing to type"}}
	}
	s, err := a.Find(ctx, id)
	if err != nil {
		return session.Session{}, beforeTheFirstByte(err)
	}
	if s.State != session.StateIdle {
		return s, Refusal{Code: "session_not_idle", Detail: "the Session is not positively observed idle",
			Cause: terminal.Unsent{Why: "the Session is not positively observed idle"}}
	}
	return a.send(ctx, s, text)
}

func (a Actions) send(ctx context.Context, s session.Session, text string) (session.Session, error) {
	return a.sendInput(ctx, s, text, false)
}

func (a Actions) sendInput(ctx context.Context, s session.Session, text string, bound bool) (session.Session, error) {
	if err := a.checkTodoProcess(s); err != nil {
		return s, err
	}
	ctx = ports.Asked(ctx)
	if s.Backend == session.BackendClaudeRemote {
		if allowed, _ := ctx.Value(remoteControlUserKey{}).(bool); !allowed {
			return s, beforeTheFirstByte(Refusal{Code: "backend_unsupported", Detail: "Remote Control text submission requires a person's send request"})
		}
		if a.RemoteControl == nil {
			return s, beforeTheFirstByte(Refusal{Code: "backend_unsupported", Detail: "Remote Control sending is unavailable on this daemon"})
		}
		release, err := a.turn(ctx, s)
		if err != nil {
			return s, err
		}
		defer release()
		if err := a.RemoteControl.SendRemote(ctx, s, text, func() error { return checkOperation(ctx) }); err != nil {
			return s, sendRefusal(s, err)
		}
		return s, nil
	}
	h, err := a.host(ctx, s)
	if err != nil {
		return session.Session{}, beforeTheFirstByte(err)
	}
	if err := questionOnScreen(s); err != nil {
		return s, err
	}
	release, err := a.turn(ctx, s)
	if err != nil {
		return s, err
	}
	defer release()
	if a.PendingTodoOwner != "" {
		live, err := a.Find(ctx, s.ID)
		if err != nil {
			return s, beforeTheFirstByte(err)
		}
		if err := a.checkTodoProcess(live); err != nil {
			return live, err
		}
		if err := questionOnScreen(live); err != nil {
			return live, err
		}
		s = live
	}
	// Whatever the message did to the screen is read live for a moment
	// (HeldScreens.Pressed), as after a key.
	defer a.Inventory.Held.Pressed(s.ID)
	if err := checkOperation(ctx); err != nil {
		return s, err
	}
	if bound && s.Backend == session.BackendOwned {
		protocol, ok := h.(ports.BoundProtocolSessionHost)
		if !ok {
			return s, terminal.Unsent{Why: "the native Session cannot confirm an immediate write"}
		}
		if err := protocol.SendBoundProtocol(ctx, s, text, func() error { return checkOperation(ctx) }); err != nil {
			var local interface{ BeforeWrite() bool }
			if errors.As(err, &local) && local.BeforeWrite() {
				return s, beforeTheFirstByte(err)
			}
			return s, err
		}
		return s, nil
	}
	if err := a.sendToHost(ctx, s, h, text); err != nil {
		return s, err
	}
	return s, nil
}

// sendRefusal is a terminal write that failed after it may have typed.
//
// A line typed and never submitted (terminal.Unsubmitted) is send_unsubmitted:
// it is in the session's input line now, and a person told only send_failed
// types it again, leaving two copies in one line. The daemon's own words are
// logged, never the text, so the next such line names why Enter was held back.
func sendRefusal(s session.Session, err error) Refusal {
	code := "send_failed"
	if errors.As(err, new(terminal.EffectBusy)) {
		code = "busy"
	} else if errors.As(err, new(terminal.Unsubmitted)) {
		code = "send_unsubmitted"
	}
	log.Printf("send: %s to session %s: %v", code, s.ID, err)
	return Refusal{RawDetail: true, Code: code, Detail: err.Error(), Cause: err}
}

// questionOnScreen refuses a line for a session whose fresh reading has a
// question on its screen, before a byte is typed.
//
// A dialog takes the paste as keystrokes of its own, or drops it: the line
// never reaches the input line, the send waits out its window and answers
// send_unsubmitted, and the card on the phone says the words are sitting in
// the input line when they are not. The Enter that the send holds back would
// have answered the dialog's highlighted row. What the person can do is answer
// the question — the row carries it as buttons — and send again.
func questionOnScreen(s session.Session) error {
	if s.Menu == nil {
		return nil
	}
	why := "the session is showing a question and would not read the line"
	if q := strings.TrimSpace(s.Menu.Question); q != "" {
		why += ": " + q
	}
	return Refusal{Code: "session_asking",
		Detail: "The session is showing a question, so nothing was typed. Answer it, then send again.",
		Cause:  terminal.Unsent{Why: why}}
}

// SendPrepared is Send with prepare run first, inside the same turn of the
// terminal's lane, so nobody else's line lands between what prepare saw and the
// text. prepare presses raw keys and looks at the screen; an error from it types
// nothing more and is the Refusal's Cause. The completion notice is the one
// caller: it clears a Claude Code root's composer through the CLI's own stash
// (orchestrator stash.go).
func (a Actions) SendPrepared(ctx context.Context, id, text string, prepare orchestrator.Prepare) (session.Session, error) {
	ctx = ports.Asked(ctx)
	if text == "" {
		return session.Session{}, Refusal{Code: "empty_text", Detail: "there is nothing to type",
			Cause: terminal.Unsent{Why: "there is nothing to type"}}
	}
	s, err := a.Find(ctx, id)
	if err != nil {
		return session.Session{}, beforeTheFirstByte(err)
	}
	if s.Assistant == session.AssistantAntigravity {
		return s, beforeTheFirstByte(antigravityOperationRefusal())
	}
	h, err := a.host(ctx, s)
	if err != nil {
		return session.Session{}, beforeTheFirstByte(err)
	}
	keys, ok := h.(ports.KeyHost)
	if !ok || a.Inventory.Screen == nil {
		return s, beforeTheFirstByte(Refusal{Code: "backend_unsupported",
			RawDetail: true,
			Detail:    fmt.Sprintf("nothing on this machine presses keys into and reads a %q session", s.Backend)})
	}
	if err := questionOnScreen(s); err != nil {
		return s, err
	}
	release, err := a.turn(ctx, s)
	if err != nil {
		return s, err
	}
	defer release()
	press := func(b []byte) error {
		if err := checkOperation(ctx); err != nil {
			return err
		}
		return keys.Keystroke(ctx, s, b)
	}
	look := func() (string, bool) { return a.Inventory.Screen.Capture(ctx, s) }
	if err := prepare(ctx, press, look); err != nil {
		return s, Refusal{RawDetail: true, Code: "send_withheld", Detail: err.Error(), Cause: err}
	}
	if err := checkOperation(ctx); err != nil {
		return s, err
	}
	if err := a.sendToHost(ctx, s, h, text); err != nil {
		return s, err
	}
	return s, nil
}

// beforeTheFirstByte marks a refusal Send gave before writing anything as
// terminal.Unsent, so it is not mistaken for a write that failed part way.
func beforeTheFirstByte(err error) error {
	r, ok := err.(Refusal)
	if !ok || r.Cause != nil {
		return err
	}
	r.Cause = terminal.Unsent{Why: r.Detail}
	return r
}

// Pictures is where a send puts its pictures and how it lends them to an assistant.
type Pictures struct {
	Drops      *artifacts.Drops
	Pasteboard PictureLender
}

// PictureLender is the pasteboard, as a send borrows it (artifacts.Pasteboard).
type PictureLender interface {
	Available() bool
	Borrow(ctx context.Context) (*artifacts.Borrowed, error)
	Offer(ctx context.Context, b *artifacts.Borrowed, path string) error
	GiveBack(ctx context.Context, b *artifacts.Borrowed) error
}

// typist types text into a session without submitting it. Only the picture
// path needs that, because only there is the prompt assembled in pieces.
type typist interface {
	Type(ctx context.Context, s session.Session, text string) error
}

// Pauses between the pieces of a prompt with pictures in it, the Swift app's:
// the far side reads the pasteboard when it handles Ctrl-V, which is not the
// instant the byte arrives, and the last picture is still being read after the
// Return.
var (
	pictureSettle = 250 * time.Millisecond
	submitSettle  = 200 * time.Millisecond
)

// keyPaste is Ctrl-V, sent as a key and outside any paste: inside one it is
// just a character.
var keyPaste = []byte{0x16}

// The pasteboard is one thing on the machine, so picture sends take turns at
// it. A few may wait; past that the answer is `busy` before anything is typed,
// which is the difference between a queue and a pile.
var (
	pasteboardSlot    = make(chan struct{}, 1)
	pasteboardWaiting atomic.Int32
)

const pasteboardQueue = 4

// SendWithPictures is `sendTerminal` with `images`: text, pictures, or both.
//
// Each picture arrives as a `data:` URL, is drawn and written out again as PNG
// (artifacts.Normalize) and saved in the drop cache. Into a Claude Code session
// each one is then lent to the pasteboard and pasted with Ctrl-V, so it arrives
// as `[Image #1]`. Codex also accepts image paste events. When the pasteboard
// path is unavailable, either assistant receives the durable picture path so
// it can still read the image. A picture that cannot be decoded is left out; a
// message none of whose pictures can be is refused.
//
// A nil error means the bytes reached the tty, as for Send. Files that never
// reached one are removed; the rest are kept for the program to read later.
func (a Actions) SendWithPictures(ctx context.Context, id, text string, images []string) (session.Session, error) {
	ctx = ports.Asked(ctx)
	if len(images) == 0 {
		return a.Send(ctx, id, text)
	}
	policy := artifacts.ProductionPolicy
	if len(images) > policy.MaxImagesPerMessage {
		return session.Session{}, Refusal{Code: "bad_request",
			Detail: fmt.Sprintf("one message carries at most %d pictures", policy.MaxImagesPerMessage)}
	}
	// RC images use native content blocks and never touch the pasteboard.
	if remote, err := a.Find(ctx, id); err == nil && remote.Backend == session.BackendClaudeRemote {
		controls, ok := a.RemoteControl.(ports.ClaudeRemoteControls)
		person, _ := ctx.Value(remoteControlUserKey{}).(bool)
		if !ok || !person {
			return remote, beforeTheFirstByte(Refusal{Code: "backend_unsupported", Detail: "Remote Control image submission is unavailable"})
		}
		if err := a.checkTodoProcess(remote); err != nil {
			return remote, err
		}
		release, err := a.turn(ctx, remote)
		if err != nil {
			return remote, err
		}
		defer release()
		if err := controls.SendRemoteImages(ctx, remote, text, images, func() error { return checkOperation(ctx) }); err != nil {
			return remote, sendRefusal(remote, err)
		}
		return remote, nil
	}
	if a.Pictures.Drops == nil {
		return session.Session{}, Refusal{Code: "pictures_unavailable",
			Detail: "this daemon was started without a place to keep pictures"}
	}
	s, err := a.Find(ctx, id)
	if err != nil {
		return session.Session{}, err
	}
	if err := a.checkTodoProcess(s); err != nil {
		return s, err
	}
	h, err := a.host(ctx, s)
	if err != nil {
		return session.Session{}, err
	}
	// Grok takes pictures only as native ACP image blocks. Without an owning
	// protocol host nothing is stored, typed or sent.
	var native ports.ProtocolPictureHost
	if s.Assistant == session.AssistantGrok {
		protocol, ok := h.(ports.ProtocolPictureHost)
		if !ok || !protocol.OwnsProtocol(s) {
			return s, beforeTheFirstByte(Refusal{Code: "provider_images_unsupported", Detail: "Image input is not available for Grok in this integration yet."})
		}
		native = protocol
	}
	var paths []string
	for _, url := range images {
		raw, ok := artifacts.DecodeDataURL(url)
		if !ok {
			continue
		}
		pic, err := artifacts.Normalize(ctx, raw, policy)
		if err != nil {
			log.Printf("send: a picture was left out: %v", err)
			continue
		}
		if err := checkOperation(ctx); err != nil {
			a.Pictures.Drops.Discard(paths)
			return s, err
		}
		path, err := a.Pictures.Drops.Store(pic.Data, time.Now())
		if err != nil {
			log.Printf("send: a picture could not be kept: %v", err)
			continue
		}
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return s, Refusal{Code: "bad_request", Detail: "None of those were images I could read."}
	}
	if native != nil {
		if err := a.sendNativePictures(ctx, s, native, text, paths); err != nil {
			a.Pictures.Drops.Discard(paths)
			return s, err
		}
		return s, nil
	}
	if err := a.deliverPictures(ctx, s, h, text, paths); err != nil {
		a.Pictures.Drops.Discard(paths)
		return s, err
	}
	return s, nil
}

// sendNativePictures hands kept pictures to an owned protocol prompt. A
// refusal before the pipe write proves the model received nothing. An
// accepted message waiting behind a running turn keeps its files until sent.
func (a Actions) sendNativePictures(ctx context.Context, s session.Session, h ports.ProtocolPictureHost,
	text string, paths []string) error {
	err := h.SendProtocolPictures(ctx, s, text, paths, func() error { return checkOperation(ctx) })
	if err == nil {
		return nil
	}
	var large interface{ PicturesTooLarge() bool }
	if errors.As(err, &large) && large.PicturesTooLarge() {
		// No Cause of its own: beforeTheFirstByte then marks it with the bare
		// "nothing typed" cause the HTTP writer still translates.
		return beforeTheFirstByte(Refusal{Code: "pictures_too_large",
			Detail: "These pictures are too large to send together. Send fewer or smaller pictures in one message."})
	}
	var local interface{ BeforeWrite() bool }
	if errors.As(err, &local) && local.BeforeWrite() {
		return beforeTheFirstByte(sendRefusal(s, err))
	}
	return sendRefusal(s, err)
}

// deliverPictures is `Targets.send(_ pieces:to:)`: the pictures go as pastes
// where the assistant takes them, as quoted paths otherwise.
func (a Actions) deliverPictures(ctx context.Context, s session.Session, h ports.TerminalHost,
	text string, paths []string) error {
	asPaths := func(pending []string) string {
		parts := []string{}
		if text != "" {
			parts = append(parts, text)
		}
		for _, p := range pending {
			parts = append(parts, quotedPath(p))
		}
		return strings.Join(parts, " ")
	}
	sendPaths := func() error {
		if err := checkOperation(ctx); err != nil {
			return err
		}
		if err := a.sendToHost(ctx, s, h, asPaths(paths)); err != nil {
			return err
		}
		return nil
	}
	// Paths are one line, typed in the terminal's own turn (D22).
	byPath := func() error {
		release, err := a.turn(ctx, s)
		if err != nil {
			return err
		}
		defer release()
		return sendPaths()
	}
	keys, canKey := h.(ports.KeyHost)
	typer, canType := h.(typist)
	lender := a.Pictures.Pasteboard
	// Both supported assistants accept a clipboard image on Ctrl-V. A shell
	// treats that byte as readline's quoted-insert, so unknown targets use paths.
	// A supported assistant also uses paths when this platform has no pasteboard.
	if s.Assistant != session.AssistantClaude && s.Assistant != session.AssistantCodex || lender == nil || !lender.Available() || !canKey || !canType {
		return byPath()
	}

	release, err := takePasteboard(ctx)
	if err != nil {
		return err
	}
	defer release()
	// Then the terminal's turn, for the whole prompt — words, pastes, Return
	// — because a notice typed between two of its pieces would land inside
	// it. Always in this order, pasteboard then terminal: a send holding a
	// terminal never waits for the pasteboard, so the two cannot wait on
	// each other, and the pasteboard's own queue (1 + 4, then busy) is still
	// the first thing a picture send meets.
	turn, err := a.turn(ctx, s)
	if err != nil {
		return err
	}
	defer turn()
	// Once the pasteboard is ours the prompt is typed to the end, whatever the
	// caller does meanwhile: half a prompt left in somebody's input line is
	// worse than a late answer.
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()
	borrowed, err := lender.Borrow(work)
	if err != nil {
		log.Printf("send: the pasteboard could not be borrowed, sending paths: %v", err)
		return sendPaths()
	}
	defer func() {
		time.Sleep(submitSettle)
		if err := lender.GiveBack(work, borrowed); err != nil {
			log.Printf("send: the pasteboard was not given back: %v", err)
		}
	}()

	typed := false
	if text != "" {
		if err := checkOperation(work); err != nil {
			return err
		}
		if err := typer.Type(work, s, text); err != nil {
			return Refusal{RawDetail: true, Code: "send_failed", Detail: err.Error()}
		}
		typed = true
	}
	asPath := 0
	for _, p := range paths {
		if err := checkOperation(work); err != nil {
			return err
		}
		if err := lender.Offer(work, borrowed, p); err != nil {
			// Its bytes would not load. The path still works and is only plainer.
			asPath++
			words := quotedPath(p)
			if typed {
				words = " " + words
			}
			if err := checkOperation(work); err != nil {
				return err
			}
			if err := typer.Type(work, s, words); err != nil {
				return Refusal{RawDetail: true, Code: "send_failed", Detail: err.Error()}
			}
			typed = true
			continue
		}
		if err := checkOperation(work); err != nil {
			return err
		}
		if err := keys.Keystroke(work, s, keyPaste); err != nil {
			return Refusal{RawDetail: true, Code: "send_failed", Detail: err.Error()}
		}
		typed = true
		time.Sleep(pictureSettle)
	}
	if err := checkOperation(work); err != nil {
		return err
	}
	if err := keys.Keystroke(work, s, keyReturn); err != nil {
		return Refusal{RawDetail: true, Code: "send_failed", Detail: err.Error()}
	}
	if asPath > 0 {
		log.Printf("send: %d image(s) went as paths", asPath)
	}
	return nil
}

// takePasteboard waits for the pasteboard, a little. The refusal says nothing
// was typed, which is true: nothing is, until the pasteboard is held.
func takePasteboard(ctx context.Context) (func(), error) {
	if pasteboardWaiting.Add(1) > pasteboardQueue {
		pasteboardWaiting.Add(-1)
		return nil, Refusal{Code: "busy", Detail: fmt.Sprintf(
			"This machine already has %d picture sends in hand. Try again after they drain.", pasteboardQueue)}
	}
	defer pasteboardWaiting.Add(-1)
	select {
	case pasteboardSlot <- struct{}{}:
		return func() { <-pasteboardSlot }, nil
	case <-ctx.Done():
		return nil, Refusal{Code: "busy",
			Detail: "the pasteboard was still lent to another send; nothing was typed"}
	}
}

// quotedPath is `Drop.quoted`: quoted only when it has to be, because the
// prompt is something a person is about to read.
func quotedPath(path string) string {
	safe := true
	for _, r := range path {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+=@~", r)) {
			safe = false
			break
		}
	}
	if safe {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

// Interrupt stops the current turn without closing the session.
func (a Actions) Interrupt(ctx context.Context, id string) (session.Session, error) {
	ctx = ports.Asked(ctx)
	s, err := a.Find(ctx, id)
	if err != nil {
		return session.Session{}, err
	}
	if s.Backend == session.BackendClaudeRemote {
		controls, ok := a.RemoteControl.(ports.ClaudeRemoteControls)
		person, _ := ctx.Value(remoteControlUserKey{}).(bool)
		if !ok || !person {
			return s, beforeTheFirstByte(Refusal{Code: "backend_unsupported", Detail: "Remote Control interruption requires a person's request"})
		}
		release, err := a.turn(ctx, s)
		if err != nil {
			return s, err
		}
		defer release()
		if err := controls.InterruptRemote(ctx, s, func() error { return checkOperation(ctx) }); err != nil {
			return s, Refusal{Code: "interrupt_failed", RawDetail: true, Detail: err.Error(), Cause: err}
		}
		return s, nil
	}
	h, err := a.host(ctx, s)
	if err != nil {
		return session.Session{}, err
	}
	release, err := a.turn(ctx, s)
	if err != nil {
		return s, err
	}
	defer release()
	if s.Assistant == session.AssistantAntigravity {
		if err := a.interruptAntigravity(ctx, s, h); err != nil {
			return s, err
		}
	} else if err := h.Interrupt(ctx, s); err != nil {
		return s, Refusal{RawDetail: true, Code: "interrupt_failed", Detail: err.Error()}
	}
	a.record(ctx, "session.interrupted", s.ID, nil)
	return s, nil
}

// Close takes the session away, once nothing is owed.
//
// The precondition is the same projection the fleet list draws, asked of the
// same function, so a row that reads `safe` closes and a row that reads
// `blocked` refuses with the very reasons it was showing. `force` exists
// because a person may choose to close despite unfinished or unreadable work.
// The transport pins that decision to a fresh terminal inventory and version.
func (a Actions) Close(ctx context.Context, id string, force bool) (session.Session, error) {
	return a.ClosePinned(ctx, id, force, 0, time.Time{})
}

// ClosePinned ends a process-only row only while its PID and kernel start
// still match the closeability version the person confirmed.
func (a Actions) ClosePinned(ctx context.Context, id string, force bool, pid int, started time.Time) (session.Session, error) {
	return a.close(ctx, id, force, pid, started, nil)
}

// CloseAudited pins the close to the Session whose current conversation and
// execution were checked by the delegating authority.
func (a Actions) CloseAudited(ctx context.Context, audited session.Session) (session.Session, error) {
	return a.close(ctx, audited.ID, false, 0, time.Time{}, &audited)
}

func (a Actions) close(ctx context.Context, id string, force bool, pid int, started time.Time, audited *session.Session) (session.Session, error) {
	s, err := a.Find(ctx, id)
	if err != nil {
		return session.Session{}, err
	}
	if pid != 0 {
		if session.SourceForID(id) != "ps" || started.IsZero() || s.PID != pid ||
			!ownrecords.ProcessStart(pid).Equal(started) {
			return s, Refusal{Code: "close_not_proven", Detail: "the process changed since this close was confirmed"}
		}
		s.ExpectedStart = started
	}
	if audited != nil {
		if s.Backend != audited.Backend || s.Assistant != audited.Assistant || s.PID != audited.PID ||
			s.ConversationID != audited.ConversationID || (!audited.ExpectedStart.IsZero() &&
			!ownrecords.ProcessStart(s.PID).Equal(audited.ExpectedStart)) {
			return s, Refusal{Code: "close_not_proven", Detail: "The Session changed since it was read. Read its closeability again before closing."}
		}
		s.ExpectedStart = audited.ExpectedStart
	}
	owed, owedErr := a.owed(ctx)
	c := task.Closeability(s.ID, owed, owedErr)
	switch c.State {
	case task.CloseUnknown:
		if !force {
			return s, Refusal{
				Code:   "closeability_unknown",
				Detail: "what this session owes could not be read, and an unreadable list is not an empty one",
			}
		}
	case task.CloseBlocked:
		if !force {
			return s, Refusal{
				Code:      "close_blocked",
				RawDetail: true,
				Detail:    fmt.Sprintf("still owed: %s", summarise(c.Reasons)),
				Reasons:   c.Reasons,
			}
		}
	}
	closeIt, err := a.closer(ctx, s)
	if err != nil {
		return session.Session{}, err
	}
	// Hold the terminal write lane before any release so a delegated close's
	// last authorization check runs before it can change the Session's work.
	release, err := a.turn(ctx, s)
	if err != nil {
		return s, err
	}
	defer release()
	// Released before the close and not after: an item left assigned to a
	// Session that is gone waits for nobody, and a release that failed must
	// leave the Session open for the person to try again.
	if force && a.ReleaseUnstarted != nil {
		if err := a.ReleaseUnstarted(ctx, s); err != nil {
			return s, Refusal{Code: CloseReleaseFailed,
				Detail: "the session could not be taken off its unstarted Board items, so it was not closed",
				Cause:  err}
		}
	}
	if a.ReleaseAwaitingDeploy != nil {
		if err := a.ReleaseAwaitingDeploy(ctx, s); err != nil {
			return s, Refusal{Code: CloseReleaseFailed,
				Detail: "the session could not be taken off the Board items waiting on the person to deploy, so it was not closed",
				Cause:  err}
		}
	}
	if err := closeIt(ctx, s); err != nil {
		return s, closeRefusal(err)
	}
	// The terminal backend just answered the existence question positively:
	// the tab or pane is gone. Do not let a last-good display reading, or a
	// scan that began before this close, put it back while the next terminal
	// enumeration is on its way.
	if a.Reading != nil {
		a.Reading.Forget(s)
	}
	a.Restore.Closed(ctx, s)
	if a.StopHeavyCallbacks != nil {
		a.StopHeavyCallbacks(ctx, s)
	}
	a.record(ctx, "session.closed", s.ID, map[string]any{"forced": force, "owed": len(c.Reasons)})
	return s, nil
}

// closer is what takes this session away.
//
// **A row only the process table saw is not a terminal backend's to close.**
// Its id is its tty (session.SourceForID), and it carries the iTerm2 backend
// only because that is the process scan's default; iTerm2 has no session by
// that id. Asking iTerm2 answered "that session is gone" about an assistant
// that was plainly still running — a claude in a tmux server started on a
// socket of its own was closed from the phone twice, got close_nothing_there
// both times, and stayed on the list. The process is what there is, so the
// process is what is asked to leave.
func (a Actions) closer(ctx context.Context, s session.Session) (func(context.Context, session.Session) error, error) {
	if s.Backend == session.BackendClaudeRemote {
		controls, ok := a.RemoteControl.(ports.ClaudeRemoteControls)
		person, _ := ctx.Value(remoteControlUserKey{}).(bool)
		if !ok || !person {
			return nil, beforeTheFirstByte(Refusal{Code: "backend_unsupported", Detail: "Remote Control closing requires a person's request"})
		}
		return func(ctx context.Context, s session.Session) error {
			return controls.CloseRemote(ctx, s, func() error { return checkOperation(ctx) })
		}, nil
	}
	if session.SourceForID(s.ID) == "ps" {
		if a.Processes == nil {
			return nil, Refusal{
				Code:      "backend_unsupported",
				RawDetail: true,
				Detail:    "this session is only a process on " + s.TTY + ", and nothing on this machine can end one",
			}
		}
		return a.Processes.CloseProcess, nil
	}
	h, err := a.host(ctx, s)
	if err != nil {
		return nil, err
	}
	// A close was asked for: it is not the list's poll, and a terminal whose
	// polling is switched off still carries it out (ports.Asked).
	return func(ctx context.Context, s session.Session) error { return h.Close(ports.Asked(ctx), s) }, nil
}

// closeRefusal names which rung of the close stopped it.
//
// **One `close_failed` for every way a close can end is a refusal nobody can
// act on.** The four things a person can do about a close that did not happen
// are different things — wait for the assistant to finish, look at what else
// is running in that terminal, answer the question iTerm2 put on the screen,
// or simply look because nothing here can say — and a code that does not
// distinguish them sends every one of them to the terminal to find out which.
//
// Each of these is a terminal refusal given *before* the terminal was taken
// away, and every one of them leaves the session exactly as it was.
func closeRefusal(err error) error {
	var (
		busy        interface{ BusyBeforeWrite() bool }
		unreadable  terminal.Unreadable
		occupied    terminal.Occupied
		quitRefused terminal.QuitRefused
		running     terminal.StillRunning
		unconfirmed terminal.Unconfirmed
		unsent      terminal.Unsent
		failure     terminal.Failure
	)
	switch {
	case errors.As(err, &busy) && busy.BusyBeforeWrite():
		return Refusal{RawDetail: true, Code: "busy", Detail: err.Error(), Cause: err}
	case errors.As(err, &unreadable):
		return Refusal{Code: "close_unreadable", Detail: unreadable.Why, Cause: err}
	case errors.As(err, &occupied):
		return Refusal{Code: "close_occupied", Detail: occupied.Why, Cause: err}
	case errors.As(err, &quitRefused):
		return Refusal{Code: "close_quit_refused", Detail: quitRefused.Why, Cause: err}
	case errors.As(err, &running):
		return Refusal{Code: "close_assistant_running", Detail: running.Why, Cause: err}
	case errors.As(err, &unconfirmed):
		// The terminal was asked and did not answer, and a look afterwards
		// could not settle it either way. Neither done nor failed: an iTerm2
		// close that ran out of time has been seen to land later, when
		// somebody answered the sheet it was waiting behind — and when that
		// is what happened, the refusal says so, because a person can end it
		// by walking to the machine.
		if unconfirmed.Attention {
			return Refusal{Code: "close_needs_a_person", Detail: unconfirmed.Why, Cause: err}
		}
		return Refusal{Code: "close_unconfirmed", Detail: unconfirmed.Why, Cause: err}
	case errors.As(err, &unsent):
		// Nothing was there to close. The reading the caller acted on is one
		// moment behind the machine, which is not an error on anybody's part.
		return Refusal{Code: "close_nothing_there", Detail: unsent.Why, Cause: err}
	case errors.As(err, &failure) && failure.Attention:
		// Something on the Mac's screen is waiting for a person — a close
		// confirmation, a refused automation permission — and until they
		// answer it, nothing else can happen to that terminal.
		return Refusal{Code: "close_needs_a_person", Detail: failure.Message, Cause: err}
	}
	return Refusal{RawDetail: true, Code: "close_failed", Detail: err.Error(), Cause: err}
}

var errOwedUnwired = errors.New("this daemon has no reader for what sessions owe")

func (a Actions) owed(ctx context.Context) ([]task.Obligation, error) {
	if a.Owed == nil {
		return nil, errOwedUnwired
	}
	return a.Owed(ctx)
}

// summarise names what is in the way, rather than counting it.
//
// A count sends a person looking; a list is the answer. The reasons travel on
// the refusal too, so this is the sentence, not the data.
func summarise(reasons []task.CloseReason) string {
	kinds := make([]string, 0, len(reasons))
	seen := map[task.Kind]bool{}
	for _, r := range reasons {
		if seen[r.Kind] {
			continue
		}
		seen[r.Kind] = true
		kinds = append(kinds, string(r.Kind))
	}
	return strings.Join(kinds, ", ")
}

// record writes what happened. A failure to record is logged by the store and
// does not undo the action: the bytes are already typed, and pretending
// otherwise would make the record less true, not more.
func (a Actions) record(ctx context.Context, kind, subject string, payload map[string]any) {
	if a.Store == nil {
		return
	}
	var raw json.RawMessage
	if payload != nil {
		raw, _ = json.Marshal(payload)
	}
	_ = a.Store.Append(ctx, store.Event{Kind: kind, Subject: subject, Payload: raw})
}

// PendingTodoOwner pins an unrecorded Session to the kernel process, never
// merely to a reusable terminal id. Missing process evidence cannot bind work.
func PendingTodoOwner(s session.Session) string {
	return TodoProcessOwner(s, ownrecords.ProcessStart(s.PID))
}

func TodoProcessOwner(s session.Session, started time.Time) string {
	if !s.IsAssistant() || s.PID <= 0 || started.IsZero() || s.ID == "" {
		return ""
	}
	return fmt.Sprintf("pending:%s:%s:%s:%d:%d", s.Assistant, s.Backend, s.ID, s.PID, started.Unix())
}

func (a Actions) checkTodoProcess(s session.Session) error {
	if a.PendingTodoOwner != "" && PendingTodoOwner(s) != a.PendingTodoOwner {
		return beforeTheFirstByte(Refusal{Code: "session_unavailable", Detail: "The Session is unavailable or has no conversation id."})
	}
	return nil
}
