package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Store neither opens a database nor installs schema implicitly. Share a Store
// per database so WithCurrent and all memory writers share the same Bot lock.
type Store struct {
	// PersonIntent is told, inside the Bot transaction that writes it, of each
	// message addressed to the person (pa.CountsAsUnread): the reply to the
	// person's own message or a notify_person message. The reply flag
	// identifies which one it is. The callback adds only database writes.
	PersonIntent func(ctx context.Context, tx *sql.Tx, bot pa.Bot, message pa.Message, reply bool) error
	// DecisionIntent is told, inside the same transaction, of each permission
	// or question this commit first makes pending, and of each pending one it
	// closes (answered, withdrawn, written past). Database writes only.
	DecisionIntent func(context.Context, *sql.Tx, pa.Bot, string, pa.PermissionOffer) error
	db             *sql.DB
	reader         *sql.DB
	locks          sync.Map
	roster         rosterBus
	// groupHook, when set by a test, fails a group write at the named stage
	// inside a Store transaction (DeleteBot, FinishRoomTurn).
	groupHook func(stage string) error
}

func New(db *sql.DB) *Store { return &Store{db: db, reader: db} }

// WithReader borrows the host's WAL reader for independent projections.
// Configure it before the Store is shared.
func (s *Store) WithReader(reader *sql.DB) *Store {
	if reader != nil {
		s.reader = reader
	}
	return s
}

var _ app.Repository = (*Store)(nil)
var _ app.Memory = (*Store)(nil)
var _ app.EventFeed = (*Store)(nil)

type aggregate struct {
	BackgroundOwner *pa.BotKey                         `json:",omitempty"`
	Completion      *pa.BotCompletion                  `json:",omitempty"`
	ArtifactTitles  map[string]pa.ArtifactDisplayTitle `json:",omitempty"`
	Bot             pa.Bot
	Conversation    pa.Conversation
	// The growing collections are stored one member per row (facts.go).
	Turns       map[string]pa.Turn             `json:"-"`
	Bindings    map[string]pa.ExecutionBinding `json:"-"`
	Messages    []pa.Message                   `json:"-"`
	Permissions map[string]pa.PermissionOffer  `json:"-"`
	WorkLinks   map[string]pa.WorkLink         `json:"-"`
	Memory      pa.MemoryRevision
	Entries     map[string]pa.MemoryEntry
	ReadCursors map[string]pa.ReadCursor
	RosterTrace *pa.Event `json:",omitempty"`
	// addressed holds the messages this commit addressed to the person
	// (stampForPerson); it is never stored.
	addressed   []addressedMessage
	loadedFacts map[factKey]factRow
	dirtyFacts  map[factKey]bool
}

func failure(code pa.ErrorCode, field string) error { return &pa.Failure{Code: code, Field: field} }
func (s *Store) lock(key pa.BotKey) func() {
	v, _ := s.locks.LoadOrStore(key, &sync.Mutex{})
	m := v.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func load(ctx context.Context, r reader, key pa.BotKey) (aggregate, error) {
	data, err := loadRow(ctx, r, key)
	if err != nil {
		return aggregate{}, err
	}
	return decodeAggregate(ctx, r, key, data)
}

func loadRow(ctx context.Context, r reader, key pa.BotKey) ([]byte, error) {
	var data []byte
	err := r.QueryRowContext(ctx, `SELECT data FROM project_assistant_bots WHERE machine=? AND bot=?`, key.MachineID, key.BotID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, failure(pa.NotFound, "bot")
	}
	return data, err
}

// loadHead is load without the Bot's collections, for a caller that reads
// only its Bot, Conversation or memory state.
func loadHead(ctx context.Context, r reader, key pa.BotKey) (aggregate, error) {
	data, err := loadRow(ctx, r, key)
	if err != nil {
		return aggregate{}, err
	}
	return decodeHead(data)
}

// loadMember reads one stored member of an existing Bot into v.
func loadMember(ctx context.Context, r reader, key pa.BotKey, collection, member string, v any) error {
	if _, err := loadHead(ctx, r, key); err != nil {
		return err
	}
	return loadFactMember(ctx, r, key, collection, member, v)
}

func (s *Store) Bot(ctx context.Context, key pa.BotKey) (pa.Bot, error) {
	a, e := loadHead(ctx, s.db, key)
	return a.Bot, e
}

// BotInTransaction reads a Bot's current identity inside a Bot request card's write.
func (s *Store) BotInTransaction(ctx context.Context, tx *sql.Tx, key pa.BotKey) (pa.Bot, error) {
	a, err := loadHead(ctx, tx, key)
	return a.Bot, err
}

func (s *Store) Conversation(ctx context.Context, key pa.BotKey, id string) (pa.Conversation, error) {
	a, e := loadHead(ctx, s.db, key)
	if e != nil {
		return pa.Conversation{}, e
	}
	if a.Conversation.ID != id {
		return pa.Conversation{}, failure(pa.NotFound, "conversation")
	}
	return a.Conversation, nil
}
func (s *Store) Turn(ctx context.Context, key pa.BotKey, id string) (pa.Turn, error) {
	var x pa.Turn
	if id == "" {
		if _, e := loadHead(ctx, s.db, key); e != nil {
			return x, e
		}
		return x, failure(pa.NotFound, "turn")
	}
	e := loadMember(ctx, s.db, key, factTurns, id, &x)
	if errors.Is(e, sql.ErrNoRows) {
		return pa.Turn{}, failure(pa.NotFound, "turn")
	}
	return x, e
}
func (s *Store) Binding(ctx context.Context, key pa.BotKey, id string) (pa.ExecutionBinding, error) {
	var x pa.ExecutionBinding
	if id == "" {
		if _, e := loadHead(ctx, s.db, key); e != nil {
			return x, e
		}
		return x, failure(pa.NotFound, "binding")
	}
	e := loadMember(ctx, s.db, key, factBindings, id, &x)
	if errors.Is(e, sql.ErrNoRows) {
		return pa.ExecutionBinding{}, failure(pa.NotFound, "binding")
	}
	return x, e
}
func (s *Store) Permission(ctx context.Context, key pa.BotKey, id string) (pa.PermissionOffer, error) {
	var x pa.PermissionOffer
	if id == "" {
		if _, e := loadHead(ctx, s.db, key); e != nil {
			return x, e
		}
		return x, failure(pa.NotFound, "permission")
	}
	e := loadMember(ctx, s.db, key, factPermissions, id, &x)
	if errors.Is(e, sql.ErrNoRows) {
		return pa.PermissionOffer{}, failure(pa.NotFound, "permission")
	}
	return x, e
}
func (s *Store) PendingTurns(ctx context.Context, key pa.BotKey) ([]pa.Turn, error) {
	a, err := load(ctx, s.db, key)
	if err != nil {
		return nil, err
	}
	out := []pa.Turn{}
	for _, t := range a.Turns {
		switch t.State {
		case pa.TurnAccepted, pa.TurnQueued, pa.TurnRunning, pa.TurnWaitingPermission, pa.TurnUnknown:
			out = append(out, t)
		}
	}
	order := map[string]int64{}
	for _, message := range a.Messages {
		order[message.ID] = message.Seq
	}
	sort.Slice(out, func(i, j int) bool {
		left, right := order[out[i].MessageID], order[out[j].MessageID]
		if left == right {
			return out[i].ID < out[j].ID
		}
		return left < right
	})
	return pa.OrderQueue(out), nil
}
func (s *Store) Messages(ctx context.Context, q app.HistoryQuery) (app.MessagePage, error) {
	if err := pa.CheckPage(q.PageSize, false); err != nil {
		return app.MessagePage{}, err
	}
	if q.BeforeSeq < 0 {
		return app.MessagePage{}, failure(pa.Invalid, "before_seq")
	}
	a, err := load(ctx, s.db, q.Key)
	if err != nil {
		return app.MessagePage{}, err
	}
	if a.Conversation.ID != q.ConversationID {
		return app.MessagePage{}, failure(pa.NotFound, "conversation")
	}
	out := app.MessagePage{Items: []pa.Message{}}
	for i := len(a.Messages) - 1; i >= 0; i-- {
		m := app.DisplayArtifactMessage(a.Messages[i], a.ArtifactTitles)
		if !ownChatTurn(a, m.TurnID) || withdrawnTurn(a.Turns[m.TurnID]) {
			continue
		}
		if q.BeforeSeq > 0 && m.Seq >= q.BeforeSeq {
			continue
		}
		if len(out.Items) == q.PageSize {
			out.HasMore = true
			break
		}
		if err = messageReactions(ctx, s.db, &m); err != nil {
			return app.MessagePage{}, err
		}
		out.Items = append(out.Items, m)
		out.NextBeforeSeq = m.Seq
	}
	return out, nil
}
func receipt(ctx context.Context, r reader, c pa.Command) (*pa.Receipt, error) {
	if _, err := pa.DecideReplay(c, nil); err != nil {
		return nil, err
	}
	var data []byte
	err := r.QueryRowContext(ctx, `SELECT data FROM project_assistant_receipts WHERE machine=? AND bot=? AND operation=? AND command_key=?`, c.Key.MachineID, c.Key.BotID, c.Operation, c.IdempotencyKey).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var x pa.Receipt
	if err = json.Unmarshal(data, &x); err != nil {
		return nil, err
	}
	_, err = pa.DecideReplay(c, &x)
	return &x, err
}
func (s *Store) Receipt(ctx context.Context, c pa.Command) (*pa.Receipt, error) {
	return receipt(ctx, s.db, c)
}

// SendReceipt reads one receipt and its turn in the same SQLite snapshot.
func (s *Store) SendReceipt(ctx context.Context, key pa.BotKey, conversation, id string) (pa.Receipt, error) {
	query := `SELECT r.data, json_extract(CAST(b.data AS TEXT), '$.Bot.project'), coalesce(` + factValueSQL(factTurns, "b", `json_extract(CAST(r.data AS TEXT), '$.resource_id')`) + `, '')
		FROM project_assistant_receipts r JOIN project_assistant_bots b USING (machine,bot)
		WHERE r.machine=? AND r.bot=? AND r.operation='send' AND r.command_key=?
		AND json_extract(CAST(b.data AS TEXT), '$.Conversation.id')=?`
	var raw, projectRaw, turnRaw []byte
	err := s.reader.QueryRowContext(ctx, query, key.MachineID, key.BotID, id, conversation).Scan(&raw, &projectRaw, &turnRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return pa.Receipt{}, failure(pa.NotFound, "send_receipt")
	}
	if err != nil {
		return pa.Receipt{}, err
	}
	var result pa.Receipt
	if err := json.Unmarshal(raw, &result); err != nil {
		return pa.Receipt{}, err
	}
	if result.Command.Key != key || result.Command.Operation != pa.SendOperation || result.Command.IdempotencyKey != id {
		return pa.Receipt{}, failure(pa.Invalid, "send_receipt")
	}
	var project pa.ProjectScope
	if err := json.Unmarshal(projectRaw, &project); err != nil {
		return pa.Receipt{}, err
	}
	var turn pa.Turn
	if len(turnRaw) == 0 || json.Unmarshal(turnRaw, &turn) != nil || turn.ID != result.ResourceID ||
		turn.IdempotencyKey != id || turn.Fence.Key != key || turn.Fence.ConversationID != conversation || turn.Fence.Project != project ||
		(turn.Origin != pa.UserOrigin && turn.Origin != "") {
		return pa.Receipt{}, failure(pa.OutcomeUnknown, "send_receipt_turn")
	}
	// The identified user turn proves admission even when native execution ended uncertainly.
	result.State = pa.EffectAccepted
	return result, nil
}

func writeReceipt(ctx context.Context, tx *sql.Tx, r pa.Receipt) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO project_assistant_receipts(machine,bot,operation,command_key,receipt_id,data) VALUES(?,?,?,?,?,?)`, r.Command.Key.MachineID, r.Command.Key.BotID, r.Command.Operation, r.Command.IdempotencyKey, r.ID, data)
	return err
}
func persist(ctx context.Context, tx *sql.Tx, a aggregate, expected int64) error {
	if expected == 0 {
		data, err := json.Marshal(a)
		if err != nil {
			return err
		}
		facts, err := encodeFacts(a)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO project_assistant_bots(machine,bot,version,data,peer_requests_in_main) VALUES(?,?,?,?,?)`, a.Bot.Key.MachineID, a.Bot.Key.BotID, a.Bot.Version, data, defaultPeerRequestsInMain(a)); err != nil {
			return err
		}
		if err = persistFacts(ctx, tx, a.Bot.Key, facts, true); err != nil {
			return err
		}
		return appendRosterChange(ctx, tx, a, false)
	}
	if err := persistHead(ctx, tx, a, expected); err != nil {
		return err
	}
	if a.dirtyFacts != nil && a.loadedFacts != nil {
		return persistDirtyFacts(ctx, tx, a)
	}
	facts, err := encodeFacts(a)
	if err != nil {
		return err
	}
	if a.loadedFacts != nil {
		return persistFactsWithStored(ctx, tx, a.Bot.Key, facts, a.loadedFacts)
	}
	return persistFacts(ctx, tx, a.Bot.Key, facts, false)
}

