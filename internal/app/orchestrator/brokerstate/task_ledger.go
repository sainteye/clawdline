package brokerstate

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
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

func (b *TaskLedger) TaskListChanged() { b.Outbox.TaskChanged() }

const (
	// rateWindow and rateLimit are the Swift app's: twenty accepted dispatches
	// in ten minutes, machine-wide.
	RateWindow = 10 * time.Minute
	// readyLimit is how long a child has to reach a prompt. Past it, with no
	// authenticated progress note, the tab is recorded as never having started.
	ReadyLimit = 240 * time.Second
	// progressKept is how many notes a task carries.
	ProgressKept = 5
	// notifyTaskLimit and notifyHourLimit are the two caps on agent pushes.
	NotifyTaskLimit  = 5
	NotifyHourLimit  = 30
	NotifyGrace      = 60 * time.Second
	SummaryLimit     = 2000
	ProgressLimit    = 300
	NotifyTitleLimit = 80
	NotifyBodyLimit  = 500
)

func (b *TaskLedger) Now() time.Time {
	if b.Clock != nil {
		return b.Clock()
	}
	return time.Now()
}

// DefaultScreenReadEvery is how often a waiting briefing reads the tab again.
const DefaultScreenReadEvery = 2 * time.Second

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
	return subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(storedHash, LocalCredentialPrefix)), []byte(HashSecret(presented))) == 1
}

// Stored alongside the digest so a missing task directory never turns a
// local-credential task back into a legacy bearer-only task.
const LocalCredentialPrefix = "file-v1:"

func (b *TaskLedger) CheckLocalCredential(id, hash string) error {
	digest, local := strings.CutPrefix(hash, LocalCredentialPrefix)
	if !local {
		return nil
	}
	_, err := b.Resources.Tasks.ReadCredential(id, digest)
	return err
}

// CredentialRefusal answers a credential check: gone or substituted is
// final, a read that failed is asked again.
func CredentialRefusal(err error) model.Refusal {
	if errors.Is(err, task.ErrCredentialUnreadable) {
		return credentialUnreadable()
	}
	return CredentialUnavailable()
}

// credentialUnreadable is retryable: nothing is settled and the child or
// the next beat asks again.
func credentialUnreadable() model.Refusal {
	return model.Refuse(http.StatusServiceUnavailable, "task_credential_unreadable",
		"The local task credential could not be read just now. Nothing was recorded; run the same command again.")
}

func CredentialUnavailable() model.Refusal {
	return model.Refuse(http.StatusForbidden, "task_credential_unavailable",
		"The local task credential is unavailable. Check the original task directory on the dispatching machine. If the credential is missing, changed, or revoked, dispatch a new task.")
}

// Records reads every task this broker holds, newest first, and every stored
// row it could not decode. It is exported for the console's task list, which
// shows this daemon's own children beside the Swift app's — and which must
// show a row it cannot read as exactly that, not leave it out.
func (b *TaskLedger) Records(ctx context.Context) ([]Record, []outboxsvc.Unreadable, error) {
	return b.Ledger(ctx)
}

// StateUnreadable is how an Unreadable row is spelled wherever a task state
// is expected (the task list, the inventory).
const StateUnreadable model.State = "unreadable"

// Record reads one task, or says this store has never heard of it, or says
// the row is there and cannot be read — three answers, and the third is a 409
// rather than a 404 or a 500: the id is taken, and nothing may be done to it
// until somebody can say what it holds.
func (b *TaskLedger) Record(ctx context.Context, id string) (Record, string, error) {
	if b == nil || b.Store == nil || b.Store.Tasks == nil || b.Store.Notices == nil {
		return Record{}, "", model.StoreError(outboxsvc.ErrLedgerStoreUnavailable)
	}
	st := b.Store
	row, err := st.Tasks.BrokerTask(ctx, id)
	if errors.Is(err, ledger.ErrNoTask) {
		return Record{}, "", model.NotFoundTask()
	}
	if err != nil {
		return Record{}, "", model.StoreError(err)
	}
	r, err := Decode(row.Record)
	if err != nil {
		return Record{}, "", taskUnreadable(outboxsvc.UnreadableRow(row, err))
	}
	r.applyTexts(row.Texts)
	n, err := st.Notices.BrokerNotice(ctx, id)
	switch {
	case err == nil:
		r.Notice = outboxsvc.NoticeOf(n)
	case !errors.Is(err, ledger.ErrNoNotice):
		return Record{}, "", model.StoreError(err)
	}
	return r, row.SecretHash, nil
}

