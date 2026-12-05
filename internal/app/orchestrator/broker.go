package orchestrator

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/squadfiles"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// Broker is the loop: dispatch, spawn, brief, watch, collect, notify,
// acknowledge, land.
//
// Its dependencies are all ports or adapters that this package does not own,
// because the one thing a broker must not become is the place every other
// concern is reachable from. The Swift app's Orchestrator is 10,745 lines for
// exactly that reason.
type Broker struct {
	Store *store.Store
	// Resources owns only newly allocated disposable directories. Legacy paths are never adopted.
	Resources               *taskresources.Service
	ResourceServiceRequired bool
	// AsyncResourceAdmission keeps disk preparation outside short lease requests.
	AsyncResourceAdmission bool
	resourcePreparation    resourcePreparationState
	managedCleanup         managedResourceCleanup
	// AssistantAuthority is opt-in. Without a source-owned verifier and result
	// sink, the typed Bot door is closed; ordinary Session doors are unchanged.
	AssistantAuthority     *AssistantAuthority
	AssistantWorkChanged   func(context.Context, AssistantWorkSnapshot) error
	AssistantWorkCompleted func(context.Context, AssistantWorkSnapshot) error
	// AssistantWorkCloseBlocked publishes a typed refusal to the dispatching Bot.
	AssistantWorkCloseBlocked func(context.Context, WorkCloseBlocked) error
	// AssistantRootDelivered tells the Bot that opened a Root that the
	// Root reported delivery (handoffs.go). Nil queues no notice.
	DiscoveryHandoff       func(context.Context, work.DiscoveryHandoff) (string, error)
	AssistantRootDelivered func(context.Context, AssistantRootDelivery) error
	AssistantRootReminded  func(context.Context, RootReminder, RootBotOwner) error
	AssistantWorkReminded  func(context.Context, WorkerReminder, AssistantOwner) error
	// WorkSessionTail returns a scrubbed, bounded tail of a live work Session's
	// recent assistant output for Bot status inspection and unreported-work
	// reminders. Nil when the host does not read transcripts.
	WorkSessionTail func(session.Session) string
	// LegacyRootOpener proves the original turn for old peer Roots projected
	// into their private worker's main chat.
	LegacyRootOpener func(context.Context, RootBotOwner) (pa.Turn, error)
	// IsPeerOriginTurn checks durable turn provenance for pre-fix main-chat
	// peer dispatches whose AssistantOwner predated the PeerOrigin flag.
	IsPeerOriginTurn func(context.Context, pa.BotKey, string) bool
	// AssistantRootClosed tells the Bot that opened a Root when the Root closes
	// without a delivery report so its work link stops counting as running.
	AssistantRootClosed func(context.Context, AssistantRootClosure) error
	// BotAgent names the Bot whose own agent is running a turn under a
	// conversation id that no terminal proves. Nil admits no Bot caller.
	BotAgent func(ctx context.Context, conversationID string) (BotCaller, bool)
	// CallbackDaemonEnv returns the accepting daemon's fixed installation
	// target environment (state dir, install root, XDG dirs, port/host) so
	// handed-off commands such as dev install target this same installation.
	CallbackDaemonEnv func() map[string]string
	// CloseBotRoot closes the Session of a Root a Bot opened, through the
	// same closeability audit an Epic owner's close passes, never forced.
	// A refusal is a *BotRootCloseRefusal. Nil: a Bot cannot close a Root.
	CloseBotRoot func(context.Context, RootAssignment) error
	// CancelBotRoot stops the Session of a running Root a Bot opened and
	// records its cancellation closure on that exact Root Assignment.
	CancelBotRoot func(context.Context, RootAssignment, string) error
	// CloseBotChild closes the Session of a settled Bot child after Git
	// proves the worktree is clean and landed (or has nothing to land),
	// through the same closeability audit as CloseBotRoot, never forced.
	CloseBotChild func(context.Context, Record) error
	// Serializes Bot child capacity and claims checks through durable creation.
	assistantMu sync.Mutex
	// AssistantRootChanged refreshes a Bot's work link after the opening attempt.
	AssistantRootChanged func(context.Context, string) error
	// SquadActorRequired makes agent dispatch prove the bound launch and root
	// conversation. Production enables it; isolated broker tests can exercise
	// legacy protocol behavior without a squad catalog.
	SquadActorRequired       bool
	SquadAutoAssignable      func(context.Context, string, string) (bool, error)
	SquadAutoDispatchEnabled func(context.Context) (bool, error)
	ResolveSquadSnapshot     func(context.Context, string, string) (json.RawMessage, error)
	Tasks                    taskdir.Root
	Git                      *git.Git
	// AssistantQuotas reads the account-level evidence used when this dispatch
	// chose an assistant. The result is copied into the task record: a later
	// reader must be able to answer what the broker knew then, rather than
	// re-reading accounts that have since moved. A read failure warns and is
	// recorded; it never refuses the dispatch.
	AssistantQuotas func(now time.Time) ([]AssistantQuotaSnapshot, error)

	// Live is a current reading of the machine's sessions. The broker asks for
	// it rather than holding one, because every question it uses it for —
	// which terminal is this conversation, is the root still there — is about
	// now and is wrong if it is a second old.
	Live func(ctx context.Context) []session.Session
	// MessageSourceLabel reuses a published Session title when one is available.
	MessageSourceLabel func(session.Session) string
	// Reading is the same reading with its completeness attached, for the
	// beat: one per pass, shared by every task the pass looks at, because a
	// verdict about a child's executor may be drawn only from a reading that
	// says it saw everything (observe.go). Nil falls back to Live, read as
	// complete only when it is not empty.
	Reading func(ctx context.Context) session.Inventory
	// WithAbsentOwnedRoot pins absence across a Root closure's ledger write
	// when its executor belongs to a loaded ACP host.
	WithAbsentOwnedRoot func(context.Context, session.Assistant, string, func() error) error
	// Fault is a failure-injection seam, called at the top of every pass with
	// the pass's number. Nil in production; set only from
	// CLAWDLINE_NEXT_BEAT_FAULT, so the alarms this broker raises about its own
	// beat can be shown to fire on the real daemon and not only in a test.
	Fault func(pass int64)
	// Type types one line into a terminal and submits it.
	Type          func(ctx context.Context, terminalID, text string) error
	TypeBoundWork func(ctx context.Context, target session.Session, text string, before func(context.Context, session.Session) error) error
	// MatchRootWorkProcess binds a terminal-backed Root to its recorded launch.
	MatchRootWorkProcess func(RootAssignment, session.Session) bool
	// SubmitHeld presses Enter, and nothing else, on words a send typed that
	// are still in a terminal's input line, after checking inside that
	// terminal's lane that its composer holds them (Actions.SubmitTyped).
	// typed is the end of those words. Nil: a held briefing is not pressed,
	// and is reported when its limit passes (stall.go).
	SubmitHeld func(ctx context.Context, terminalID, typed string) error
	// TypePrepared is Type with a step of the broker's own run first, inside
	// the same turn of that terminal's lane (stash.go). An error from prepare
	// means nothing was typed. Nil leaves a Claude Code root's composer text
	// held as a draft, as it was before stash.go.
	TypePrepared func(ctx context.Context, terminalID, text string, prepare Prepare) error
	// StashRebound reports whether the person has bound ctrl+s or chat:stash
	// to something of their own in Claude Code, which is the one way the
	// stash's keystroke would not mean what stash.go measured. Nil is no.
	StashRebound func() bool
	// Choosing reports whether a terminal is showing a menu. Typing into one
	// answers the menu instead of delivering the message, so both the message
	// route and the notice pump ask first.
	Choosing func(ctx context.Context, terminalID string) bool
	// Screen is what a terminal currently shows. The briefing path needs it
	// because a new child's first screen may be a dialog, and a caret is not a
	// composer — see composer.go for what that cost once.
	Screen func(ctx context.Context, terminalID string) (string, bool)
	// NoticeRead is whether a root session's own record shows a completion
	// notice handed to its model (notice.go, noticeInConversation). An error
	// is "could not check", and the notice is delivered again as it was
	// before this existed. Nil on a daemon that reads no records.
	NoticeRead func(ctx context.Context, root session.Session, noticeID string) (bool, error)
	// Launcher opens the child's tab.
	Launcher ports.Launcher
	// OwnedChildAvailable reads fresh configured Host availability. Open configures
	// one owned protocol row without sending input; Close stops and joins only
	// the exact owned/native/CWD binding, idempotently when already stopped.
	OwnedChildAvailable    func(context.Context) bool
	OwnedProviderAvailable func(context.Context, string) bool
	OpenOwnedSessionFor    func(ctx context.Context, cwd, name, model, persona string, addDirs []string, assistant string) (session.Session, error)
	OpenOwnedChild         func(context.Context, Record, string, string, squadfiles.Files, workflowlaunch.Prepared) (OwnedChild, error)
	OpenOwnedSession       func(ctx context.Context, cwd, name, model, persona string, addDirs []string) (session.Session, error)
	CloseOwnedChild        func(context.Context, string, string, string) error
	// TrustClaudeProject records a project folder as one Claude Code may work
	// in, before a session the person asked for is opened there, so its first
	// screen is a composer and not the workspace-trust dialog nothing may
	// answer (openSession). Nil records nothing, which only a test wants.
	TrustClaudeProject func(dir string) error
	// Memory is the shared memory a session launched in dir is given
	// (memory.Store.LaunchText): "" for a Project with none, and "" launches
	// exactly as before it existed. Nil gives none, which only a test wants.
	Memory                     func(dir string) string
	IntegrationInstructions    func(context.Context, string) (string, error)
	PrepareWorkflow            func(context.Context, string, string, string) (workflowlaunch.Prepared, error)
	PrepareWorkflowForAudience func(context.Context, string, string, string, projects.LaunchAudience) (workflowlaunch.Prepared, error)
	// RootAssignmentSettled is told when a Feature Root left at a dialog
	// (root_dialog.go) was briefed after all, or failed while it waited, so
	// whoever asked for it — a Board item's new Session — can settle its own
	// side. Nil tells nobody.
	RootAssignmentSettled func(ctx context.Context, a RootAssignment)
	// ArchiveConversation archives one assistant conversation in that
	// assistant's own list (conversation_archive.go). Nil archives nothing,
	// and an archive owed is recorded as failed.
	ArchiveConversation func(ctx context.Context, assistant, conversation string) error
	// RecordPlanReview handles the durable effect owed by a successful
	// plan_review child on an item. It must be idempotent: recovery may run it
	// again after the document was written but before the effect was settled.
	RecordPlanReview func(ctx context.Context, taskID string) error
	// ClaudeSetsLanguage is whether the person's own Claude Code settings
	// already name a response language. When they do not, a Claude session this
	// broker opens is given DisplayLanguage. Nil gives none, which only a test
	// wants. Codex uses DisplayLanguage for its Board-item instruction instead.
	ClaudeSetsLanguage func() bool
	// TerminalCapabilities is what this machine's terminals can do —
	// read_screen and send_keys — asked before a dispatch is admitted
	// (capability.go). Nil answers unknown, which refuses nothing.
	TerminalCapabilities func(ctx context.Context) ports.Capabilities
	// Executable is this daemon's own binary, which a child runs as
	// `clawdline task finish` to publish its result (brief.go, D16). Empty
	// asks the operating system.
	Executable string
	// Lanes is the machine's terminal lanes (lane, D22) — the same set the
	// daemon's Type goes through. A dispatch takes its admission here before
	// it writes anything, so a machine that is full answers 429 rather than
	// recording a task it cannot open a tab for. Nil admits everything, which
	// only a test wants.
	Lanes *lane.Lanes
	// Terminal is the machine's `terminal` setting.
	Terminal func() projects.TerminalChoice
	// Policy is this machine's dispatch policy — the base file and the person's
	// local one, read at every dispatch. A child briefing carries the local
	// one whole and names where the base is (childPolicy, policy.go);
	// ComposePolicy measures the two together for /v1/diagnostics.
	Policy func() (base, local string)
	// Port is this daemon's own port, for the curl recipes in a briefing.
	Port int
	// Dir is the daemon's state root; isolated checkouts live under it.
	Dir string
	// Language picks the one line the child says out loud.
	Language string
	// MaxChildren is the per-root ceiling; the machine's is four times it.
	MaxChildren int
	// ProcessStart is when a process started, asked of the kernel, or zero
	// when it could not be read. A lease names its holder's process by pid and
	// start time, so a later process given the same pid is not taken for the
	// one that asked (leases.go). Nil leaves the start unchecked.
	ProcessStart func(pid int) time.Time
	// Push sends one notification to every device that asked for them, and
	// reports how many took it. terminal, when it names a session this
	// machine is watching, is where tapping it lands. A daemon with no push
	// leaves this nil, and /notify answers `not_subscribed` — the truth.
	Push func(ctx context.Context, title, body, terminal, tag string) (sent, failed int, err error)
	// NotifyEnabled is the person's `orchestrator_agent_notify` setting. Off,
	// both agent notification routes answer 409 agent_notify_disabled before
	// judging anything else. Nil is on, the setting's default.
	NotifyEnabled func() bool
	// BotPermission reads one Bot permission or question as it stands now, so a
	// push owed for a question that closed meanwhile is dropped.
	BotPermission func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error)
	// BotPresence holds a decision push while a console reports its chat on
	// screen. Nil never holds.
	BotPresence *BotPresence
	// PushEnabled reads a named event preference at the moment its outbox effect runs.
	// Nil preserves the default behavior of brokers without a settings file.
	PushEnabled func(key string) bool
	// WorkUnitEdge is told a task's admission (edge "start") and its end
	// (edge "end", with its terminal state) after each has committed, so the
	// token ledger can take a cursor (docs/token-ledger.md "One unit of
	// work"). It must return at once; nil tells nobody.
	WorkUnitEdge func(taskID, edge, outcome string, at time.Time)
	// TaskListChanged is told, after a task row has been written, that this
	// machine's task list is no longer what a reader last read. It must return
	// at once; nil tells nobody.
	//
	// It exists so that nobody has to poll for the answer. The Cloud publisher
	// carries the task list on its machine descriptor and used to read
	// `GET /v1/orchestrator/tasks` on every five-second pass to find out
	// whether it had moved: measured on the running daemon on 2026-10-10, 288
	// of those reads in 1,426 seconds, one every 4.95 s, every one of them on
	// a machine where no task had changed at all. This is the signal it waits
	// for instead (internal/transport/cloud tasklist.go).
	//
	// It is told about a write, not about a change a reader would notice: a
	// note appended to a task moves no field the Cloud projection carries. One
	// read too many costs a route call; a change nobody was told about is a
	// chip that stays on the wrong row, so the cheap error is the one made
	// here.
	TaskListChanged func()
	// pushed is a test's signal that a dead letter's push, which runs off the
	// beat's pass, has finished. Nil in production.
	pushed func()
	// LeaseLine and OpenWaits are the two coordination ceilings as the
	// capacity register resolved them (`leases.queue`, `waits.open`): an
	// override may only lower them. Zero is the registered default.
	LeaseLine int
	OpenWaits int
	// ChildLinger is the `orchestrator_child_linger` setting: how long a
	// finished child's tab stays open before this broker closes it (#26).
	// Negative leaves it open for good — the session becomes a root of its
	// own. Nil is the Swift app's default, three minutes (linger.go).
	ChildLinger func() time.Duration
	// AutoCompactWindow is the `claude_auto_compact_window` setting, read at
	// every launch so a change restarts nothing: the window a Claude session
	// this broker opens is started with, 0 for none (compact.go). Nil is the
	// setting's default, none.
	AutoCompactWindow func() int64
	// DefaultModel is the machine model for a child, Root or handoff that named none; nil: provider default.
	DefaultModel           func(assistant string) string
	DefaultReasoningEffort func(assistant string) string
	ModelAdmission         // child_admission.go
	// ReclaimAuto lets the beat start a reclamation sweep every six hours
	// (reclaim.go); ReclaimGrace is how long after a task ends its checkout
	// and directory are left alone — zero is the default of twenty-four
	// hours, negative is none (for a disposable daemon's walk only).
	ReclaimAuto  bool
	ReclaimGrace time.Duration
	// ProcessCWDs is every process's working directory, as the kernel
	// answers it — the sweep's proof that nobody is working inside a
	// checkout it is about to remove. Nil asks `lsof` (reclaim.go).
	ProcessCWDs func(ctx context.Context) ([]string, error)
	// ProcessUses observes open descriptors, executable mappings and working
	// directories under one exact resource boundary. Nil uses the platform
	// adapter; an incomplete reading must return unknown, never absent.
	ProcessUses func(ctx context.Context, path string) string
	// removeTaskScratch is a failure-injection seam for a recorded removal
	// intent. Production always uses removeOwned.
	removeTaskScratch func(root, path, name string) error
	// Clock is injectable so a test does not wait out a real deadline.
	Clock func() time.Time
	// ScreenReadEvery is the pause between two readings of a tab's screen
	// while a briefing or a handoff waits for its prompt. Zero is
	// DefaultScreenReadEvery; a test that steps Clock past the deadline sets
	// it short, since the pause is real time and Clock is not.
	ScreenReadEvery time.Duration
	// NewID makes a task id when a caller does not.
	NewID func() string

	// dispatches is the rate-limit window: a machine-wide count of accepted
	// dispatches, in memory only. It is deliberately not durable — the limit
	// exists to stop a runaway loop in this process, and a restart is already
	// the strongest evidence that the loop stopped.
	mu         sync.Mutex
	dispatches []time.Time
	// gateMu serializes one daemon's filesystem admissions so two uploads
	// cannot both count the same last artifact slot. Durability and respawn
	// concurrency are enforced separately on disk and in SQLite.
	gateMu sync.Mutex
	// snapshot is every task head this broker has read with its decoded
	// record, so a list that is asked for every two seconds reads only the
	// rows that changed since it last looked (G33, ledger.go).
	snapshot ledgerSnapshot
	// EffectFault is a failure-injection seam, called with the name of each
	// point an effect passes — "committed" is after the intent is durable and
	// before the effect is attempted. Nil in production; set only from
	// CLAWDLINE_NEXT_OUTBOX_FAULT, so "the process died after the commit and
	// before the effect" can be made to happen on the real daemon.
	EffectFault func(point string, e store.Effect)
	// GateFault is the failure-injection seam between durable checker bytes
	// and their response/settlement. Production leaves it nil.
	GateFault func(point string) error
	// callbacks is every callback command this process started and has not
	// yet seen exit (callback.go). In memory only: after a restart the
	// evidence in each callback's task directory takes its place.
	callbacks callbackRuns

	// beat is the loop's account of itself (observe.go). In memory only: it
	// describes this process, and a restart is a new beat.
	beat beatState
	// observed is what the beat last saw of each child's executor, and
	// deferred is when a notice whose root was showing a menu may be tried
	// again. Both are observations — recomputed by the next reading, useless
	// after a restart — and so neither is ever written (observe.go).
	observed observations
	// stalls is since when each briefed, unsigned child has read idle — in
	// memory, like observed, and forgotten by a restart (stall.go).
	stalls stallWatch
	// heldBriefs is since when each held briefing has read held, and when
	// this process first passed — in memory, forgotten by a restart (stall.go).
	heldBriefs heldWatch
	// progress carries each accepted note to whoever is streaming.
	progress progressBus
	// reclaim is the sweep's own memory, and lingerStarted when this process
	// began closing tabs — the moment a deadline that passed while no broker
	// ran is measured from (reclaim.go, linger.go).
	reclaim       reclaimState
	handoffSweep  handoffSweepState
	lingerStarted time.Time
	// landingDetect is where the landing detector's last look stopped and what it
	// has already logged (landing_detect.go). In memory only.
	landingDetect landingDetectState
	// lingers is what the beat has seen of each lingering tab since its task
	// ended, and when an iTerm2 close may next be tried (linger.go). Both are
	// observations, kept in memory only.
	lingers lingerMemory
	// todosOwed is a start's reconcile of the to-do list (todos.go), owed
	// from Run until one succeeds. In memory: a restart is exactly when it is
	// owed again. A pass run by hand owes none, so its cost stays the live
	// tasks' (G33).
	todosOwed atomic.Bool

	// effectsMu guards held, which is the effect ids something in this
	// process is running right now (effects.go). It is in memory on purpose:
	// the question it answers — "is anybody here still attending to this row"
	// — is about this process and has no answer after a restart, where the
	// durable owner name answers it instead. It has a lock of its own because
	// it is taken around every effect and mu is taken around dispatch.
	effectsMu sync.Mutex
	held      map[int64]bool
	deferred  map[int64]time.Time
}