// appendEvents appends a commit's events, then deletes the process of the
// turn that stopped being active in it (process_retention.go).
func appendEvents(ctx context.Context, tx *sql.Tx, a *aggregate, events []pa.Event, result *pa.Receipt, wasActive string) error {
	for _, event := range events {
		seq, err := appendEvent(ctx, tx, *a, event)
		if err != nil {
			return err
		}
		result.EventSeq = seq
		rememberRosterTrace(a, event)
	}
	if wasActive == a.Conversation.ActiveTurnID {
		return nil
	}
	return dropTurnProcess(ctx, tx, a.Bot.Key, wasActive)
}

func (s *Store) Commit(ctx context.Context, m app.Mutation) (pa.Receipt, error) {
	unlock := s.lock(m.Command.Key)
	defer unlock()
	return s.commit(ctx, m)
}
func (s *Store) commit(ctx context.Context, m app.Mutation) (pa.Receipt, error) {
	return s.commitWith(ctx, m, nil)
}

// commitWith is commit with extra writes in the same transaction, run after
// the aggregate is persisted and before the transaction commits. extra is
// not called when the command was already committed (a replay).
func (s *Store) commitWith(ctx context.Context, m app.Mutation, extra func(context.Context, *sql.Tx, aggregate) error) (pa.Receipt, error) {
	ctx = captureChatChanges(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return pa.Receipt{}, err
	}
	defer tx.Rollback()
	prior, err := receipt(ctx, tx, m.Command)
	if err != nil {
		return pa.Receipt{}, err
	}
	if prior != nil {
		return *prior, nil
	}
	if extra == nil && isEventOnlyMutation(m) {
		return s.commitEventOnly(ctx, tx, m)
	}
	a, err := load(ctx, tx, m.Command.Key)
	if m.ExpectedVersion == 0 {
		if err == nil {
			return pa.Receipt{}, failure(pa.StaleVersion, "bot")
		}
		if pa.Code(err) != pa.NotFound {
			return pa.Receipt{}, err
		}
		if m.Bot == nil || m.Conversation == nil || m.Command.Operation != pa.CreateOperation {
			return pa.Receipt{}, failure(pa.Invalid, "create")
		}
		a = aggregate{Turns: map[string]pa.Turn{}, Bindings: map[string]pa.ExecutionBinding{}, Permissions: map[string]pa.PermissionOffer{}, WorkLinks: map[string]pa.WorkLink{}, Entries: map[string]pa.MemoryEntry{}, ReadCursors: map[string]pa.ReadCursor{}}
	} else {
		if err != nil {
			return pa.Receipt{}, err
		}
		if a.Bot.Version != m.ExpectedVersion {
			return pa.Receipt{}, failure(pa.StaleVersion, "bot")
		}
	}
	if err = syncBackgroundMemory(ctx, tx, &a, m); err != nil {
		return pa.Receipt{}, err
	}
	previousBackgroundTurn := a.backgroundTurnState()
	wasActive := a.Conversation.ActiveTurnID
	completed := !m.QuietCompletion && m.Turn != nil && pa.NotifiableCompletion(a.Bot, *m.Turn) && a.Turns[m.Turn.ID].State != pa.TurnSucceeded
	closeDecisionsThePersonAnswered(a, &m)
	opened := append(newlyPendingPermissions(a, m), newlyClosedPermissions(a, m)...)
	if err = applyCommitMutation(&a, m); err != nil {
		return pa.Receipt{}, err
	}
	if err = dropInterruptedBackgroundTasks(ctx, tx, m.Turn); err != nil {
		return pa.Receipt{}, err
	}
	if err = applyArtifactTitle(&a, m); err != nil {
		return pa.Receipt{}, err
	}
	if err = applyLibraryDeletion(&a, m); err != nil {
		return pa.Receipt{}, err
	}
	if err = applyRoutines(ctx, tx, a, m); err != nil {
		return pa.Receipt{}, err
	}
	if err = applyAgentRest(ctx, tx, a, m); err != nil {
		return pa.Receipt{}, err
	}
	if m.StartFreshSession {
		if err = withdrawDraftForNewSession(ctx, tx, a.Bot.Key); err != nil {
			return pa.Receipt{}, err
		}
	}
	if err = settleHandoffInput(ctx, tx, m.Turn); err != nil {
		return pa.Receipt{}, err
	}
	if err = validateAggregate(a); err != nil {
		return pa.Receipt{}, err
	}
	result, err := prepareReceipt(m)
	if err != nil {
		return pa.Receipt{}, err
	}
	syncMessageEvents(a, m.Events)
	if err = appendEvents(ctx, tx, &a, m.Events, &result, wasActive); err != nil {
		return pa.Receipt{}, err
	}
	if completed {
		a.Completion = &pa.BotCompletion{TurnID: m.Turn.ID, ConversationID: m.Turn.Fence.ConversationID}
	}
	if err = s.tellPerson(ctx, tx, a, a.addressed); err != nil {
		return pa.Receipt{}, err
	}
	if s.DecisionIntent != nil {
		for _, offer := range opened {
			if err = s.DecisionIntent(ctx, tx, a.Bot, a.Conversation.ID, offer); err != nil {
				return pa.Receipt{}, err
			}
		}
	}
	if err = applyLeadDesignation(ctx, tx, a, m.DesignateLead); err != nil {
		return pa.Receipt{}, err
	}
	if err = persist(ctx, tx, a, m.ExpectedVersion); err != nil {
		return pa.Receipt{}, err
	}
	if err = projectBackgroundTurn(ctx, tx, a, m, previousBackgroundTurn); err != nil {
		return pa.Receipt{}, err
	}
	if err = writeReceipt(ctx, tx, result); err != nil {
		return pa.Receipt{}, err
	}
	if extra != nil {
		if err = extra(ctx, tx, a); err != nil {
			return pa.Receipt{}, err
		}
	}
	if err = s.commitRoster(ctx, tx, m.Command.Key.MachineID); err != nil {
		return pa.Receipt{}, err
	}
	return result, nil
}
func validEffect(s pa.EffectState) bool {
	switch s {
	case pa.EffectAccepted, pa.EffectExecuting, pa.EffectUnknown, pa.EffectDelivered, pa.EffectObserved, pa.EffectRead, pa.EffectFailed:
		return true
	}
	return false
}
func applyMutation(a *aggregate, m app.Mutation) error {
	if m.Bot != nil {
		b := *m.Bot
		if b.Key != m.Command.Key {
			return failure(pa.ScopeDenied, "bot")
		}
		if m.ExpectedVersion > 0 && (b.Project != a.Bot.Project || b.ConversationID != a.Bot.ConversationID) {
			return failure(pa.ScopeDenied, "immutable_bot")
		}
		if m.ExpectedVersion > 0 && (!b.CreatedAt.Equal(a.Bot.CreatedAt) || b.Instructions.Revision < a.Bot.Instructions.Revision || (b.Instructions != a.Bot.Instructions || b.Agent != a.Bot.Agent) && b.Instructions.Revision <= a.Bot.Instructions.Revision) {
			return failure(pa.StaleVersion, "bot_instructions")
		}
		if m.ExpectedVersion > 0 && b.Agent != a.Bot.Agent {
			for id, binding := range a.Bindings {
				if binding.Agent == a.Bot.Agent && binding.PrimarySupersededAt == 0 {
					binding.PrimarySupersededAt = b.Instructions.Revision
					a.Bindings[id] = binding
				}
			}
		}
		b.SettingsVersion = a.Bot.SettingsVersion
		previous, proposed := a.Bot, b
		previous.Version, proposed.Version = 0, 0
		previous.UpdatedAt, proposed.UpdatedAt = time.Time{}, time.Time{}
		if m.ExpectedVersion > 0 && !reflect.DeepEqual(previous, proposed) {
			b.SettingsVersion = max(1, a.Bot.SettingsVersion) + 1
		}
		a.Bot = b
	}
	a.Bot.Version = m.ExpectedVersion + 1
	if m.Conversation != nil {
		if m.ExpectedVersion > 0 && m.Conversation.ID != a.Conversation.ID {
			return failure(pa.ScopeDenied, "conversation")
		}
		if m.Conversation.Generation < a.Conversation.Generation || m.Conversation.LastMessageSeq < a.Conversation.LastMessageSeq {
			return failure(pa.StaleGeneration, "conversation")
		}
		if m.ExpectedVersion > 0 && m.Conversation.BindingID != a.Conversation.BindingID && m.Conversation.Generation <= a.Conversation.Generation {
			return failure(pa.StaleGeneration, "binding_generation")
		}
		if m.Conversation.SessionResetGeneration < a.Conversation.SessionResetGeneration ||
			m.Conversation.SessionResetGeneration > m.Conversation.Generation ||
			m.Conversation.SessionResetAfter < a.Conversation.SessionResetAfter ||
			m.Conversation.SessionResetAfter > m.Conversation.LastMessageSeq {
			return failure(pa.StaleGeneration, "session_boundary")
		}
		a.Conversation = *m.Conversation
	}
	if a.Memory.Revision == 0 {
		a.Memory = pa.MemoryRevision{Key: a.Bot.Key, Project: a.Bot.Project, Revision: 1}
	}
	if m.Binding != nil {
		b := *m.Binding
		old, exists := a.Bindings[b.Fence.BindingID]
		if b.PrimarySupersededAt != 0 && (!exists || b.PrimarySupersededAt != old.PrimarySupersededAt) {
			return failure(pa.ScopeDenied, "binding_primary_history")
		}
		if exists {
			b.PrimarySupersededAt = old.PrimarySupersededAt
		}
		if old, ok := a.Bindings[b.Fence.BindingID]; ok && (old.Fence != b.Fence || old.Agent != b.Agent || old.SessionSlot != b.SessionSlot || old.Revoked && !b.Revoked) {
			return failure(pa.StaleGeneration, "binding")
		}
		a.Bindings[b.Fence.BindingID] = b
	}
	for _, id := range m.AcknowledgeUnknown {
		t, ok := a.Turns[id]
		if !ok || t.State != pa.TurnUnknown || t.Fence.ConversationID != a.Conversation.ID || a.Conversation.ActiveTurnID == id {
			return failure(pa.StaleVersion, "inspect_interrupted_turn")
		}
		a.Turns[id] = t.AcknowledgeUnknown()
	}
	previous := turnStateBefore(*a, m.Turn)
	if m.Turn != nil {
		if err := applyTurnMutation(a, m, *m.Turn); err != nil {
			return err
		}
	}
	if msg := m.QueuedMessageEdit; msg != nil {
		t := a.Turns[msg.TurnID]
		if m.Command.Operation != pa.QueueEditOperation || m.Turn == nil || m.Turn.ID != t.ID ||
			t.State != pa.TurnQueued || t.QueueEditID != "" || msg.ID != t.MessageID || msg.Kind != pa.UserMessage ||
			msg.Seq < 1 || msg.Seq > int64(len(a.Messages)) {
			return failure(pa.ScopeDenied, "queued_message")
		}
		old := a.Messages[msg.Seq-1]
		old.Text = msg.Text
		if !reflect.DeepEqual(old, *msg) {
			return failure(pa.ScopeDenied, "queued_message")
		}
		a.Messages[msg.Seq-1] = *msg
	}
	if err := appendMessages(a, m, previous); err != nil {
		return err
	}
	a.Conversation.LastMessageSeq = int64(len(a.Messages))
	for _, p := range m.Permissions {
		// Only a pending offer changes state, except that an answer recorded as
		// unknown before its native write becomes resolved once delivered.
		delivered := func(old pa.PermissionOffer) bool {
			return old.State == pa.PermissionUnknown && p.State == pa.PermissionResolved && old.SelectedOptionID == p.SelectedOptionID
		}
		if old, ok := a.Permissions[p.ID]; ok && (old.Fence != p.Fence || old.TurnID != p.TurnID || old.NativeRequestID != p.NativeRequestID || !reflect.DeepEqual(old.Options, p.Options) || old.State != pa.PermissionPending && old.State != p.State && !delivered(old)) {
			return failure(pa.StaleVersion, "permission")
		}
		a.Permissions[p.ID] = p
	}
	for _, w := range m.WorkLinks {
		if old, ok := a.WorkLinks[w.ID]; ok && (old.Fence != w.Fence || old.TurnID != w.TurnID || old.TaskID != w.TaskID) {
			return failure(pa.ScopeDenied, "work")
		}
		// WorkLink is a projection of trusted application/broker facts, not
		// an authorization to replay the dispatch. Later evidence may resolve
		// an unknown result or attach a Board link. The original command's
		// unknown receipt remains immutable and is still checked before this
		// mutation; scope, task ownership and aggregate CAS remain enforced.
		a.WorkLinks[w.ID] = w
	}
	// Memory changes require the provenance-aware Save/Forget entry points.
	if m.Memory != nil && !reflect.DeepEqual(*m.Memory, a.Memory) {
		return failure(pa.Invalid, "use_memory_port")
	}
	return nil
}
func validateStoredBotSettings(b pa.Bot) error {
	if b.BackgroundThreads < 0 || b.BackgroundThreads > pa.MaxBackgroundThreads {
		return failure(pa.Invalid, "background_threads")
	}
	if err := pa.ValidateRuntimeSettings(b.RuntimeSettings); err != nil {
		return err
	}
	if b.Notify != "" && b.Notify != "on" && b.Notify != "off" {
		return failure(pa.Invalid, "notify")
	}
	if b.WorkReview != "" && b.WorkReview != "on" && b.WorkReview != "off" {
		return failure(pa.Invalid, "work_review")
	}
	if !b.ReplyInput.Valid() {
		return failure(pa.Invalid, "reply_input")
	}
	return nil
}