// taskUnreadable is the refusal every route gives for an Unreadable row.
func taskUnreadable(u outboxsvc.Unreadable) model.Refusal {
	return model.RefuseWith(http.StatusConflict, "task_unreadable",
		"A task with this id is stored and cannot be read. It is not absent, so nothing was changed "+
			"and nothing may reuse the id; the row stays as it is for a person to inspect.",
		map[string]any{"task": u.ID, "stored_state": u.StoredState, "cause": u.Cause})
}

// IsUnreadable reports whether err is the refusal for an Unreadable row.
func IsUnreadable(err error) bool {
	ref, ok := err.(model.Refusal)
	return ok && ref.Code == "task_unreadable"
}

// Save writes a record back, with the event that explains the change.
func (b *TaskLedger) Save(ctx context.Context, r Record, secretHash string, kind string) error {
	return b.SaveWith(ctx, r, secretHash, kind, nil)
}

// Create writes a task's first record. Unlike save it never replaces a row:
// an id that is already stored — readable or not — is refused, because the
// row it would have replaced is somebody's work (D05 ②).
//
// The effects are what the task's creation owes the world — its checkout —
// recorded as intent in the same transaction and run after it (outbox.go in
// the store, effects.go here). Their ids come back, owned by this broker.
func (b *TaskLedger) Create(ctx context.Context, r Record, secretHash string, effects ...ledger.Effect) ([]int64, error) {
	ids, err := b.CommitTaskCreation(ctx, r, secretHash, effects...)
	if err != nil {
		return nil, err
	}
	b.PublishTaskCreated(r)
	return ids, nil
}

// CheckTaskCreation detects a taken id before dispatch reserves terminal capacity.
// CommitTaskCreation still checks uniqueness in the write transaction.
func (b *TaskLedger) CheckTaskCreation(ctx context.Context, id string) error {
	if b == nil || b.Store == nil || b.Store.Tasks == nil {
		return model.StoreError(outboxsvc.ErrLedgerStoreUnavailable)
	}
	_, err := b.Store.Tasks.BrokerTask(ctx, id)
	switch {
	case errors.Is(err, ledger.ErrNoTask):
		return nil
	case err != nil:
		return model.StoreError(err)
	default:
		return taskExists(id)
	}
}

func taskExists(id string) model.Refusal {
	return model.RefuseWith(http.StatusConflict, "task_exists",
		"A task with this id was stored while this dispatch was being admitted; nothing was written over it.",
		map[string]any{"task": id})
}

// CommitTaskCreation writes the task without calling observers. Admission
// holds its gate across this transaction and publishes afterward.
func (b *TaskLedger) CommitTaskCreation(ctx context.Context, r Record, secretHash string, effects ...ledger.Effect) ([]int64, error) {
	if b == nil || b.Store == nil || b.Store.Tasks == nil {
		return nil, model.StoreError(outboxsvc.ErrLedgerStoreUnavailable)
	}
	payload, _ := json.Marshal(map[string]any{"state": r.State, "task": r.ID})
	record, texts := r.stored()
	at := b.Now()
	gateFamily := ""
	if r.Gate != nil && r.RespawnOf != "" {
		gateFamily = r.Gate.FamilyID
	}
	ids, err := b.Store.Tasks.CreateBrokerTaskTx(ctx, ledger.BrokerRow{
		ID:                r.ID,
		Project:           r.ProjectDir,
		Repository:        r.Repository,
		Assistant:         r.Assistant,
		State:             string(r.State),
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         b.Now(),
		SecretHash:        secretHash,
		Record:            record,
		Texts:             texts,
		GateRespawnFamily: gateFamily,
	}, []ledger.Event{{Kind: "task.queued", Subject: r.ID, Payload: payload}}, effects,
		// Its root's to-do is made with it: a task nobody is reminded of is
		// the one that finishes into silence (todos.go).
		func(tx ports.BrokerTaskTx) error { return FollowTodo(tx, r, at, nil) })
	if errors.Is(err, ledger.ErrTaskExists) {
		return nil, taskExists(r.ID)
	}
	if errors.Is(err, ledger.ErrGateRespawnExists) {
		return nil, model.Refuse(http.StatusConflict, "gate_respawn_exhausted",
			"This verification gate family already has its one allowed respawn descendant.")
	}
	if err != nil {
		return nil, model.StoreError(err)
	}
	return ids, nil
}

