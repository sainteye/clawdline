package orchestrator

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"

	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// Broker is the loop: dispatch, spawn, brief, watch, collect, notify,
// acknowledge, land.
//
// Its dependencies are all ports or adapters that this package does not own,
// because the one thing a broker must not become is the place every other
// concern is reachable from. The Swift app's Orchestrator is 10,745 lines for
// exactly that reason.
type Broker struct {
	Store     BrokerStorePort
	Bots      BotService
	Resources ResourceService
	Outbox    OutboxService
	// SquadActorRequired makes agent dispatch prove the bound launch and root
	// conversation. Production enables it; isolated broker tests can exercise
	// legacy protocol behavior without a squad catalog.
	SquadActorRequired bool
	// Squad encapsulates squad catalog lookup and auto-dispatch policy queries.
	Squad SquadPort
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
	// Reading is the same reading with its completeness attached, for the
	// beat: one per pass, shared by every task the pass looks at, because a
	// verdict about a child's executor may be drawn only from a reading that
	// says it saw everything (observe.go). Nil falls back to Live, read as
	// complete only when it is not empty.
	Reading func(ctx context.Context) session.Inventory
	// Sessions encapsulates read-only session inspection, transcript notice
	// checks, root launch matching, and owned-root absence pinning.
	Sessions SessionObserverPort
	// Fault is a failure-injection seam, called at the top of every pass with
	// the pass's number. Nil in production; set only from
	// CLAWDLINE_NEXT_BEAT_FAULT, so the alarms this broker raises about its own
	// beat can be shown to fire on the real daemon and not only in a test.
	Fault func(pass int64)
	// TerminalIO encapsulates all terminal typing, composer-hold, menu-checking,
	// and live screen capture operations through the daemon's terminal lanes.
	TerminalIO TerminalPort
	// Launcher opens the child's tab.
	Launcher ports.Launcher
	// OwnedChildren manages protocol-owned sessions and children (Antigravity, Grok).
	OwnedChildren OwnedChildPort
	// Launch prepares project-level launch context: Claude workspace trust,
	// shared memory text, integration instructions, and workflow preparation.
	Launch LaunchPort
	// Settings encapsulates live-read machine settings, dispatch policy,
	// language preferences, and model/linger defaults. Production always wires
	// this via orchestrator_wiring.go; nil uses permissive defaults for isolated
	// unit tests only.
	Settings SettingsPolicyPort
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
	// Port is this daemon's own port, for the curl recipes in a briefing.
	Port int
	// Dir is the daemon's state root; isolated checkouts live under it.
	Dir string
	// Language picks the one line the child says out loud.
	Language string
	// MaxChildren is the per-root ceiling; the machine's is four times it.
	MaxChildren int
	// Processes encapsulates OS process start-time lookup, working directory
	// inspection, and resource usage checks. Production always wires this via
	// orchestrator_wiring.go; nil conservatively returns zero start times and
	// disables process-start matching and CWD inspection.
	Processes ProcessPort
	// LeaseLine and OpenWaits are the two coordination ceilings as the
	// capacity register resolved them (`leases.queue`, `waits.open`): an
	// override may only lower them. Zero is the registered default.
	LeaseLine      int
	OpenWaits      int
	ModelAdmission // child_admission.go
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
	// GateFault is the failure-injection seam between durable checker bytes
	// and their response/settlement. Production leaves it nil.
	GateFault func(point string) error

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
	heldBriefs    heldWatch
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
}

func (b *Broker) taskListChanged() { b.Outbox.TaskChanged() }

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
	_, err := b.Resources.Tasks.ReadCredential(id, digest)
	return err
}