// taskListChanged tells whoever is watching that a task row was written. It
// is called after the commit, never from inside the write transaction: the
// watcher reads the list back, and a read of the table from inside its own
// write would be the deadlock this broker's transaction rules exist to
// prevent.
func (b *Broker) taskListChanged() {
	if b.TaskListChanged != nil {
		b.TaskListChanged()
	}
}

// hold and release are this process's claim on an effect row: taken before
// the row is attempted and given up after its outcome is recorded, so the
// beat can tell a row somebody is running from one a departed request left
// behind. holding answers whether it is claimed now.
func (b *Broker) hold(id int64) bool {
	b.effectsMu.Lock()
	defer b.effectsMu.Unlock()
	if b.held[id] {
		return false
	}
	if b.held == nil {
		b.held = map[int64]bool{}
	}
	b.held[id] = true
	return true
}

func (b *Broker) release(id int64) {
	b.effectsMu.Lock()
	defer b.effectsMu.Unlock()
	delete(b.held, id)
}

func (b *Broker) holding(id int64) bool {
	b.effectsMu.Lock()
	defer b.effectsMu.Unlock()
	return b.held[id]
}

const (
	// rateWindow and rateLimit are the Swift app's: twenty accepted dispatches
	// in ten minutes, machine-wide.
	rateWindow = 10 * time.Minute
	// readyLimit is how long a child has to reach a prompt. Past it, with no
	// authenticated progress note, the tab is recorded as never having started.
	readyLimit = 240 * time.Second
	// progressKept is how many notes a task carries.
	progressKept = 5
	// notifyTaskLimit and notifyHourLimit are the two caps on agent pushes.
	notifyTaskLimit  = 5
	notifyHourLimit  = 30
	notifyGrace      = 60 * time.Second
	summaryLimit     = 2000
	progressLimit    = 300
	notifyTitleLimit = 80
	notifyBodyLimit  = 500
)