// PublishTaskCreated notifies observers after the task has been committed.
func (b *TaskLedger) PublishTaskCreated(r Record) {
	if b.Outbox.WorkUnitEdge != nil && r.Callback == nil {
		b.Outbox.WorkUnitEdge(r.ID, "start", string(r.State), r.CreatedAt)
	}
	b.TaskListChanged()
}

// SaveWith is save that also opens the task's completion envelope, in the
// same transaction, when notice is not nil.
//
// It is a compare-and-set against version: a row that has moved since the
// caller read it is ErrConflict, and nothing is written.
func (b *TaskLedger) SaveWith(ctx context.Context, r Record, secretHash string, kind string, notice *ledger.BrokerNotice) error {
	return b.saveAt(ctx, r, secretHash, kind, notice, 0)
}

func (b *TaskLedger) saveAt(ctx context.Context, r Record, secretHash string, kind string, notice *ledger.BrokerNotice, version int64) error {
	if b == nil || b.Store == nil || b.Store.Tasks == nil {
		return model.StoreError(outboxsvc.ErrLedgerStoreUnavailable)
	}
	payload, _ := json.Marshal(map[string]any{"state": r.State, "task": r.ID})
	record, texts := r.stored()
	err := b.Store.Tasks.SaveBrokerTaskWithNotice(ctx, ledger.BrokerRow{
		ID:         r.ID,
		Project:    r.ProjectDir,
		Repository: r.Repository,
		Assistant:  r.Assistant,
		State:      string(r.State),
		CreatedAt:  r.CreatedAt,
		UpdatedAt:  b.Now(),
		SecretHash: secretHash,
		Record:     record,
		Texts:      texts,
		Version:    version,
	}, notice, []ledger.Event{{Kind: kind, Subject: r.ID, Payload: payload}})
	if err == nil {
		b.TaskListChanged()
	}
	return err
}

// row is a record as the store holds it, for a write.
func (b *TaskLedger) StoredRow(r Record) ledger.BrokerRow {
	record, texts := r.stored()
	return ledger.BrokerRow{
		ID:         r.ID,
		Project:    r.ProjectDir,
		Repository: r.Repository,
		Assistant:  r.Assistant,
		State:      string(r.State),
		CreatedAt:  r.CreatedAt,
		UpdatedAt:  b.Now(),
		Record:     record,
		Texts:      texts,
	}
}

// ErrNoticeOutsideLedger is a change function that edited an existing notice.
// Notices move only through the ledger's compare-and-set (notice.go); a record
// rewrite that carried one along would be the lost update the ledger exists
// to make impossible, so it is refused rather than quietly dropped.
var ErrNoticeOutsideLedger = errors.New("a completion notice changes only through its ledger")

// ErrUnchanged tells mutate that the change it was asked for is already true,
// or no longer applies, and nothing should be written.
var ErrUnchanged = errors.New("unchanged")

// Mutate is the one way a stored record changes: read it, change it, write it,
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
func (b *TaskLedger) Mutate(ctx context.Context, id, kind string, change func(r *Record) error) (Record, error) {
	r, ids, err := b.MutateTx(ctx, id, kind, func(_ ports.BrokerTaskTx, r *Record) ([]ledger.Effect, error) {
		return nil, change(r)
	})
	// The only effects a plain mutation carries are the Bot work deliveries
	// mutateEvent adds; run them now instead of after the unattended age.
	if err == nil && len(ids) > 0 && b.runtime != nil {
		b.runtime.RunRecorded(ctx, ids)
	}
	return r, err
}

// MutateTx is mutate for a change that also writes through the transaction —
// a note that proves a briefing — or owes the world an effect, recorded here
// as intent and run after the commit. The effect ids come back, this
// broker's to run.
func (b *TaskLedger) MutateTx(ctx context.Context, id, kind string, change func(tx ports.BrokerTaskTx, r *Record) ([]ledger.Effect, error)) (Record, []int64, error) {
	return b.MutateEvent(ctx, id, kind, nil, change)
}