func applyTurnMutation(a *aggregate, m app.Mutation, t pa.Turn) error {
	// A rollback can leave a newer reason in storage. Validate new values
	// only, so touching this turn or another one can preserve old data.
	old, exists := a.Turns[t.ID]
	if t.SteerFallback != old.SteerFallback && (!t.SteerFallback.Valid() || t.SteerFallback != "" && t.State != pa.TurnQueued) {
		return failure(pa.Invalid, "steer_fallback")
	}
	if exists {
		if old.Origin != t.Origin || old.ExchangeID != t.ExchangeID || old.Hops != t.Hops {
			return failure(pa.ScopeDenied, "turn_origin")
		}
		if m.Command.Operation == pa.QueueEditOperation {
			if t.State != pa.TurnQueued || old.State != pa.TurnQueued || old.StartedAt != nil ||
				(old.QueueEditID == "") == (t.QueueEditID == "") {
				return failure(pa.StaleVersion, "queue_edit")
			}
		} else if t.State == pa.TurnQueued && t.QueueEditID != old.QueueEditID ||
			t.State != pa.TurnQueued && t.QueueEditID != "" ||
			old.QueueEditID != "" && (t.State == pa.TurnRunning || t.State == pa.TurnSucceeded) {
			return failure(pa.StaleVersion, "queue_edit")
		}
		if err := checkAttemptAppend(old, t); err != nil {
			return err
		}
		capture := old.State == pa.TurnQueued && t.State == pa.TurnRunning
		switching := old.State == pa.TurnRunning && t.State == pa.TurnRunning && pa.SafeAttemptClosed(old) && len(t.Attempts) == len(old.Attempts)+1 && t.Attempts[len(t.Attempts)-1].Stage == pa.AttemptOpening
		if old.Fence.Key != t.Fence.Key || old.Fence.Project != t.Fence.Project || old.Fence.ConversationID != t.Fence.ConversationID || old.MessageID != t.MessageID || old.RoutineRunID != t.RoutineRunID || old.IdempotencyKey != t.IdempotencyKey || !capture && ((!switching && old.Fence != t.Fence) || old.Instructions != t.Instructions || old.MemoryRevision != t.MemoryRevision) {
			return failure(pa.ScopeDenied, "turn_snapshot")
		}
		if (capture || switching) && (t.Fence.BindingID != a.Conversation.BindingID || t.Fence.Generation != a.Conversation.Generation || t.Instructions != a.Bot.Instructions || t.MemoryRevision != a.Memory.Revision) {
			return failure(pa.ContextStale, "turn_capture")
		}
		retryNotStarted := m.RoutineNotStarted && m.RoutineRun != nil && m.RoutineRun.ID == t.RoutineRunID && old.State == pa.TurnRunning && t.State == pa.TurnQueued && m.RoutineRun.NotStartedProved && m.RoutineRun.State == pa.TurnQueued && len(old.Attempts) == 0
		routineRetry := old.State == pa.TurnRunning && t.State == pa.TurnQueued
		restart := (old.State == pa.TurnRunning || old.State == pa.TurnWaitingPermission) && pa.RestartRecoveryQueued(t) && t.RestartAttempts == old.RestartAttempts+1 && a.Conversation.ActiveTurnID == ""
		if !pa.TurnMoveAllowed(old, t) || routineRetry && !retryNotStarted && !restart ||
			(t.RestartAttempts != old.RestartAttempts || t.RestartFrom != old.RestartFrom) && !restart || restart && t.RestartFrom != old.Fence {
			return failure(pa.StaleVersion, "turn_state")
		}
		// The running turn may end while the agent answers a steer, so a
		// joined turn names any turn of this conversation that started.
		joined := old.State == pa.TurnQueued && t.State == pa.TurnSucceeded
		target, found := a.Turns[t.JoinedTurnID]
		if joined && (t.JoinedTurnID == t.ID || !found || target.StartedAt == nil || target.Fence.ConversationID != t.Fence.ConversationID) || !joined && t.JoinedTurnID != old.JoinedTurnID {
			return failure(pa.ScopeDenied, "turn_joined")
		}
	} else if t.RestartAttempts != 0 || t.RestartFrom != (pa.Fence{}) {
		return failure(pa.Invalid, "restart_attempts")
	}
	a.Turns[t.ID] = t
	return nil
}