// credentialRefusal answers a credential check: gone or substituted is
// final, a read that failed is asked again.
func credentialRefusal(err error) Refusal {
	if errors.Is(err, task.ErrCredentialUnreadable) {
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

type Unreadable = outboxsvc.Unreadable

// StateUnreadable is how an Unreadable row is spelled wherever a task state
// is expected (the task list, the inventory).
const StateUnreadable State = "unreadable"

// Record reads one task, or says this store has never heard of it, or says
// the row is there and cannot be read — three answers, and the third is a 409
// rather than a 404 or a 500: the id is taken, and nothing may be done to it
// until somebody can say what it holds.
func (b *Broker) Record(ctx context.Context, id string) (Record, string, error) {
	st := b.Store
	if st == nil {
		return Record{}, "", storeError(errLedgerStoreUnavailable)
	}
	row, err := st.BrokerTask(ctx, id)
	if errors.Is(err, ledger.ErrNoTask) {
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
	n, err := st.BrokerNotice(ctx, id)
	switch {
	case err == nil:
		r.Notice = noticeOf(n)
	case !errors.Is(err, ledger.ErrNoNotice):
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
func (b *Broker) create(ctx context.Context, r Record, secretHash string, effects ...ledger.Effect) ([]int64, error) {
	payload, _ := json.Marshal(map[string]any{"state": r.State, "task": r.ID})
	record, texts := r.stored()
	at := b.now()
	gateFamily := ""
	if r.Gate != nil && r.RespawnOf != "" {
		gateFamily = r.Gate.FamilyID
	}
	ids, err := b.Store.CreateBrokerTaskTx(ctx, ledger.BrokerRow{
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
	}, []ledger.Event{{Kind: "task.queued", Subject: r.ID, Payload: payload}}, effects,
		// Its root's to-do is made with it: a task nobody is reminded of is
		// the one that finishes into silence (todos.go).
		func(tx ports.BrokerTaskTx) error { return followTodo(tx, r, at, nil) })
	if errors.Is(err, ledger.ErrTaskExists) {
		return nil, refuseWith(http.StatusConflict, "task_exists",
			"A task with this id was stored while this dispatch was being admitted; nothing was written over it.",
			map[string]any{"task": r.ID})
	}
	if errors.Is(err, ledger.ErrGateRespawnExists) {
		return nil, refuse(http.StatusConflict, "gate_respawn_exhausted",
			"This verification gate family already has its one allowed respawn descendant.")
	}
	if err != nil {
		return nil, storeError(err)
	}
	if b.Outbox.WorkUnitEdge != nil && r.Callback == nil {
		b.Outbox.WorkUnitEdge(r.ID, "start", string(r.State), r.CreatedAt)
	}
	b.taskListChanged()
	return ids, nil
}

// saveWith is save that also opens the task's completion envelope, in the
// same transaction, when notice is not nil.
//
// It is a compare-and-set against version: a row that has moved since the
// caller read it is ErrConflict, and nothing is written.
func (b *Broker) saveWith(ctx context.Context, r Record, secretHash string, kind string, notice *ledger.BrokerNotice) error {
	return b.saveAt(ctx, r, secretHash, kind, notice, 0)
}

func (b *Broker) saveAt(ctx context.Context, r Record, secretHash string, kind string, notice *ledger.BrokerNotice, version int64) error {
	payload, _ := json.Marshal(map[string]any{"state": r.State, "task": r.ID})
	record, texts := r.stored()
	err := b.Store.SaveBrokerTaskWithNotice(ctx, ledger.BrokerRow{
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
	}, notice, []ledger.Event{{Kind: kind, Subject: r.ID, Payload: payload}})
	if err == nil {
		b.taskListChanged()
	}
	return err
}

// row is a record as the store holds it, for a write.
func (b *Broker) storedRow(r Record) ledger.BrokerRow {
	record, texts := r.stored()
	return ledger.BrokerRow{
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
	r, ids, err := b.mutateTx(ctx, id, kind, func(_ ports.BrokerTaskTx, r *Record) ([]ledger.Effect, error) {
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
func (b *Broker) mutateTx(ctx context.Context, id, kind string, change func(tx ports.BrokerTaskTx, r *Record) ([]ledger.Effect, error)) (Record, []int64, error) {
	return b.mutateEvent(ctx, id, kind, nil, change)
}

// mutateEvent is mutateTx whose event says more than the state it left the
// task in: extra is merged into the event's payload, for a change whose
// meaning is in the values it replaced — a landing corrected from one commit
// to another is that pair, and the pair is what the event keeps (D18).
func (b *Broker) mutateEvent(ctx context.Context, id, kind string, extra map[string]any, change func(tx ports.BrokerTaskTx, r *Record) ([]ledger.Effect, error)) (Record, []int64, error) {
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
	_, ids, err := b.Store.UpdateBrokerTask(ctx, id, func(tx ports.BrokerTaskTx, row ledger.BrokerRow) (*ledger.BrokerWrite, error) {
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
		case !errors.Is(err, ledger.ErrNoNotice):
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
		var opened *ledger.BrokerNotice
		switch {
		case before == nil && r.Notice != nil:
			nr := noticeRow(r.ID, *r.Notice)
			opened = &nr
		case before != nil && (r.Notice == nil || !sameNotice(*before, *r.Notice)):
			decided = errNoticeOutsideLedger
			return nil, decided
		}
		if !wasTerminal && r.State.Terminal() && r.AssistantOwner != nil {
			effects = append(effects, ledger.Effect{Kind: EffectAssistantWorkCompleted, Subject: r.ID})
		} else if !wasTerminal && !wasWaiting && !r.State.Terminal() && !r.AwaitingDialogSince.IsZero() && r.AssistantOwner != nil {
			effects = append(effects, ledger.Effect{Kind: EffectAssistantWorkWaiting, Subject: r.ID})
		}
		body := map[string]any{"state": r.State, "task": r.ID}
		for k, v := range extra {
			body[k] = v
		}
		payload, _ := json.Marshal(body)
		out = r
		wrote = true
		return &ledger.BrokerWrite{
			Row:     b.storedRow(r),
			Notice:  opened,
			Events:  []ledger.Event{{Kind: kind, Subject: r.ID, Payload: payload}},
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

type BotService = botsvc.Service[Record]
type OutboxService = outboxsvc.Service[Record]

// The broker's record stays with task admission and settlement. These
// projections let the outbox decode and select rows without depending on them.
var recordLedgerCodec = outboxsvc.LedgerCodec[Record]{
	Decode:          Decode,
	ID:              func(r Record) string { return r.ID },
	Terminal:        func(r Record) bool { return r.State.Terminal() },
	ChildTerminalID: func(r Record) string { return r.ChildTerminalID },
	LandingPending:  func(r Record) bool { return r.Landing != nil && r.Landing.State == LandingPending },
	SetNotice:       func(r *Record, n *Notice) { r.Notice = n },
}

type TaskWindow = outboxsvc.TaskWindow[Record]

func (b *Broker) ledger(ctx context.Context) ([]Record, []Unreadable, error) {
	return b.Outbox.Ledger(ctx, b.Store, recordLedgerCodec)
}

func (b *Broker) TaskWindow(ctx context.Context, finished int) (TaskWindow, error) {
	return b.Outbox.TaskWindow(ctx, b.Store, recordLedgerCodec, finished)
}

func (b *Broker) SessionTasks(ctx context.Context, terminals []string) ([]Record, []Unreadable, error) {
	return b.Outbox.SessionTasks(ctx, b.Store, recordLedgerCodec, terminals)
}

func unreadableRow(row ledger.BrokerRow, err error) Unreadable {
	return outboxsvc.UnreadableRow(row, err)
}

// records is ledger for the callers that act on a record's contents — the
// beat, respawn, the message route — and that have nothing they could do
// with a row whose contents are unknown. The rows it leaves out are still
// listed, counted and refused by id elsewhere; see Unreadable.
func (b *Broker) records(ctx context.Context) ([]Record, error) {
	out, _, err := b.ledger(ctx)
	return out, err
}