// MutateEvent is mutateTx whose event says more than the state it left the
// task in: extra is merged into the event's payload, for a change whose
// meaning is in the values it replaced — a landing corrected from one commit
// to another is that pair, and the pair is what the event keeps (D18).
func (b *TaskLedger) MutateEvent(ctx context.Context, id, kind string, extra map[string]any, change func(tx ports.BrokerTaskTx, r *Record) ([]ledger.Effect, error)) (Record, []int64, error) {
	if b == nil || b.Store == nil || b.Store.Tasks == nil {
		return Record{}, nil, model.StoreError(outboxsvc.ErrLedgerStoreUnavailable)
	}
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
	_, ids, err := b.Store.Tasks.UpdateBrokerTask(ctx, id, func(tx ports.BrokerTaskTx, row ledger.BrokerRow) (*ledger.BrokerWrite, error) {
		r, err := Decode(row.Record)
		if err != nil {
			decided = taskUnreadable(outboxsvc.UnreadableRow(row, err))
			return nil, decided
		}
		r.applyTexts(row.Texts)
		n, err := tx.Notice(id)
		switch {
		case err == nil:
			r.Notice = outboxsvc.NoticeOf(n)
		case !errors.Is(err, ledger.ErrNoNotice):
			return nil, err
		}
		var before *model.Notice
		if r.Notice != nil {
			copied := *r.Notice
			before = &copied
		}
		out = r
		wasTerminal, wasWaiting := r.State.Terminal(), !r.AwaitingDialogSince.IsZero()
		effects, err := change(tx, &r)
		if err != nil {
			if errors.Is(err, ErrUnchanged) {
				return nil, nil
			}
			decided = err
			return nil, err
		}
		// The root's to-do follows the fact in the fact's own transaction
		// (todos.go): a landing and the to-do it closes are one write.
		if err := FollowTodo(tx, r, b.Now(), nil); err != nil {
			return nil, err
		}
		// The one notice a record rewrite may carry is a new one: the envelope a
		// settlement opens, stored in the same transaction as the state it
		// announces. Anything else about a notice is the ledger's to change.
		var opened *ledger.BrokerNotice
		switch {
		case before == nil && r.Notice != nil:
			nr := outboxsvc.NoticeRow(r.ID, *r.Notice)
			opened = &nr
		case before != nil && (r.Notice == nil || !outboxsvc.SameNotice(*before, *r.Notice)):
			decided = ErrNoticeOutsideLedger
			return nil, decided
		}
		if !wasTerminal && r.State.Terminal() && r.AssistantOwner != nil {
			effects = append(effects, ledger.Effect{Kind: botsvc.EffectAssistantWorkCompleted, Subject: r.ID})
		} else if !wasTerminal && !wasWaiting && !r.State.Terminal() && !r.AwaitingDialogSince.IsZero() && r.AssistantOwner != nil {
			effects = append(effects, ledger.Effect{Kind: botsvc.EffectAssistantWorkWaiting, Subject: r.ID})
		}
		body := map[string]any{"state": r.State, "task": r.ID}
		for k, v := range extra {
			body[k] = v
		}
		payload, _ := json.Marshal(body)
		out = r
		wrote = true
		return &ledger.BrokerWrite{
			Row:     b.StoredRow(r),
			Notice:  opened,
			Events:  []ledger.Event{{Kind: kind, Subject: r.ID, Payload: payload}},
			Effects: effects,
		}, nil
	})
	if err != nil {
		if decided != nil && errors.Is(err, decided) {
			return out, nil, err
		}
		return out, nil, model.StoreError(err)
	}
	if wrote {
		b.TaskListChanged()
		if b.runtime != nil {
			b.runtime.PublishAssistantWork(ctx, out)
		}
	}
	return out, ids, nil
}

// Authenticate resolves a task and proves the presented secret is its own.
func (b *TaskLedger) Authenticate(ctx context.Context, id, secret string) (Record, string, error) {
	r, hash, err := b.Record(ctx, id)
	if err != nil {
		return Record{}, "", err
	}
	if !SecretMatches(hash, secret) {
		return Record{}, "", model.BadSecret()
	}
	if err := b.CheckLocalCredential(id, hash); err != nil {
		return Record{}, "", CredentialRefusal(err)
	}
	return r, hash, nil
}