func validateAggregate(a aggregate) error {
	if a.BackgroundOwner != nil && (a.BackgroundOwner.MachineID != a.Bot.Key.MachineID ||
		*a.BackgroundOwner == a.Bot.Key || a.BackgroundOwner.BotID == "" || !a.Bot.Hidden || a.Bot.ManageTeam) {
		return failure(pa.ScopeDenied, "background_owner")
	}
	for id, t := range a.ArtifactTitles {
		if id != t.ArtifactID || !pa.ArtifactTitle(t.Title) || t.Version < 2 {
			return failure(pa.Invalid, "artifact_title")
		}
		found := false
		for i := len(a.Messages) - 1; i >= 0; i-- {
			o := a.Messages[i].Output
			if o != nil && o.ArtifactID == id {
				found = o.ID == t.OutputID
				break
			}
		}
		if !found {
			return failure(pa.ScopeDenied, "artifact_title")
		}
	}
	b := a.Bot
	if err := validateStoredBotSettings(b); err != nil {
		return err
	}
	if b.Key.MachineID == "" || b.Key.BotID == "" || b.Project.MachineID != b.Key.MachineID || b.ConversationID == "" || b.Version < 1 {
		return failure(pa.Invalid, "bot")
	}
	if err := pa.ValidateCreate(pa.CreateBot{Target: pa.ProjectSelection{MachineID: b.Key.MachineID, ProjectID: b.Project.ProjectID}, Name: b.Name, Appearance: b.Appearance, Agent: b.Agent, PermissionPolicy: b.PermissionPolicy, Mode: b.Mode, FallbackAgents: b.FallbackAgents.Agents(), Instructions: b.Instructions.Text}, pa.ProjectResolution{Scope: b.Project, Directory: "host-resolved", Current: true, Available: true}); err != nil {
		return err
	}
	if len(b.FallbackSteps.Steps()) > 0 && len(b.FallbackAgents.Agents()) > 0 {
		return failure(pa.Invalid, "fallback_conflict")
	}
	if err := pa.ValidateFallbackSteps(pa.FallbackStep{Agent: b.Agent, LoginProfile: b.LoginProfile}, b.FallbackSteps.Steps()); err != nil {
		return err
	}
	if b.Instructions.Revision < 1 {
		return failure(pa.Invalid, "instructions_revision")
	}
	if err := pa.ValidateCreatedBy(b); err != nil {
		return err
	}
	c := a.Conversation
	if c.Key != b.Key || c.ID != b.ConversationID || c.Generation < 0 || c.LastMessageSeq != int64(len(a.Messages)) {
		return failure(pa.ScopeDenied, "conversation")
	}
	if (c.Generation == 0) != (c.BindingID == "") {
		return failure(pa.Invalid, "generation")
	}
	check := func(f pa.Fence) error {
		if f.Key != b.Key || f.Project != b.Project || f.ConversationID != c.ID {
			return failure(pa.ScopeDenied, "fact")
		}
		if f.Generation < 0 || f.Generation > c.Generation {
			return failure(pa.StaleGeneration, "fact")
		}
		if f.BindingID == "" {
			if f.Generation != 0 {
				return failure(pa.Invalid, "binding")
			}
			return nil
		}
		binding, ok := a.Bindings[f.BindingID]
		if !ok || binding.Fence != f {
			return failure(pa.ScopeDenied, "binding")
		}
		return nil
	}
	if c.MainBindingID != "" {
		main, ok := a.Bindings[c.MainBindingID]
		if !ok || main.SessionSlot != "" {
			return failure(pa.ScopeDenied, "main_binding")
		}
	}
	if c.BindingID != "" {
		binding, ok := a.Bindings[c.BindingID]
		if !ok || binding.Fence.Generation != c.Generation {
			return failure(pa.StaleGeneration, "current_binding")
		}
	}
	for id, binding := range a.Bindings {
		if binding.PrimarySupersededAt != 0 && (binding.PrimarySupersededAt <= binding.InstructionRevision || binding.PrimarySupersededAt > b.Instructions.Revision) {
			return failure(pa.ScopeDenied, "binding_primary_history")
		}
		if binding.Agent != b.Agent {
			qualified := binding.PrimarySupersededAt != 0
			for _, turn := range a.Turns {
				for _, fact := range turn.Attempts {
					if fact.Agent == binding.Agent && fact.Fence == binding.Fence {
						qualified = true
					}
				}
			}
			if !qualified {
				return failure(pa.ScopeDenied, "binding_attempt")
			}
		}
		f := binding.Fence
		if id == "" || id != f.BindingID || !binding.Agent.Valid() || f.Generation < 1 || binding.MemoryRevision < 1 || binding.MemoryRevision > a.Memory.Revision || binding.InstructionRevision < 1 || binding.InstructionRevision > b.Instructions.Revision || binding.ForgottenThrough < 0 || binding.ForgottenThrough > binding.MemoryRevision {
			return failure(pa.Invalid, "binding")
		}
		if err := check(f); err != nil {
			return err
		}
	}
	for id, t := range a.Turns {
		if err := pa.ValidateRoomTurn(t); err != nil {
			return err
		}
		if err := pa.ValidateTurnOrigin(t); err != nil {
			return err
		}
		if err := validateQueuedInput(t); err != nil {
			return err
		}
		// Send now can join an existing conversation without its own snapshot.
		steerUnknown := t.State == pa.TurnUnknown && t.StartedAt == nil && t.Failure != nil && t.Failure.Field == pa.SteerUnknownField
		queued := t.State == pa.TurnQueued || t.State == pa.TurnAccepted || t.State == pa.TurnCancelled || t.State == pa.TurnFailed || t.JoinedTurnID != "" || steerUnknown
		if id == "" || id != t.ID || t.MessageID == "" || t.IdempotencyKey == "" || t.MemoryRevision < 0 || t.MemoryRevision > a.Memory.Revision || !queued && (t.MemoryRevision < 1 || t.Instructions.Revision < 1) {
			return failure(pa.Invalid, "turn")
		}
		if err := check(t.Fence); err != nil {
			return err
		}
		if err := checkAttemptFacts(t); err != nil {
			return err
		}
		for _, fact := range t.Attempts {
			if err := check(fact.Fence); err != nil {
				return err
			}
			binding := a.Bindings[fact.Fence.BindingID]
			if binding.Agent != fact.Agent || fact.Fence.Generation > t.Fence.Generation {
				return failure(pa.ScopeDenied, "attempt_binding")
			}
		}

		switch t.State {
		case pa.TurnAccepted, pa.TurnQueued, pa.TurnRunning, pa.TurnWaitingPermission,
			pa.TurnSucceeded, pa.TurnFailed, pa.TurnCancelled, pa.TurnUnknown:
		default:
			return failure(pa.Invalid, "turn_state")
		}
	}
	if c.ActiveTurnID != "" {
		t, ok := a.Turns[c.ActiveTurnID]
		if !ok || t.Fence.BindingID != c.BindingID || t.Fence.Generation != c.Generation {
			return failure(pa.ScopeDenied, "active_turn")
		}
	}
	ids := map[string]bool{}
	messageFacts := map[string]pa.Message{}
	inputOwners := map[string]bool{}
	for i, msg := range a.Messages {
		if len(msg.Reactions) != 0 {
			return failure(pa.Invalid, "reaction_journal_metadata")
		}
		if msg.Exchange != nil {
			x := msg.Exchange
			self := pa.ExchangeEndpoint{Key: b.Key, ConversationID: c.ID}
			worker := a.BackgroundOwner != nil && *a.BackgroundOwner == x.Target.Key &&
				(x.Recipient() == self || x.FollowUpWorkerTurn(a.Turns[msg.TurnID]))
			if x.ParticipantProject(b.Key) != b.Project || x.Source != self && x.Target != self && !worker || x.Source.Key == x.Target.Key {
				return failure(pa.ScopeDenied, "exchange_projection")
			}
		}
		if msg.ID == "" || ids[msg.ID] || msg.Seq != int64(i+1) {
			return failure(pa.Invalid, "message")
		}
		if msg.QuoteMessageID != "" && !ids[msg.QuoteMessageID] {
			return failure(pa.ScopeDenied, "quote")
		}
		ids[msg.ID] = true
		messageFacts[msg.ID] = msg
		if err := check(msg.Fence); err != nil {
			return err
		}
		if msg.TurnID != "" {
			t, ok := a.Turns[msg.TurnID]
			if !ok || t.Fence.Key != msg.Fence.Key || t.Fence.Project != msg.Fence.Project || t.Fence.ConversationID != msg.Fence.ConversationID || (msg.Kind != pa.UserMessage && t.MessageID != msg.ID && !t.HasExecutionFence(msg.Fence)) || msg.Fence.Generation > t.Fence.Generation {
				return failure(pa.ScopeDenied, "message_turn")
			}
		}
		switch msg.Kind {
		case pa.UserMessage, pa.AssistantMessage, pa.WorkMessage, pa.NoticeMessage:
		default:
			return failure(pa.Invalid, "message_kind")
		}
		for _, file := range msg.Files {
			if msg.Kind != pa.UserMessage || inputOwners[file.ID] {
				return failure(pa.ScopeDenied, "input_owner")
			}
			inputOwners[file.ID] = true
			if err := pa.ValidateInput(file); err != nil {
				return err
			}
		}
		if err := pa.ValidateInputSend(msg.Text, msg.Attachments, inputIDs(msg.Files)); err != nil {
			return err
		}
		if msg.Output != nil {
			if msg.Kind != pa.AssistantMessage {
				return failure(pa.ScopeDenied, "output_message")
			}
			if err := pa.ValidateOutput(*msg.Output); err != nil {
				return err
			}
		}
	}
	for _, t := range a.Turns {
		message, ok := messageFacts[t.MessageID]
		// A turn runs a person's message, or Clawdline's own resume notice
		// after a restart cut the previous turn off.
		if !ok || message.Kind != pa.UserMessage && message.Kind != pa.NoticeMessage || message.TurnID != t.ID {
			return failure(pa.ScopeDenied, "turn_message")
		}
	}
	if sample := c.ContextUsage; sample != (pa.ContextSample{}) {
		t, ok := a.Turns[sample.TurnID]
		if !ok || t.State != pa.TurnSucceeded || t.Room != nil || t.Fence.BindingID != sample.BindingID ||
			t.Fence.Generation != sample.Generation || t.MemoryRevision != sample.MemoryRevision ||
			sample.UsedTokens < 0 || sample.WindowTokens <= 0 {
			return failure(pa.Invalid, "context_usage")
		}
	}
	for id, p := range a.Permissions {
		if id == "" || id != p.ID || p.NativeRequestID == "" {
			return failure(pa.Invalid, "permission")
		}
		switch p.State {
		case pa.PermissionPending, pa.PermissionResolved, pa.PermissionExpired, pa.PermissionCancelled, pa.PermissionUnknown:
		default:
			return failure(pa.Invalid, "permission_state")
		}
		options := map[string]bool{}
		for _, option := range p.Options {
			if option.ID == "" || options[option.ID] {
				return failure(pa.Invalid, "permission_option")
			}
			options[option.ID] = true
		}
		if p.SelectedOptionID != "" && !options[p.SelectedOptionID] {
			return failure(pa.Invalid, "permission_selection")
		}
		if err := check(p.Fence); err != nil {
			return err
		}
		// A decision offer belongs to the chat, not to a turn: a peer
		// request's question is raised by a hidden worker's turn.
		if p.Kind == pa.DecisionOfferKind {
			if p.TurnID != "" || p.Decision == nil {
				return failure(pa.Invalid, "decision_offer")
			}
			continue
		}
		t, ok := a.Turns[p.TurnID]
		if !ok || !t.HasExecutionFence(p.Fence) || p.State == pa.PermissionPending && p.Fence != t.Fence {
			return failure(pa.ScopeDenied, "permission_turn")
		}
	}
	for id, w := range a.WorkLinks {
		if id == "" || id != w.ID || w.TaskID == "" {
			return failure(pa.Invalid, "work")
		}
		switch w.State {
		case pa.WorkAccepted, pa.WorkWaitingForPerson, pa.WorkAwaitingDispatcher, pa.WorkExecuting, pa.WorkFailed, pa.WorkCompleted, pa.WorkLanded, pa.WorkUnknown:
		default:
			return failure(pa.Invalid, "work_state")
		}
		if err := check(w.Fence); err != nil {
			return err
		}
		t, ok := a.Turns[w.TurnID]
		if !ok || !t.HasExecutionFence(w.Fence) {
			return failure(pa.ScopeDenied, "work_turn")
		}
		if w.ResultMessageID != "" && !ids[w.ResultMessageID] {
			return failure(pa.ScopeDenied, "work_message")
		}
	}
	if a.Memory.Key != b.Key || a.Memory.Project != b.Project {
		return failure(pa.ScopeDenied, "memory")
	}
	forgotten := map[string]bool{}
	for _, id := range a.Memory.ForgottenSourceIDs {
		if strings.TrimSpace(id) == "" || forgotten[id] {
			return failure(pa.Invalid, "memory_tombstone")
		}
		forgotten[id] = true
	}
	if err := pa.CheckContext(pa.ContextSnapshot{Memory: a.Memory, ProvenanceComplete: true}, a.Memory); err != nil {
		return err
	}
	for id, entry := range a.Entries {
		if err := pa.ValidateMemoryContent(entry); err != nil {
			return err
		}
		if id != entry.ID || entry.Key != b.Key || entry.Project != b.Project || entry.Revision < 1 || entry.Revision > a.Memory.Revision {
			return failure(pa.ScopeDenied, "memory_entry")
		}
		for _, source := range entry.Sources {
			if source.ID == "" || source.Key != b.Key || source.Project != b.Project || source.Revision < 1 || source.Revision > entry.Revision {
				return failure(pa.ScopeDenied, "memory_source")
			}
		}
		if !entry.Forgotten && contains(a.Memory.ForgottenSourceIDs, id) {
			return failure(pa.ContextStale, "forgotten_entry")
		}
		if !entry.Forgotten {
			if err := pa.CheckContext(pa.ContextSnapshot{Memory: a.Memory, Text: entry.Text, Sources: entry.Sources, ProvenanceComplete: true}, a.Memory); err != nil {
				return err
			}
		}
	}
	for id, r := range a.ReadCursors {
		if id != r.ReaderID || r.Key != b.Key || r.ConversationID != c.ID || r.ReaderID == "" || r.MessageSeq < 0 || r.MessageSeq > c.LastMessageSeq {
			return failure(pa.ScopeDenied, "read_cursor")
		}
	}
	return nil
}