func (b *Broker) now() time.Time {
	if b.Clock != nil {
		return b.Clock()
	}
	return time.Now()
}

// DefaultScreenReadEvery is how often a waiting briefing reads the tab again.
const DefaultScreenReadEvery = 2 * time.Second

func (b *Broker) screenReadEvery() time.Duration {
	if b.ScreenReadEvery > 0 {
		return b.ScreenReadEvery
	}
	return DefaultScreenReadEvery
}

func (b *Broker) maxChildren() int {
	if b.MaxChildren > 0 {
		return b.MaxChildren
	}
	return 5
}

func (b *Broker) machineChildren() int { return b.maxChildren() * 4 }

// NewSecret mints a task secret. The broker mints one only when a caller did
// not bring its own; the protocol lets the caller choose, so that the plaintext
// need never travel back over HTTP.
func NewSecret() string {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// HashSecret is how a secret is stored and compared: lowercase hex SHA-256.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// SecretMatches is a constant-time comparison of the two hex digests. Comparing
// the secrets themselves would leak their length through the compare, and
// comparing digests with `==` would leak the digest through timing.
func SecretMatches(storedHash, presented string) bool {
	if storedHash == "" || presented == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(storedHash, localCredentialPrefix)), []byte(HashSecret(presented))) == 1
}