// LiveTasks is every task that has not reached a terminal state.
//
// It asks the store for the rows whose state column is not terminal, and
// nothing else: its cost is the number of live tasks, never the length of
// the history (G33). A live row that cannot be decoded is left out here, as
// it always was, and counted by the caller that asks for it (liveLedger).
func (b *TaskLedger) LiveTasks(ctx context.Context) ([]Record, error) {
	out, _, err := b.LiveLedger(ctx)
	return out, err
}

// liveStates is every state a task can still move out of.
var liveStates = []string{string(model.StateQueued), string(model.StateSpawning), string(model.StateBriefed)}

// LiveLedger is liveTasks with the live rows it could not decode.
func (b *TaskLedger) LiveLedger(ctx context.Context) ([]Record, []outboxsvc.Unreadable, error) {
	if b == nil || b.Store == nil || b.Store.Tasks == nil {
		return nil, nil, model.StoreError(outboxsvc.ErrLedgerStoreUnavailable)
	}
	rows, err := b.Store.Tasks.BrokerTasksInState(ctx, liveStates)
	if err != nil {
		return nil, nil, model.StoreError(err)
	}
	out := []Record{}
	bad := []outboxsvc.Unreadable{}
	for _, row := range rows {
		r, err := Decode(row.Record)
		if err != nil {
			bad = append(bad, outboxsvc.UnreadableRow(row, err))
			continue
		}
		if !r.State.Terminal() {
			out = append(out, r)
		}
	}
	return out, bad, nil
}

// TerminalFor resolves a conversation id to the one live terminal that proves
// it, and refuses when the answer is not exactly one.
//
// Not-one has two different codes because they are two different problems: no
// match means the session this task belongs to is not on this machine, and more
// than one means the machine cannot tell which of two processes is meant, and
// choosing either would group the work under a session that is not its owner.
func (b *SessionHost) TerminalFor(ctx context.Context, conversationID, assistant string) (session.Session, error) {
	if b.Live == nil {
		return session.Session{}, model.Refuse(http.StatusConflict, "registry_stale",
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
		return session.Session{}, model.Refuse(http.StatusNotFound, "conversation_not_found",
			"No live session is bound to that exact conversation id.")
	default:
		return session.Session{}, model.Refuse(http.StatusConflict, "conversation_ambiguous",
			"More than one live session claims that conversation id; none was chosen.")
	}
}

// SessionByTerminal resolves a terminal id against a current reading.
func (b *SessionHost) SessionByTerminal(ctx context.Context, id string) (session.Session, bool) {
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

// SortedUnique is used wherever a list goes into a digest or a message.
func SortedUnique(in []string) []string {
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

// The broker's record stays with task admission and settlement. These
// projections let the outbox decode and select rows without depending on them.
var recordLedgerCodec = outboxsvc.LedgerCodec[Record]{
	Decode:          Decode,
	ID:              func(r Record) string { return r.ID },
	Terminal:        func(r Record) bool { return r.State.Terminal() },
	ChildTerminalID: func(r Record) string { return r.ChildTerminalID },
	LandingPending:  func(r Record) bool { return r.Landing != nil && r.Landing.State == model.LandingPending },
	SetNotice:       func(r *Record, n *model.Notice) { r.Notice = n },
}

func (b *TaskLedger) Ledger(ctx context.Context) ([]Record, []outboxsvc.Unreadable, error) {
	return b.Outbox.Ledger(ctx, b.Store.LedgerStore(), recordLedgerCodec)
}

func (b *TaskLedger) TaskWindow(ctx context.Context, finished int) (outboxsvc.TaskWindow[Record], error) {
	return b.Outbox.TaskWindow(ctx, b.Store.LedgerStore(), recordLedgerCodec, finished)
}

func (b *TaskLedger) SessionTasks(ctx context.Context, terminals []string) ([]Record, []outboxsvc.Unreadable, error) {
	return b.Outbox.SessionTasks(ctx, b.Store.LedgerStore(), recordLedgerCodec, terminals)
}

// DecodedRecords is ledger for the callers that act on a record's contents — the
// beat, respawn, the message route — and that have nothing they could do
// with a row whose contents are unknown. The rows it leaves out are still
// listed, counted and refused by id elsewhere; see Unreadable.
func (b *TaskLedger) DecodedRecords(ctx context.Context) ([]Record, error) {
	out, _, err := b.Ledger(ctx)
	return out, err
}