type listCursor struct{ Machine, Query, LastMachine, LastBot string }

func (s *Store) List(ctx context.Context, q pa.ListBots) (pa.BotPage, error) {
	return s.ListForReader(ctx, q, "")
}

// ListForReader selects host-authenticated reader state. An empty reader gives
// no unread projection and never consults another reader's cursor.
func (s *Store) ListForReader(ctx context.Context, q pa.ListBots, readerID string) (pa.BotPage, error) {
	out := pa.BotPage{Items: []pa.BotSummary{}, Sources: []pa.SourceStatus{}}
	if err := pa.CheckPage(q.PageSize, false); err != nil {
		return out, err
	}
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	cursor := listCursor{Machine: q.MachineID, Query: q.Query}
	if q.Cursor != "" {
		raw, e := base64.RawURLEncoding.DecodeString(q.Cursor)
		if e != nil {
			return out, failure(pa.CursorExpired, "list_cursor")
		}
		if e = json.Unmarshal(raw, &cursor); e != nil || cursor.Machine != q.MachineID || cursor.Query != q.Query {
			return out, failure(pa.CursorExpired, "list_cursor")
		}
		var n int
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_bots WHERE machine=? AND bot=?`, cursor.LastMachine, cursor.LastBot).Scan(&n); e != nil {
			return out, e
		}
		if n != 1 {
			return out, failure(pa.CursorExpired, "list_cursor")
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT machine,bot,data FROM project_assistant_bots WHERE (?='' OR machine=?) AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL AND (machine>? OR (machine=? AND bot>?)) ORDER BY machine,bot`, q.MachineID, q.MachineID, cursor.LastMachine, cursor.LastMachine, cursor.LastBot)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	heads := make([]aggregate, 0, min(q.PageSize, 32))
	queryLower := strings.ToLower(q.Query)
	for rows.Next() {
		var machine, id string
		var raw []byte
		if err = rows.Scan(&machine, &id, &raw); err != nil {
			return out, err
		}
		a, err := decodeHead(raw)
		if err != nil {
			return out, err
		}
		if queryLower != "" && !strings.Contains(strings.ToLower(a.Bot.Name), queryLower) {
			continue
		}
		if len(heads) == q.PageSize {
			last := heads[len(heads)-1].Bot.Key
			cursor.LastMachine = last.MachineID
			cursor.LastBot = last.BotID
			raw, _ = json.Marshal(cursor)
			out.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		heads = append(heads, a)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	for i := range heads {
		item, err := projectListSummary(ctx, tx, heads[i], readerID)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	background, err := activeBackground(ctx, tx, q.MachineID)
	if err != nil {
		return out, err
	}
	commands, err := runningCommandsOn(ctx, tx, q.MachineID)
	if err != nil {
		return out, err
	}
	for i := range out.Items {
		addRosterBackground(&out.Items[i], background[out.Items[i].Bot.Key])
		addRosterCommands(&out.Items[i], commands[out.Items[i].Bot.Key])
	}
	return out, tx.Commit()
}

func applyLatestMessage(out *pa.BotSummary, msg pa.Message) {
	out.LatestMessage = msg.Text
	out.LatestMessageKind = msg.Kind
	out.LatestMessageNotice = nil
	if msg.Kind == pa.NoticeMessage && msg.Notice != nil && msg.Notice.Key == pa.NoticeCompacted {
		out.LatestMessageNotice = msg.Notice
	}
	if out.LatestMessage == "" {
		for i, file := range msg.Files {
			if i > 0 {
				out.LatestMessage += " · "
			}
			out.LatestMessage += file.Name
		}
	}
	out.ActivityAt = msg.At
}

func loadListSummaryFacts(ctx context.Context, tx *sql.Tx, key pa.BotKey, a *aggregate) error {
	a.Turns = map[string]pa.Turn{}
	a.Permissions = map[string]pa.PermissionOffer{}
	a.WorkLinks = map[string]pa.WorkLink{}
	rows, err := tx.QueryContext(ctx, `SELECT collection,member,data FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection IN ('Permissions','WorkLinks')`, key.MachineID, key.BotID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var collection, member string
		var data []byte
		if err = rows.Scan(&collection, &member, &data); err != nil {
			return err
		}
		switch collection {
		case factPermissions:
			var v pa.PermissionOffer
			if err = json.Unmarshal(data, &v); err != nil {
				return err
			}
			a.Permissions[member] = v
		case factWorkLinks:
			var v pa.WorkLink
			if err = json.Unmarshal(data, &v); err != nil {
				return err
			}
			a.WorkLinks[member] = v
		}
	}
	return rows.Err()
}

func scanListSummaryMessages(ctx context.Context, tx *sql.Tx, key pa.BotKey, reader string, r pa.ReadCursor, needRecentTurn bool, loadTurn func(string) (pa.Turn, bool, error), out *pa.BotSummary) (pa.Turn, error) {
	var recentTurn pa.Turn
	haveLatest := false
	msgRows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection='Messages' ORDER BY ord DESC`, key.MachineID, key.BotID)
	if err != nil {
		return recentTurn, err
	}
	defer msgRows.Close()
	for msgRows.Next() {
		var data []byte
		if err = msgRows.Scan(&data); err != nil {
			return recentTurn, err
		}
		var msg pa.Message
		if err = json.Unmarshal(data, &msg); err != nil {
			return recentTurn, err
		}
		needUnread := reader != "" && msg.Seq > r.MessageSeq
		if haveLatest && !needRecentTurn && !needUnread {
			break
		}
		turn, turnOK, err := loadTurn(msg.TurnID)
		if err != nil {
			return recentTurn, err
		}
		if needRecentTurn && (msg.Kind == pa.UserMessage || msg.Kind == pa.NoticeMessage) &&
			turnOK && turn.Room == nil && turn.JoinedTurnID == "" && turn.MessageID == msg.ID {
			recentTurn = turn
			needRecentTurn = false
		}
		if turn.Room == nil && !withdrawnTurn(turn) && !quietMessage(msg) {
			if !haveLatest {
				applyLatestMessage(out, msg)
				haveLatest = true
			}
			if needUnread {
				if pa.CountsAsUnread(msg, key) {
					out.UnreadCount++
				} else if pa.NewActivity(msg, key) {
					out.HasActivity = true
				}
			}
		}
		if haveLatest && !needRecentTurn && (reader == "" || msg.Seq <= r.MessageSeq+1) {
			break
		}
	}
	return recentTurn, msgRows.Err()
}

// projectListSummary reads only the bounded facts a roster row depends on:
// Permissions, WorkLinks, the active turn, and reverse-indexed Messages down
// to the latest own-chat message, latest own-chat turn and the reader's cursor.
func projectListSummary(ctx context.Context, tx *sql.Tx, a aggregate, reader string) (pa.BotSummary, error) {
	key := a.Bot.Key
	if err := loadListSummaryFacts(ctx, tx, key, &a); err != nil {
		return pa.BotSummary{}, err
	}
	missingTurns := map[string]bool{}
	loadTurn := func(turnID string) (pa.Turn, bool, error) {
		if turnID == "" {
			return pa.Turn{}, false, nil
		}
		if t, ok := a.Turns[turnID]; ok {
			return t, true, nil
		}
		if missingTurns[turnID] {
			return pa.Turn{}, false, nil
		}
		var data []byte
		err := tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection='Turns' AND member=?`, key.MachineID, key.BotID, turnID).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			missingTurns[turnID] = true
			return pa.Turn{}, false, nil
		}
		if err != nil {
			return pa.Turn{}, false, err
		}
		var t pa.Turn
		if err = json.Unmarshal(data, &t); err != nil {
			return pa.Turn{}, false, err
		}
		a.Turns[turnID] = t
		return t, true, nil
	}

	r := pa.ReadCursor{Key: key, ConversationID: a.Conversation.ID, ReaderID: reader}
	if reader != "" {
		if x, ok := a.ReadCursors[reader]; ok {
			r = x
		}
	}
	out := pa.BotSummary{Bot: a.Bot, Version: a.Bot.Version, ActivityAt: a.Bot.CreatedAt, ReadCursor: r}
	activeTurn, activeOK, err := loadTurn(a.Conversation.ActiveTurnID)
	if err != nil {
		return pa.BotSummary{}, err
	}
	needRecentTurn := !activeOK || (activeTurn.Room != nil && activeTurn.State != pa.TurnWaitingPermission)
	recentTurn, err := scanListSummaryMessages(ctx, tx, key, reader, r, needRecentTurn, loadTurn, &out)
	if err != nil {
		return pa.BotSummary{}, err
	}

	now := time.Now()
	for _, p := range a.Permissions {
		if (p.Decision == nil || p.Decision.Memory == "") && openPermission(p, now) {
			out.PendingPermissions++
		}
	}
	out.ActiveWork = activeWorkLinks(a)
	out.DispatchedWork = countDispatchedWork(maps.Values(a.WorkLinks))
	projectTurnActivityResolved(a, &out, activeTurn, activeOK, recentTurn)
	projectOpenDecision(a, &out)
	return out, nil
}