// Stored alongside the digest so a missing task directory never turns a
// local-credential task back into a legacy bearer-only task.
const localCredentialPrefix = "file-v1:"

func (b *Broker) checkLocalCredential(id, hash string) error {
	digest, local := strings.CutPrefix(hash, localCredentialPrefix)
	if !local {
		return nil
	}
	_, err := taskdir.ReadCredential(b.Tasks.Path(id), id, digest)
	return err
}

// credentialRefusal answers a credential check: gone or substituted is
// final, a read that failed is asked again.
func credentialRefusal(err error) Refusal {
	if errors.Is(err, taskdir.ErrCredentialUnreadable) {
		return credentialUnreadable()
	}
	return credentialUnavailable()
}

// credentialUnreadable is retryable: nothing is settled and the child or
// the next beat asks again.
func credentialUnreadable() Refusal {
	return refuse(http.StatusServiceUnavailable, "task_credential_unreadable",
		"The local task credential could not be read just now. Nothing was recorded; run the same command again.")
}

func credentialUnavailable() Refusal {
	return refuse(http.StatusForbidden, "task_credential_unavailable",
		"The local task credential is unavailable. Check the original task directory on the dispatching machine. If the credential is missing, changed, or revoked, dispatch a new task.")
}

// Records reads every task this broker holds, newest first, and every stored
// row it could not decode. It is exported for the console's task list, which
// shows this daemon's own children beside the Swift app's — and which must
// show a row it cannot read as exactly that, not leave it out.
func (b *Broker) Records(ctx context.Context) ([]Record, []Unreadable, error) {
	return b.ledger(ctx)
}

