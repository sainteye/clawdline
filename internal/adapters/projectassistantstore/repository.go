package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"sync"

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