func summary(a aggregate, reader string) pa.BotSummary {
	r := pa.ReadCursor{Key: a.Bot.Key, ConversationID: a.Conversation.ID, ReaderID: reader}
	if reader != "" {
		if x, ok := a.ReadCursors[reader]; ok {
			r = x
		}
	}
	out := pa.BotSummary{Bot: a.Bot, Version: a.Bot.Version, ActivityAt: a.Bot.CreatedAt, ReadCursor: r}
	for _, msg := range a.Messages {
		if !ownChatTurn(a, msg.TurnID) || withdrawnTurn(a.Turns[msg.TurnID]) || quietMessage(msg) {
			continue
		}
		applyLatestMessage(&out, msg)
		if reader != "" && msg.Seq > r.MessageSeq {
			if pa.CountsAsUnread(msg, a.Bot.Key) {
				out.UnreadCount++
			} else if pa.NewActivity(msg, a.Bot.Key) {
				out.HasActivity = true
			}
		}
	}
	now := time.Now()
	for _, p := range a.Permissions {
		if (p.Decision == nil || p.Decision.Memory == "") && openPermission(p, now) {
			out.PendingPermissions++
		}
	}
	out.ActiveWork = activeWorkLinks(a)
	out.DispatchedWork = countDispatchedWork(maps.Values(a.WorkLinks))
	projectRosterActivity(a, &out)
	return out
}