// Unreadable is a stored row this daemon wrote and cannot decode.
//
// It is not a state a task moves through. It is what the row is called while
// nobody can say what it holds, and it is listed rather than skipped because
// "I could not read that task" and "there is no such task" are different
// sentences (docs/design-decisions.md D05 ②): the first time this broker met a
// row it could not read, it `continue`d past it, and the next dispatch with the
// same id upserted a new task over it. The columns lifted beside the record
// are still readable, so they are carried — they say where and whose the row
// was, never what it claims or how far it got.
type Unreadable struct {
	ID         string
	Project    string
	Repository string
	Assistant  string
	// StoredState is the state column as last written. It is a hint, not the
	// task's state: the record it summarised is the part that cannot be read.
	StoredState string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Cause       string
}

// StateUnreadable is how an Unreadable row is spelled wherever a task state
// is expected (the task list, the inventory).
const StateUnreadable State = "unreadable"

// ledger reads every task this broker holds, each joined to its completion
// envelope, and names every row it could not decode.
//
// It is the whole history, and it is for the readers that need it. It costs
// what the snapshot's sync costs, plus every envelope and a Record for every
// row; the task list's first page reads TaskWindow instead. The long prose is
// never read here: a list shows titles, not instructions.
func (b *Broker) ledger(ctx context.Context) ([]Record, []Unreadable, error) {
	l := &b.snapshot
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.sync(ctx, b.Store); err != nil {
		return nil, nil, storeError(err)
	}
	notices, err := b.Store.BrokerNotices(ctx)
	if err != nil {
		return nil, nil, storeError(err)
	}
	out := make([]Record, 0, len(l.order))
	bad := []Unreadable{}
	for _, id := range l.order {
		d := l.rows[id]
		if d.err != nil {
			bad = append(bad, unreadableRow(*d.row, d.err))
			continue
		}
		r := d.record
		if n, ok := notices[r.ID]; ok {
			r.Notice = noticeOf(n)
		}
		out = append(out, r)
	}
	return out, bad, nil
}

// TaskWindow is what the task list's page shows of the ledger: every task
// not yet finished, every row that could not be decoded, and the newest
// finished tasks — not the whole history.
type TaskWindow struct {
	// Live is every readable task whose state is not terminal, newest first.
	Live []Record
	// Finished is the newest finished tasks, newest first, at most as many
	// as were asked for.
	Finished []Record
	// FinishedTotal is how many finished tasks the broker holds.
	FinishedTotal int
	Unreadable    []Unreadable
}

// TaskWindow reads the window the task list's page is cut from, with the
// newest finished tasks up to finished of them. Every Record in it is the one
// Records would have answered for that task, envelope included; what it does
// not do is build one for each of the thousands of tasks that finished
// before them, or read their envelopes.
func (b *Broker) TaskWindow(ctx context.Context, finished int) (TaskWindow, error) {
	l := &b.snapshot
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.sync(ctx, b.Store); err != nil {
		return TaskWindow{}, storeError(err)
	}
	out := TaskWindow{Live: []Record{}, Finished: []Record{}, Unreadable: []Unreadable{}}
	ids := []string{}
	for _, id := range l.order {
		d := l.rows[id]
		switch {
		case d.err != nil:
			out.Unreadable = append(out.Unreadable, unreadableRow(*d.row, d.err))
		case !d.record.State.Terminal():
			out.Live = append(out.Live, d.record)
			ids = append(ids, id)
		default:
			out.FinishedTotal++
			if len(out.Finished) < finished {
				out.Finished = append(out.Finished, d.record)
				ids = append(ids, id)
			}
		}
	}
	notices, err := b.Store.BrokerNoticesFor(ctx, ids)
	if err != nil {
		return TaskWindow{}, storeError(err)
	}
	for _, rows := range [][]Record{out.Live, out.Finished} {
		for i := range rows {
			if n, ok := notices[rows[i].ID]; ok {
				rows[i].Notice = noticeOf(n)
			}
		}
	}
	return out, nil
}

// SessionTasks reads what the Session list's rows can be told by, and no
// more of the history: every task not yet finished, every task whose landing
// is still pending, every task whose child terminal is one of terminals, and
// every row that could not be decoded — in Records' order, each the Record
// Records would have answered.
//
// A finished task reaches a row only through its child terminal: the root a
// task names holds that Session open only while the task runs or while its
// landing is pending (Owed), and every other fact a row shows of a finished
// task is read through the terminal its child was in. What it does not do is
// build a Record and read the notice of every other task that ever finished.
func (b *Broker) SessionTasks(ctx context.Context, terminals []string) ([]Record, []Unreadable, error) {
	onScreen := make(map[string]bool, len(terminals))
	for _, id := range terminals {
		onScreen[id] = true
	}
	l := &b.snapshot
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.sync(ctx, b.Store); err != nil {
		return nil, nil, storeError(err)
	}
	out := []Record{}
	bad := []Unreadable{}
	ids := []string{}
	for _, id := range l.order {
		d := l.rows[id]
		if d.err != nil {
			bad = append(bad, unreadableRow(*d.row, d.err))
			continue
		}
		r := d.record
		if r.State.Terminal() && (r.Landing == nil || r.Landing.State != LandingPending) && !onScreen[r.ChildTerminalID] {
			continue
		}
		out = append(out, r)
		ids = append(ids, id)
	}
	notices, err := b.Store.BrokerNoticesFor(ctx, ids)
	if err != nil {
		return nil, nil, storeError(err)
	}
	for i := range out {
		if n, ok := notices[out[i].ID]; ok {
			out[i].Notice = noticeOf(n)
		}
	}
	return out, bad, nil
}

func unreadableRow(row store.BrokerRow, err error) Unreadable {
	return Unreadable{
		ID: row.ID, Project: row.Project, Repository: row.Repository, Assistant: row.Assistant,
		StoredState: row.State, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Cause: err.Error(),
	}
}

// records is ledger for the callers that act on a record's contents — the
// beat, respawn, the message route — and that have nothing they could do
// with a row whose contents are unknown. The rows it leaves out are still
// listed, counted and refused by id elsewhere; see Unreadable.
func (b *Broker) records(ctx context.Context) ([]Record, error) {
	out, _, err := b.ledger(ctx)
	return out, err
}

// Record reads one task, or says this store has never heard of it, or says
// the row is there and cannot be read — three answers, and the third is a 409
// rather than a 404 or a 500: the id is taken, and nothing may be done to it
// until somebody can say what it holds.
func (b *Broker) Record(ctx context.Context, id string) (Record, string, error) {
	row, err := b.Store.BrokerTask(ctx, id)
	if errors.Is(err, store.ErrNoTask) {
		return Record{}, "", notFoundTask()
	}
	if err != nil {
		return Record{}, "", storeError(err)
	}
	r, err := Decode(row.Record)
	if err != nil {
		return Record{}, "", taskUnreadable(unreadableRow(row, err))
	}
	r.applyTexts(row.Texts)
	n, err := b.Store.BrokerNotice(ctx, id)
	switch {
	case err == nil:
		r.Notice = noticeOf(n)
	case !errors.Is(err, store.ErrNoNotice):
		return Record{}, "", storeError(err)
	}
	return r, row.SecretHash, nil
}

// taskUnreadable is the refusal every route gives for an Unreadable row.
func taskUnreadable(u Unreadable) Refusal {
	return refuseWith(http.StatusConflict, "task_unreadable",
		"A task with this id is stored and cannot be read. It is not absent, so nothing was changed "+
			"and nothing may reuse the id; the row stays as it is for a person to inspect.",
		map[string]any{"task": u.ID, "stored_state": u.StoredState, "cause": u.Cause})
}

// IsUnreadable reports whether err is the refusal for an Unreadable row.
func IsUnreadable(err error) bool {
	ref, ok := err.(Refusal)
	return ok && ref.Code == "task_unreadable"
}

// storeUnavailable is a store that did not answer, said as the Swift app says
// it. It is never an empty answer: "I could not read the tasks" and "there
// are no tasks" are different sentences, and a phone told the second when the
// first was true tells its person their work is gone.
func storeUnavailable(err error) Refusal {
	return refuseWith(http.StatusServiceUnavailable, "orchestrator_store_unavailable",
		"The broker's store could not be read; nothing was changed.",
		map[string]any{"cause": err.Error()})
}

// storeError is a store failure said as the refusal that fits it. A store
// that was busy — another writer held it past busy_timeout — is contended,
// not broken, and a caller told 503 `orchestrator_store_busy` with a
// Retry-After knows to try again; a write that lost a compare-and-set is a
// 409 `stale_write`, because what it decided was about a row that has since
// changed (D08, G13, G16).
func storeError(err error) error {
	var ref Refusal
	switch {
	case errors.As(err, &ref):
		return ref
	case errors.Is(err, store.ErrNoTask):
		return notFoundTask()
	case errors.Is(err, store.ErrBusy):
		return refuseWith(http.StatusServiceUnavailable, "orchestrator_store_busy",
			"Another writer held the broker's store longer than this one waits; nothing was changed. Retry.",
			map[string]any{"retry_after": 1, "cause": err.Error()})
	case errors.Is(err, store.ErrConflict):
		return refuseWith(http.StatusConflict, "stale_write",
			"The task changed while this write was being decided; nothing was written. Read it again and retry.",
			map[string]any{"cause": err.Error()})
	}
	return storeUnavailable(err)
}

// save writes a record back, with the event that explains the change.
func (b *Broker) save(ctx context.Context, r Record, secretHash string, kind string) error {
	return b.saveWith(ctx, r, secretHash, kind, nil)
}

// create writes a task's first record. Unlike save it never replaces a row:
// an id that is already stored — readable or not — is refused, because the
// row it would have replaced is somebody's work (D05 ②).
//
// The effects are what the task's creation owes the world — its checkout —
// recorded as intent in the same transaction and run after it (outbox.go in
// the store, effects.go here). Their ids come back, owned by this broker.
func (b *Broker) create(ctx context.Context, r Record, secretHash string, effects ...store.Effect) ([]int64, error) {
	payload, _ := json.Marshal(map[string]any{"state": r.State, "task": r.ID})
	record, texts := r.stored()
	at := b.now()
	gateFamily := ""
	if r.Gate != nil && r.RespawnOf != "" {
		gateFamily = r.Gate.FamilyID
	}
	ids, err := b.Store.CreateBrokerTaskTx(ctx, store.BrokerRow{
		ID:                r.ID,
		Project:           r.ProjectDir,
		Repository:        r.Repository,
		Assistant:         r.Assistant,
		State:             string(r.State),
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         b.now(),
		SecretHash:        secretHash,
		Record:            record,
		Texts:             texts,
		GateRespawnFamily: gateFamily,
	}, []store.Event{{Kind: "task.queued", Subject: r.ID, Payload: payload}}, effects,
		// Its root's to-do is made with it: a task nobody is reminded of is
		// the one that finishes into silence (todos.go).
		func(tx *store.Tx) error { return followTodo(tx, r, at, nil) })
	if errors.Is(err, store.ErrTaskExists) {
		return nil, refuseWith(http.StatusConflict, "task_exists",
			"A task with this id was stored while this dispatch was being admitted; nothing was written over it.",
			map[string]any{"task": r.ID})
	}
	if errors.Is(err, store.ErrGateRespawnExists) {
		return nil, refuse(http.StatusConflict, "gate_respawn_exhausted",
			"This verification gate family already has its one allowed respawn descendant.")
	}
	if err != nil {
		return nil, storeError(err)
	}
	if b.WorkUnitEdge != nil && r.Callback == nil {
		b.WorkUnitEdge(r.ID, "start", string(r.State), r.CreatedAt)
	}
	b.taskListChanged()
	return ids, nil
}

// saveWith is save that also opens the task's completion envelope, in the
// same transaction, when notice is not nil.
//
// It is a compare-and-set against version: a row that has moved since the
// caller read it is ErrConflict, and nothing is written.
func (b *Broker) saveWith(ctx context.Context, r Record, secretHash string, kind string, notice *store.BrokerNotice) error {
	return b.saveAt(ctx, r, secretHash, kind, notice, 0)
}