func (s *Store) MarkRead(ctx context.Context, cmd pa.Command, in pa.ReadCursor) (pa.ReadCursor, error) {
	unlock := s.lock(cmd.Key)
	defer unlock()
	if cmd.Operation != pa.ReadOperation || cmd.Key != in.Key {
		return pa.ReadCursor{}, failure(pa.ScopeDenied, "read_command")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return pa.ReadCursor{}, err
	}
	defer tx.Rollback()
	prior, err := receipt(ctx, tx, cmd)
	if err != nil {
		return pa.ReadCursor{}, err
	}
	a, err := loadHead(ctx, tx, cmd.Key)
	if err != nil {
		return pa.ReadCursor{}, err
	}
	if prior != nil {
		var raw []byte
		if err = tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_events WHERE seq=? AND machine=? AND bot=?`, prior.EventSeq, cmd.Key.MachineID, cmd.Key.BotID).Scan(&raw); err != nil {
			return pa.ReadCursor{}, err
		}
		var event pa.Event
		if err = json.Unmarshal(raw, &event); err != nil {
			return pa.ReadCursor{}, err
		}
		if event.Read == nil {
			return pa.ReadCursor{}, failure(pa.Invalid, "read_receipt")
		}
		return *event.Read, nil
	}
	if a.ReadCursors == nil {
		a.ReadCursors = map[string]pa.ReadCursor{}
	}
	a.Bindings = map[string]pa.ExecutionBinding{}
	if a.Conversation.BindingID != "" {
		var binding pa.ExecutionBinding
		if err = loadFactMember(ctx, tx, cmd.Key, factBindings, a.Conversation.BindingID, &binding); err == nil {
			a.Bindings[a.Conversation.BindingID] = binding
		} else if !errors.Is(err, sql.ErrNoRows) {
			return pa.ReadCursor{}, err
		}
	}
	old, ok := a.ReadCursors[in.ReaderID]
	if !ok {
		old = pa.ReadCursor{Key: in.Key, ConversationID: a.Conversation.ID, ReaderID: in.ReaderID}
	}
	next, err := pa.AdvanceRead(old, in, a.Conversation.LastMessageSeq)
	if err != nil {
		return old, err
	}
	a.ReadCursors[in.ReaderID] = next
	expected := a.Bot.Version
	// Reader positions are independent observations. Preserve the execution
	// CAS version so a read between preparation and commit cannot strand a
	// native turn. The transaction merges the cursor with current facts, and
	// ReadAdvanced plus the roster revision still publish this observation.
	f := pa.Fence{Key: a.Bot.Key, Project: a.Bot.Project, ConversationID: a.Conversation.ID, BindingID: a.Conversation.BindingID, Generation: a.Conversation.Generation}
	seq, err := appendEvent(ctx, tx, a, pa.Event{Version: pa.ContractVersion, ID: "read/" + in.ReaderID + "/" + cmd.IdempotencyKey, Fence: f, Kind: pa.ReadAdvanced, Read: &next, At: time.Now().UTC()})
	if err != nil {
		return old, err
	}
	if err = persistHead(ctx, tx, a, expected); err != nil {
		return old, err
	}
	if err = writeReceipt(ctx, tx, pa.Receipt{Command: cmd, ID: "read/" + cmd.IdempotencyKey, State: pa.EffectRead, ResourceID: in.ReaderID, EventSeq: seq}); err != nil {
		return old, err
	}
	return next, s.commitRoster(ctx, tx, cmd.Key.MachineID)
}
func (s *Store) Observe(ctx context.Context, cmd pa.Command, receiptID string, seq int64) (pa.Receipt, error) {
	unlock := s.lock(cmd.Key)
	defer unlock()
	if cmd.Operation != pa.ObserveOperation {
		return pa.Receipt{}, failure(pa.Invalid, "observe_command")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return pa.Receipt{}, err
	}
	defer tx.Rollback()
	prior, err := receipt(ctx, tx, cmd)
	if err != nil {
		return pa.Receipt{}, err
	}
	if prior != nil {
		return *prior, nil
	}
	if seq < 0 {
		return pa.Receipt{}, failure(pa.Invalid, "observe_seq")
	}
	rows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_receipts WHERE machine=? AND bot=?`, cmd.Key.MachineID, cmd.Key.BotID)
	if err != nil {
		return pa.Receipt{}, err
	}
	var target *pa.Receipt
	for rows.Next() {
		var data []byte
		if err = rows.Scan(&data); err != nil {
			break
		}
		var r pa.Receipt
		if err = json.Unmarshal(data, &r); err != nil {
			break
		}
		if r.ID == receiptID {
			target = &r
			break
		}
	}
	rowErr := rows.Err()
	rows.Close()
	if err != nil {
		return pa.Receipt{}, err
	}
	if rowErr != nil {
		return pa.Receipt{}, rowErr
	}
	if target == nil {
		return pa.Receipt{}, failure(pa.NotFound, "receipt")
	}
	if target.State == pa.EffectUnknown || target.State == pa.EffectExecuting {
		return pa.Receipt{}, failure(pa.OutcomeUnknown, "receipt")
	}
	if seq < target.EventSeq {
		return pa.Receipt{}, failure(pa.Invalid, "observe_seq")
	}
	var last int64
	if err = tx.QueryRowContext(ctx, `SELECT coalesce(max(seq),0) FROM project_assistant_events WHERE machine=? AND bot=?`, cmd.Key.MachineID, cmd.Key.BotID).Scan(&last); err != nil {
		return pa.Receipt{}, err
	}
	if seq > last {
		return pa.Receipt{}, failure(pa.Invalid, "observe_seq")
	}
	r := pa.Receipt{Command: cmd, ID: fmt.Sprintf("observe/%s", cmd.IdempotencyKey), State: pa.EffectObserved, ResourceID: receiptID, EventSeq: seq}
	if err = writeReceipt(ctx, tx, r); err != nil {
		return r, err
	}
	a, err := load(ctx, tx, cmd.Key)
	if err != nil {
		return r, err
	}
	if err = appendRosterChange(ctx, tx, a, false); err != nil {
		return r, err
	}
	return r, s.commitRoster(ctx, tx, cmd.Key.MachineID)
}