func (b *Broker) saveAt(ctx context.Context, r Record, secretHash string, kind string, notice *store.BrokerNotice, version int64) error {
	payload, _ := json.Marshal(map[string]any{"state": r.State, "task": r.ID})
	record, texts := r.stored()
	err := b.Store.SaveBrokerTaskWithNotice(ctx, store.BrokerRow{
		ID:         r.ID,
		Project:    r.ProjectDir,
		Repository: r.Repository,
		Assistant:  r.Assistant,
		State:      string(r.State),
		CreatedAt:  r.CreatedAt,
		UpdatedAt:  b.now(),
		SecretHash: secretHash,
		Record:     record,
		Texts:      texts,
		Version:    version,
	}, notice, []store.Event{{Kind: kind, Subject: r.ID, Payload: payload}})
	if err == nil {
		b.taskListChanged()
	}
	return err
}

// row is a record as the store holds it, for a write.
func (b *Broker) storedRow(r Record) store.BrokerRow {
	record, texts := r.stored()
	return store.BrokerRow{
		ID:         r.ID,
		Project:    r.ProjectDir,
		Repository: r.Repository,
		Assistant:  r.Assistant,
		State:      string(r.State),
		CreatedAt:  r.CreatedAt,
		UpdatedAt:  b.now(),
		Record:     record,
		Texts:      texts,
	}
}

// errNoticeOutsideLedger is a change function that edited an existing notice.
// Notices move only through the ledger's compare-and-set (notice.go); a record
// rewrite that carried one along would be the lost update the ledger exists
// to make impossible, so it is refused rather than quietly dropped.
var errNoticeOutsideLedger = errors.New("a completion notice changes only through its ledger")

// errUnchanged tells mutate that the change it was asked for is already true,
// or no longer applies, and nothing should be written.
var errUnchanged = errors.New("unchanged")

// mutate is the one way a stored record changes: read it, change it, write it,
// with nothing else able to write in between.
//
// It exists because the first version of this broker did not have it, and had
// four ways to lose an update. The beat read every record, then spent seconds
// typing a notice into a terminal, then saved its copy — over an ACK that had
// arrived in the meantime, putting an acknowledged notice back on the resend
// ladder. A `/complete` and the beat's own collection of result.json could both
// settle one task and mint two notice ids. A dispatch still typing its briefing
// could save `spawning` over the `briefed` that a progress note had just
// proved. Every one of those is a read of an earlier moment written back as
// though it were now.
//
// So a change is a function of the record **as it is when the change is
// made**, never of a copy taken before something slow. Anything slow — typing,
// asking git — happens outside, and the function here decides whether what it
// learned still applies to the record it finds.
//
// "Nothing else able to write in between" used to be a mutex in this process.
// It is now the store's write transaction (D08): the read, this function and
// the write are one BEGIN IMMEDIATE, so a CLI or a second daemon on the same
// file is held off too, and one that got past would meet a compare-and-set
// and be told so rather than be written over. The function runs holding the
// write right, and the effect guard (effects.go) refuses a terminal, a push or
// a checkout asked for from inside it.
func (b *Broker) mutate(ctx context.Context, id, kind string, change func(r *Record) error) (Record, error) {
	r, ids, err := b.mutateTx(ctx, id, kind, func(_ *store.Tx, r *Record) ([]store.Effect, error) {
		return nil, change(r)
	})
	// The only effects a plain mutation carries are the Bot work deliveries
	// mutateEvent adds; run them now instead of after the unattended age.
	if err == nil && len(ids) > 0 {
		runMutationEffects(b, ctx, ids)
	}
	return r, err
}

// mutateTx is mutate for a change that also writes through the transaction —
// a note that proves a briefing — or owes the world an effect, recorded here
// as intent and run after the commit. The effect ids come back, this
// broker's to run.
func (b *Broker) mutateTx(ctx context.Context, id, kind string, change func(tx *store.Tx, r *Record) ([]store.Effect, error)) (Record, []int64, error) {
	return b.mutateEvent(ctx, id, kind, nil, change)
}

// mutateEvent is mutateTx whose event says more than the state it left the
// task in: extra is merged into the event's payload, for a change whose
// meaning is in the values it replaced — a landing corrected from one commit
// to another is that pair, and the pair is what the event keeps (D18).
func (b *Broker) mutateEvent(ctx context.Context, id, kind string, extra map[string]any, change func(tx *store.Tx, r *Record) ([]store.Effect, error)) (Record, []int64, error) {
	var out Record
	// decided is the error this broker's own code answered from inside the
	// transaction — a refusal, errAlreadyTerminal — which is returned as it
	// is. Anything else is the store's, and is said as a store refusal.
	var decided error
	// wrote is whether a row was handed over to be stored at all. A change
	// that answered errUnchanged commits nothing, and the beat makes that call
	// on every pass, so telling a watcher about it would put the five-second
	// poll back under another name.
	wrote := false
	_, ids, err := b.Store.UpdateBrokerTask(ctx, id, func(tx *store.Tx, row store.BrokerRow) (*store.BrokerWrite, error) {
		r, err := Decode(row.Record)
		if err != nil {
			decided = taskUnreadable(unreadableRow(row, err))
			return nil, decided
		}
		r.applyTexts(row.Texts)
		n, err := tx.Notice(id)
		switch {
		case err == nil:
			r.Notice = noticeOf(n)
		case !errors.Is(err, store.ErrNoNotice):
			return nil, err
		}
		var before *Notice
		if r.Notice != nil {
			copied := *r.Notice
			before = &copied
		}
		out = r
		wasTerminal, wasWaiting := r.State.Terminal(), !r.AwaitingDialogSince.IsZero()
		effects, err := change(tx, &r)
		if err != nil {
			if errors.Is(err, errUnchanged) {
				return nil, nil
			}
			decided = err
			return nil, err
		}
		// The root's to-do follows the fact in the fact's own transaction
		// (todos.go): a landing and the to-do it closes are one write.
		if err := followTodo(tx, r, b.now(), nil); err != nil {
			return nil, err
		}
		// The one notice a record rewrite may carry is a new one: the envelope a
		// settlement opens, stored in the same transaction as the state it
		// announces. Anything else about a notice is the ledger's to change.
		var opened *store.BrokerNotice
		switch {
		case before == nil && r.Notice != nil:
			nr := noticeRow(r.ID, *r.Notice)
			opened = &nr
		case before != nil && (r.Notice == nil || !sameNotice(*before, *r.Notice)):
			decided = errNoticeOutsideLedger
			return nil, decided
		}
		if !wasTerminal && r.State.Terminal() && r.AssistantOwner != nil {
			effects = append(effects, store.Effect{Kind: EffectAssistantWorkCompleted, Subject: r.ID})
		} else if !wasTerminal && !wasWaiting && !r.State.Terminal() && !r.AwaitingDialogSince.IsZero() && r.AssistantOwner != nil {
			effects = append(effects, store.Effect{Kind: EffectAssistantWorkWaiting, Subject: r.ID})
		}
		body := map[string]any{"state": r.State, "task": r.ID}
		for k, v := range extra {
			body[k] = v
		}
		payload, _ := json.Marshal(body)
		out = r
		wrote = true
		return &store.BrokerWrite{
			Row:     b.storedRow(r),
			Notice:  opened,
			Events:  []store.Event{{Kind: kind, Subject: r.ID, Payload: payload}},
			Effects: effects,
		}, nil
	})
	if err != nil {
		if decided != nil && errors.Is(err, decided) {
			return out, nil, err
		}
		return out, nil, storeError(err)
	}
	if wrote {
		b.taskListChanged()
		b.publishAssistantWork(ctx, out)
	}
	return out, ids, nil
}

// Authenticate resolves a task and proves the presented secret is its own.
func (b *Broker) Authenticate(ctx context.Context, id, secret string) (Record, string, error) {
	r, hash, err := b.Record(ctx, id)
	if err != nil {
		return Record{}, "", err
	}
	if !SecretMatches(hash, secret) {
		return Record{}, "", badSecret()
	}
	if err := b.checkLocalCredential(id, hash); err != nil {
		return Record{}, "", credentialRefusal(err)
	}
	return r, hash, nil
}

// liveTasks is every task that has not reached a terminal state.
//
// It asks the store for the rows whose state column is not terminal, and
// nothing else: its cost is the number of live tasks, never the length of
// the history (G33). A live row that cannot be decoded is left out here, as
// it always was, and counted by the caller that asks for it (liveLedger).
func (b *Broker) liveTasks(ctx context.Context) ([]Record, error) {
	out, _, err := b.liveLedger(ctx)
	return out, err
}

// liveStates is every state a task can still move out of.
var liveStates = []string{string(StateQueued), string(StateSpawning), string(StateBriefed)}

// liveLedger is liveTasks with the live rows it could not decode.
func (b *Broker) liveLedger(ctx context.Context) ([]Record, []Unreadable, error) {
	rows, err := b.Store.BrokerTasksInState(ctx, liveStates)
	if err != nil {
		return nil, nil, storeError(err)
	}
	out := []Record{}
	bad := []Unreadable{}
	for _, row := range rows {
		r, err := Decode(row.Record)
		if err != nil {
			bad = append(bad, unreadableRow(row, err))
			continue
		}
		if !r.State.Terminal() {
			out = append(out, r)
		}
	}
	return out, bad, nil
}

// terminalFor resolves a conversation id to the one live terminal that proves
// it, and refuses when the answer is not exactly one.
//
// Not-one has two different codes because they are two different problems: no
// match means the session this task belongs to is not on this machine, and more
// than one means the machine cannot tell which of two processes is meant, and
// choosing either would group the work under a session that is not its owner.
func (b *Broker) terminalFor(ctx context.Context, conversationID, assistant string) (session.Session, error) {
	if b.Live == nil {
		return session.Session{}, refuse(http.StatusConflict, "registry_stale",
			"The live session registry is incomplete; retry after the next scan.")
	}
	matches := []session.Session{}
	for _, s := range b.Live(ctx) {
		if !s.IsAssistant() || s.ConversationID != conversationID {
			continue
		}
		if assistant != "" && string(s.Assistant) != assistant {
			continue
		}
		matches = append(matches, s)
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return session.Session{}, refuse(http.StatusNotFound, "conversation_not_found",
			"No live session is bound to that exact conversation id.")
	default:
		return session.Session{}, refuse(http.StatusConflict, "conversation_ambiguous",
			"More than one live session claims that conversation id; none was chosen.")
	}
}

// sessionByTerminal resolves a terminal id against a current reading.
func (b *Broker) sessionByTerminal(ctx context.Context, id string) (session.Session, bool) {
	if b.Live == nil {
		return session.Session{}, false
	}
	for _, s := range b.Live(ctx) {
		if s.ID == id {
			return s, true
		}
	}
	return session.Session{}, false
}

// WorktreeRoot is where isolated checkouts go.
//
// Under this daemon's own state directory, not the Swift app's
// `~/Library/Application Support/Clawdline/worktrees`: two brokers sharing one
// worktrees root would each prune the other's checkouts, and `git worktree
// prune` does not ask who made something.
func (b *Broker) WorktreeRoot() string { return filepath.Join(b.Dir, "worktrees") }

// worktreePath is `<root>/<slug>/<task id>`, with the Swift app's slug so a
// person reading two machines sees the same name: the repository's basename,
// lowercased and punctuation-flattened, then eight hex of its canonical path.
func (b *Broker) worktreePath(repo, taskID string) string {
	return filepath.Join(b.WorktreeRoot(), RepoSlug(repo), taskID)
}

// RepoSlug is the directory name a repository's checkouts live under.
func RepoSlug(repo string) string {
	canonical := repo
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		canonical = resolved
	}
	base := strings.ToLower(filepath.Base(canonical))
	flat := make([]rune, 0, len(base))
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			flat = append(flat, r)
		} else {
			flat = append(flat, '-')
		}
	}
	name := string(flat)
	if len(name) > 32 {
		name = name[:32]
	}
	if name == "" {
		name = "repo"
	}
	sum := sha256.Sum256([]byte(canonical))
	return name + "-" + hex.EncodeToString(sum[:])[:8]
}

// BranchName is the delivery branch an isolated task is given.
func BranchName(taskID string) string { return "clawdline/task/" + taskID }

func dirExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// sortedUnique is used wherever a list goes into a digest or a message.
func sortedUnique(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}