// DeleteBot removes one Bot's aggregate, rich events and receipts, retaining
// a minimal roster tombstone in the same transaction; missing Bots refuse.
func (s *Store) DeleteBot(ctx context.Context, key pa.BotKey) error {
	unlock := s.lock(key)
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	a, err := load(ctx, tx, key)
	if err != nil {
		return err
	}
	if a.BackgroundOwner != nil {
		return failure(pa.NotFound, "bot")
	}
	workers, err := backgroundDeleteKeys(ctx, tx, key)
	if err != nil {
		return err
	}
	if err = cancelWaitingBackgroundExchanges(ctx, tx, a, time.Now().UTC()); err != nil {
		return err
	}
	if err = appendRosterChange(ctx, tx, a, true); err != nil {
		return err
	}
	for _, owned := range append(workers, key) {
		if err = deleteBotFacts(ctx, tx, owned); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM project_assistant_background_tasks WHERE machine=? AND bot=?`, key.MachineID, key.BotID); err != nil {
		return err
	}
	// The Bot leaves every group in this same transaction: no reader sees a
	// group naming a member whose row is gone. What it said stays in rooms.
	if installed, e := groupsInstalled(ctx, tx); e != nil {
		return e
	} else if installed {
		if _, err = leaveGroupsTx(ctx, tx, key, time.Now().UTC(), s.groupHook); err != nil {
			return err
		}
	}
	return s.commitRoster(ctx, tx, key.MachineID)
}

func deleteBotFacts(ctx context.Context, tx *sql.Tx, key pa.BotKey) error {
	res, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_bots WHERE machine=? AND bot=?`, key.MachineID, key.BotID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return failure(pa.NotFound, "bot")
	}
	for _, table := range []string{"project_assistant_bot_facts", "project_assistant_handoff_cards", "project_assistant_handoff_receipts", "project_assistant_reactions", "project_assistant_events", "project_assistant_receipts", "project_assistant_routines", "project_assistant_routine_runs", "project_assistant_routine_hooks", "project_assistant_bot_dreams", "project_assistant_bot_dream_state"} {
		if _, err = tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE machine=? AND bot=?`, key.MachineID, key.BotID); err != nil {
			return err
		}
	}
	return nil
}

func inputIDs(files []pa.InputFile) []string {
	ids := make([]string, 0, len(files))
	for _, f := range files {
		ids = append(ids, f.ID)
	}
	return ids
}

// quietMessage is a publication the roster never shows or counts as news.
func quietMessage(m pa.Message) bool { return m.Output != nil && m.Output.Quiet }

// personMessage is the person writing in the Bot's own chat: not a peer
// exchange, not a room, not a queued message they withdrew.
func personMessage(a aggregate, m pa.Message) bool {
	return m.Kind == pa.UserMessage && m.Exchange == nil && ownChatTurn(a, m.TurnID) && !withdrawnTurn(a.Turns[m.TurnID]) && !quietMessage(m)
}

// openPermission is the one definition of "needs the person" behind the
// icon badge, the roster row and the list. A tool permission is open while
// pending. A decision belongs to no turn; it stays open until it is
// answered, closed by the person, withdrawn by its exchange, or expires
// (rosterOpenDecisionSQL is the same predicate). Chat activity alone never
// hides it: only closeDecisionsThePersonAnswered closes one, in storage.
func openPermission(p pa.PermissionOffer, now time.Time) bool {
	if p.State != pa.PermissionPending {
		return false
	}
	return p.Kind != pa.DecisionOfferKind || p.ExpiresAt.IsZero() || now.Before(p.ExpiresAt)
}

// closeDecisionsThePersonAnswered closes, in the commit that admits the
// person's own message, an own-chat question that message answers. A
// message answers a question when it quotes the Bot message the question
// was asked at, or when it is the person's first message after the question
// and that question is the only newest one still open (the Bot did not ask
// again after it). Anything less certain stays open: an unrelated message
// must not make a question the person never answered disappear. The
// decision card's own buttons, including "No need", resolve the rest.
func closeDecisionsThePersonAnswered(a aggregate, m *app.Mutation) {
	var msg pa.Message
	for _, candidate := range m.Messages {
		turns := a
		if m.Turn != nil && m.Turn.ID == candidate.TurnID {
			turns.Turns = map[string]pa.Turn{candidate.TurnID: *m.Turn}
		}
		if personMessage(turns, candidate) && candidate.Seq > msg.Seq {
			msg = candidate
		}
	}
	if msg.Seq == 0 {
		return
	}
	touched := map[string]bool{}
	for _, p := range m.Permissions {
		touched[p.ID] = true
	}
	quoted := int64(-1)
	for _, prior := range a.Messages {
		if msg.QuoteMessageID != "" && prior.ID == msg.QuoteMessageID {
			quoted = prior.Seq
		}
	}
	var open []pa.PermissionOffer
	newest := int64(-1)
	for _, p := range a.Permissions {
		if !touched[p.ID] && p.Kind == pa.DecisionOfferKind && p.State == pa.PermissionPending && p.Decision != nil && p.Decision.Memory == "" && p.Decision.ExchangeID == "" && p.AnchorMessageSeq < msg.Seq {
			open = append(open, p)
			newest = max(newest, p.AnchorMessageSeq)
		}
	}
	sort.Slice(open, func(i, j int) bool { return open[i].ID < open[j].ID })
	atNewest := 0
	for _, p := range open {
		if p.AnchorMessageSeq == newest {
			atNewest++
		}
	}
	for _, p := range open {
		next := p.AnchorMessageSeq == newest && atNewest == 1 && !personWroteBetween(a, p.AnchorMessageSeq, msg.Seq)
		if next || quoted >= 0 && quotesDecision(a, p, quoted) {
			withdrawDecision(m, p, pa.PermissionCancelled, msg.At)
		}
	}
}

// personWroteBetween reports a person's own-chat message after the anchor
// and before seq: the question already had its "next message".
func personWroteBetween(a aggregate, anchor, seq int64) bool {
	for _, prior := range a.Messages {
		if prior.Seq > anchor && prior.Seq < seq && personMessage(a, prior) {
			return true
		}
	}
	return false
}

// quotesDecision reports that the quoted message is the Bot's reply that
// carried this question: its first own-chat Bot message after the anchor.
func quotesDecision(a aggregate, p pa.PermissionOffer, quoted int64) bool {
	for _, prior := range a.Messages {
		if prior.Seq > p.AnchorMessageSeq && prior.Kind != pa.UserMessage && ownChatTurn(a, prior.TurnID) {
			return prior.Seq == quoted
		}
	}
	return false
}

// newlyPendingPermissions is every permission or question this mutation moves
// into pending from anything else, in id order. A replayed or re-saved
// pending offer is not new, so each one is announced once.
func newlyPendingPermissions(a aggregate, m app.Mutation) []pa.PermissionOffer {
	var out []pa.PermissionOffer
	seen := map[string]bool{}
	for _, p := range m.Permissions {
		if p.State != pa.PermissionPending || seen[p.ID] {
			continue
		}
		if before, ok := a.Permissions[p.ID]; ok && before.State == pa.PermissionPending {
			continue
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// newlyClosedPermissions is every stored pending permission or question this
// mutation moves out of pending, in id order, so its notification can be
// taken back once.
func newlyClosedPermissions(a aggregate, m app.Mutation) []pa.PermissionOffer {
	var out []pa.PermissionOffer
	seen := map[string]bool{}
	for _, p := range m.Permissions {
		if p.State == pa.PermissionPending || seen[p.ID] {
			continue
		}
		if before, ok := a.Permissions[p.ID]; !ok || before.State != pa.PermissionPending {
			continue
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func validateQueuedInput(t pa.Turn) error {
	if t.QueueEditID != "" && (t.State != pa.TurnQueued || t.StartedAt != nil || t.Room != nil) {
		return failure(pa.Invalid, "queue_edit")
	}
	if t.Steering && (t.State != pa.TurnQueued || t.StartedAt != nil || t.QueueEditID != "") {
		return failure(pa.Invalid, "steer_state")
	}
	return nil
}
