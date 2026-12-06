package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

var _ app.CollaborationRepository = (*Store)(nil)

func readExchanges(ctx context.Context, tx *sql.Tx, key pa.BotKey) ([]pa.Exchange, error) {
	rows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_exchanges WHERE machine=? AND (source=? OR target=?) ORDER BY id`, key.MachineID, key.BotID, key.BotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pa.Exchange
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var x pa.Exchange
		if err = json.Unmarshal(raw, &x); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Group each outstanding exchange by the visible Bot that owns the sender.
const outstandingExchanges = `FROM project_assistant_exchanges x
	LEFT JOIN project_assistant_background_tasks t ON t.machine=x.machine AND t.worker=x.source AND t.worker<>''
	WHERE x.machine=? AND x.outstanding=1`
const exchangeSender = `coalesce(t.bot,x.source)`

// CollaborationUsage reads the logical outstanding counts, independent of
// process cleanup slots and historical exchange rows.
func (s *Store) CollaborationUsage(ctx context.Context, machine string) (int64, int64, error) {
	var total, largest int64
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(sum(n),0),coalesce(max(n),0) FROM (SELECT count(*) n `+outstandingExchanges+` GROUP BY `+exchangeSender+`)`, machine).Scan(&total, &largest)
	return total, largest, err
}

func (s *Store) lockExchange(keys ...pa.BotKey) func() {
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].MachineID == keys[j].MachineID {
			return keys[i].BotID < keys[j].BotID
		}
		return keys[i].MachineID < keys[j].MachineID
	})
	var unlock []func()
	for i, key := range keys {
		if i == 0 || key != keys[i-1] {
			unlock = append(unlock, s.lock(key))
		}
	}
	return func() {
		for i := len(unlock) - 1; i >= 0; i-- {
			unlock[i]()
		}
	}
}

func exchangeRead(ctx context.Context, r reader, machine, id string) (pa.Exchange, error) {
	var raw []byte
	err := r.QueryRowContext(ctx, `SELECT data FROM project_assistant_exchanges WHERE machine=? AND id=?`, machine, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return pa.Exchange{}, failure(pa.NotFound, "exchange")
	}
	var x pa.Exchange
	if err == nil {
		err = json.Unmarshal(raw, &x)
	}
	return x, err
}
func (s *Store) Exchange(ctx context.Context, key pa.BotKey, id string) (pa.Exchange, error) {
	x, err := exchangeRead(ctx, s.db, key.MachineID, id)
	if err != nil || key == x.Source.Key || key == x.Target.Key || key == x.Recipient().Key {
		return x, err
	}
	if key == x.FollowUpWorker() {
		owner, err := s.BackgroundOwner(ctx, key)
		if err != nil {
			return x, err
		}
		if owner == x.Target.Key {
			return x, nil
		}
	}
	return x, failure(pa.ScopeDenied, "exchange")
}

func exchangeWrite(ctx context.Context, tx *sql.Tx, x pa.Exchange, prior int64) error {
	raw, err := json.Marshal(x)
	if err != nil {
		return err
	}
	if prior == 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO project_assistant_exchanges(machine,id,source,target,outstanding,revision,data) VALUES(?,?,?,?,?,?,?)`, x.Project.MachineID, x.ID, x.Source.Key.BotID, x.Target.Key.BotID, x.Outstanding(), x.Revision, raw)
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE project_assistant_exchanges SET outstanding=?,revision=?,data=?,working=?,follow_up_work_id=?,follow_up_title=? WHERE machine=? AND id=? AND revision=?`, x.Outstanding(), x.Revision, raw, x.Outcome == pa.ExchangeWorking, x.FollowUpWorkID, x.FollowUpTitle, x.Project.MachineID, x.ID, prior)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return failure(pa.StaleVersion, "exchange")
	}
	return err
}

func exchangeFence(a aggregate) pa.Fence {
	return pa.Fence{Key: a.Bot.Key, Project: a.Bot.Project, ConversationID: a.Conversation.ID, BindingID: a.Conversation.BindingID, Generation: a.Conversation.Generation}
}
func exchangeActive(a aggregate, fence pa.Fence, turn string) (pa.Turn, error) {
	t, ok := a.Turns[turn]
	if !ok || a.Conversation.ActiveTurnID != turn || exchangeFence(a) != fence || t.Fence != fence || t.State != pa.TurnRunning && t.State != pa.TurnWaitingPermission {
		return t, failure(pa.StaleGeneration, "collaboration_turn")
	}
	b := a.Bindings[fence.BindingID]
	if b.Revoked {
		return t, failure(pa.Revoked, "collaboration_binding")
	}
	return t, nil
}

func (s *Store) Directory(ctx context.Context, fence pa.Fence, turn string, q pa.BotDirectoryQuery) (pa.BotDirectoryPage, error) {
	if q.PageSize == 0 {
		q.PageSize = pa.MaxPageRows
	}
	if err := pa.CheckPage(q.PageSize, false); err != nil {
		return pa.BotDirectoryPage{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return pa.BotDirectoryPage{}, err
	}
	defer tx.Rollback()
	a, err := load(ctx, tx, fence.Key)
	if err != nil {
		return pa.BotDirectoryPage{}, err
	}
	active, err := exchangeActive(a, fence, turn)
	if err != nil {
		return pa.BotDirectoryPage{}, err
	}
	source, err := contactSource(ctx, tx, a)
	if err != nil {
		return pa.BotDirectoryPage{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_bots WHERE machine=? AND bot>? AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL ORDER BY bot`, fence.Key.MachineID, q.Cursor)
	if err != nil {
		return pa.BotDirectoryPage{}, err
	}
	defer rows.Close()
	return readBotDirectory(rows, q, func(b pa.Bot) bool { return pa.MayContactBot(source, b, active) })
}

// SessionMessageDirectory is the address book of visible Bots in the
// Session's canonical Project, including Bots registered from linked worktrees.
func (s *Store) SessionMessageDirectory(ctx context.Context, project pa.ProjectScope, q pa.BotDirectoryQuery) (pa.BotDirectoryPage, error) {
	q.PageSize = pa.MaxPageRows
	rows, err := s.reader.QueryContext(ctx, `SELECT data FROM project_assistant_bots
WHERE machine=? AND bot>? AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL
AND json_extract(CAST(data AS TEXT),'$.Bot.project.canonical_id')=?
AND json_extract(CAST(data AS TEXT),'$.Bot.project.kind')=?
AND coalesce(json_extract(CAST(data AS TEXT),'$.Bot.hidden'),0)=0 ORDER BY bot`,
		project.MachineID, q.Cursor, project.CanonicalID, project.Kind)
	if err != nil {
		return pa.BotDirectoryPage{}, err
	}
	defer rows.Close()
	return readBotDirectory(rows, q, func(b pa.Bot) bool { return !b.Hidden })
}

func readBotDirectory(rows *sql.Rows, q pa.BotDirectoryQuery, visible func(pa.Bot) bool) (pa.BotDirectoryPage, error) {
	out := pa.BotDirectoryPage{Bots: []pa.BotDirectoryEntry{}}
	words := strings.Fields(strings.ToLower(q.Query))
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return out, err
		}
		var row aggregate
		if err := json.Unmarshal(raw, &row); err != nil {
			return out, err
		}
		b := row.Bot
		if row.BackgroundOwner != nil || !visible(b) {
			continue
		}
		match := true
		for _, word := range words {
			if !strings.Contains(strings.ToLower(b.Name), word) {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		if len(out.Bots) == q.PageSize {
			out.NextCursor = out.Bots[len(out.Bots)-1].ID
			break
		}
		out.Bots = append(out.Bots, pa.BotDirectoryEntry{ID: b.Key.BotID, Name: b.Name, Agent: b.Agent})
	}
	return out, rows.Err()
}

func exchangeMutation(a aggregate, id string, at time.Time, turn *pa.Turn, messages []pa.Message) app.Mutation {
	cmd := commandForExchange(a.Bot.Key, id)
	m := app.Mutation{Command: cmd, ExpectedVersion: a.Bot.Version, Turn: turn, Messages: messages, Receipt: pa.Receipt{ID: id, Command: cmd, State: pa.EffectDelivered, ResourceID: id}}
	bot := a.Bot
	bot.Version++
	bot.UpdatedAt = at
	m.Bot = &bot
	if turn != nil {
		m.Events = append(m.Events, pa.Event{Version: pa.ContractVersion, ID: id + "-turn", At: at, Fence: turn.Fence, Kind: pa.TurnUpdated, Turn: turn})
	}
	seq := a.Conversation.LastMessageSeq
	for i := range m.Messages {
		seq++
		m.Messages[i].Seq = seq
		copy := m.Messages[i]
		m.Events = append(m.Events, pa.Event{Version: pa.ContractVersion, ID: copy.ID, At: at, Fence: copy.Fence, Kind: pa.MessageCreated, Message: &copy})
	}
	return m
}

func commandForExchange(key pa.BotKey, id string) pa.Command {
	// This command carries no model text; the admission command separately
	// hashes its exact payload and is checked before any effect.
	return pa.Command{Key: key, Operation: pa.SendOperation, IdempotencyKey: id, ContentHash: strings.Repeat("0", 64)}
}
func exchangeNotice(a aggregate, x pa.Exchange, id, text, turn string, at time.Time) pa.Message {
	return pa.Message{ID: id, Fence: exchangeFence(a), TurnID: turn, Kind: pa.NoticeMessage, Text: text, At: at, Exchange: &x}
}

func exchangeApply(ctx context.Context, tx *sql.Tx, a *aggregate, m app.Mutation) error {
	if a.Bot.Key != m.Command.Key || a.Bot.Version != m.ExpectedVersion {
		return failure(pa.StaleVersion, "exchange_bot")
	}
	if err := syncBackgroundMemory(ctx, tx, a, m); err != nil {
		return err
	}
	if err := applyMutation(a, m); err != nil {
		return err
	}
	// A preceding work projection may still carry its own incremental keys.
	a.dirtyFacts = nil
	if err := applyAgentRest(ctx, tx, *a, m); err != nil {
		return err
	}
	if err := validateAggregate(*a); err != nil {
		return err
	}
	syncMessageEvents(*a, m.Events)
	for _, e := range m.Events {
		seq, err := appendEvent(ctx, tx, *a, e)
		if err != nil {
			return err
		}
		m.Receipt.EventSeq = seq
		rememberRosterTrace(a, e)
	}
	if err := persist(ctx, tx, *a, m.ExpectedVersion); err != nil {
		return err
	}
	return writeReceipt(ctx, tx, m.Receipt)
}

func (s *Store) AdmitExchange(ctx context.Context, q app.ExchangeAdmission) (pa.Exchange, error) {
	ctx = captureChatChanges(ctx)
	x := q.Exchange
	if x.Source.Key != q.SourceFence.Key || x.Source.Key == x.Target.Key || x.Project != q.SourceFence.Project || x.Target.Key.MachineID != x.Source.Key.MachineID || x.ID == "" || x.Revision != 1 || x.Outcome != pa.ExchangeQueued || x.SourceTurnID != q.SourceTurnID || x.RequestTurnID == "" || x.RequestWorkerID != "" || x.FollowUpWorkID != "" || x.FollowUpTitle != "" {
		return x, failure(pa.ScopeDenied, "exchange_admission")
	}
	u := s.lockExchange(x.Source.Key, x.Target.Key)
	defer u()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return x, err
	}
	defer tx.Rollback()
	prior, err := receipt(ctx, tx, q.Command)
	if err != nil {
		return x, err
	}
	if prior != nil {
		x, err := exchangeRead(ctx, tx, x.Project.MachineID, prior.ResourceID)
		x.SupplementTurnID = prior.SupplementTurnID
		return x, err
	}
	if x.ReplyTo != "" {
		prior, err := exchangeRead(ctx, tx, x.Project.MachineID, x.ReplyTo)
		if err != nil {
			return x, err
		}
		if err = pa.CheckReplyTo(prior, x.SourceParticipant(), x.TargetParticipant()); err != nil {
			return x, err
		}
	}
	a, err := load(ctx, tx, x.Source.Key)
	if err != nil {
		return x, err
	}
	b, err := load(ctx, tx, x.Target.Key)
	if err != nil {
		return x, err
	}
	t, err := exchangeActive(a, q.SourceFence, q.SourceTurnID)
	if err != nil {
		return x, err
	}
	if err = pa.CheckCollaborationRequest(pa.BotMessageRequest{IdempotencyKey: q.Command.IdempotencyKey, TargetBotID: x.Target.Key.BotID, Text: x.Request, Title: x.Title}, t.Origin, t.Hops); err != nil {
		return x, err
	}
	if (x.CreateRoutine || x.PauseRoutines) && !pa.DirectUserTurn(t) {
		return x, failure(pa.ScopeDenied, "routine_delegation_direct")
	}
	if a.Bot.Version != q.SourceVersion || b.Bot.Version != q.TargetVersion {
		return x, failure(pa.StaleVersion, "exchange_bot")
	}
	source, err := contactSource(ctx, tx, a)
	if err != nil {
		return x, err
	}
	if a.Bot.Project != x.Project || b.Bot.Project != x.DestinationProject() || b.BackgroundOwner != nil || !pa.MayContactBot(source, b.Bot, t) || a.Conversation.ID != x.Source.ConversationID || b.Conversation.ID != x.Target.ConversationID || x.Hops != t.Hops+1 {
		return x, failure(pa.ScopeDenied, "exchange_project")
	}
	var total, sender int
	if err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(CASE WHEN `+exchangeSender+`=? THEN 1 ELSE 0 END),0) `+outstandingExchanges, source.Key.BotID, x.Project.MachineID).Scan(&total, &sender); err != nil {
		return x, err
	}
	if total >= pa.MaxCollaborationOutstanding {
		return x, failure(pa.CapacityFull, "bot_outstanding")
	}
	if sender >= pa.MaxCollaborationPerSender {
		return x, failure(pa.CapacityFull, "bot_sender_outstanding")
	}
	if err = tx.QueryRowContext(ctx, `SELECT peer_requests_in_main FROM project_assistant_bots WHERE machine=? AND bot=?`, b.Bot.Key.MachineID, b.Bot.Key.BotID).Scan(&x.MainConversation); err != nil {
		return x, err
	}
	if b.Bot.Hidden {
		x.MainConversation = false
	}
	x.RequestAt = q.At
	x.Title = pa.BotRequestTitle(x.Title, x.Request)
	var mb app.Mutation
	if x.MainConversation {
		for _, turn := range b.Turns {
			if turn.State == pa.TurnUnknown {
				return x, failure(pa.OutcomeUnknown, "recipient_unknown")
			}
		}
		if b.Conversation.BindingID == "" {
			b.Conversation.BindingID = x.ID + "-initial"
			b.Conversation.Generation = 1
			f := exchangeFence(b)
			b.Bindings[f.BindingID] = pa.ExecutionBinding{Fence: f, Agent: b.Bot.Agent, MemoryRevision: b.Memory.Revision, InstructionRevision: b.Bot.Instructions.Revision}
		}
		request := pa.Turn{ID: x.RequestTurnID, Fence: exchangeFence(b), MessageID: x.ID + "-request", State: pa.TurnQueued, Origin: pa.BotRequestOrigin, ExchangeID: x.ID, Hops: x.Hops, IdempotencyKey: x.ID, MainPeerRequest: true}
		mb = exchangeMutation(b, x.ID+"-admit-target", q.At, &request, []pa.Message{exchangeNotice(b, x, request.MessageID, x.Request, request.ID, q.At)})
	} else {
		x.RequestWorkerID = backgroundWorkerID(x.ID)
		notice := exchangeNotice(b, x, x.ID+"-request", x.Request, "", q.At)
		task := pa.BackgroundTask{ID: x.ID, Fence: aggregateFence(b), ExchangeID: x.ID,
			OriginMessageID: notice.ID, Title: x.Title, SenderName: source.Name, Brief: x.Request, CreatedAt: q.At}
		if err = queueBackgroundTask(ctx, tx, task); err != nil {
			return x, err
		}
		mb = exchangeMutation(b, x.ID+"-admit-target", q.At, nil, []pa.Message{notice})
	}
	ma := exchangeMutation(a, x.ID+"-admit-source", q.At, nil, []pa.Message{exchangeNotice(a, x, x.ID+"-queued", x.Request, "", q.At)})
	ma.Command = q.Command
	ma.Receipt.Command = q.Command
	ma.Receipt.ID = x.ID + "-receipt"
	ma.Receipt.State = pa.EffectAccepted
	ma.Receipt.ResourceID = x.ID
	if err = exchangeApply(ctx, tx, &a, ma); err != nil {
		return x, err
	}
	if err = exchangeApply(ctx, tx, &b, mb); err != nil {
		return x, err
	}
	if err = exchangeWrite(ctx, tx, x, 0); err != nil {
		return x, err
	}
	return x, s.commitRoster(ctx, tx, x.Project.MachineID)
}

func (s *Store) StartExchange(ctx context.Context, fence pa.Fence, turn, id string) error {
	x, err := s.Exchange(ctx, fence.Key, id)
	if err != nil {
		return err
	}
	u := s.lockExchange(x.Source.Key, x.Target.Key, fence.Key)
	defer u()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	x, err = exchangeRead(ctx, tx, fence.Key.MachineID, id)
	if err != nil {
		return err
	}
	b, err := load(ctx, tx, fence.Key)
	if err != nil {
		return err
	}
	t, err := exchangeActive(b, fence, turn)
	if err != nil {
		return err
	}
	if x.FollowUpWorkerTurn(t) && b.BackgroundOwner != nil && *b.BackgroundOwner == x.Target.Key {
		if x.Outcome != pa.ExchangeWorking {
			return failure(pa.StaleVersion, "peer_background_work")
		}
		return nil
	}
	if x.Recipient() != (pa.ExchangeEndpoint{Key: fence.Key, ConversationID: fence.ConversationID}) ||
		x.DestinationProject() != fence.Project || !exchangeRequestTurn(x, t) || !x.Outstanding() {
		return failure(pa.ScopeDenied, "exchange_start")
	}
	a, err := load(ctx, tx, x.Source.Key)
	if err != nil && pa.Code(err) != pa.NotFound {
		return err
	}
	if err == nil && (a.Bot.Project != x.Project || a.Conversation.ID != x.Source.ConversationID) {
		return failure(pa.ScopeDenied, "exchange_source")
	}
	leadDirect := err == nil && a.Bot.Lead && pa.DirectUserTurn(a.Turns[x.SourceTurnID])
	if x.RequestWorkerID == "" {
		if b.Bot.Hidden || b.BackgroundOwner != nil {
			return failure(pa.ScopeDenied, "exchange_recipient")
		}
	} else {
		owner, err := load(ctx, tx, x.Target.Key)
		if err != nil {
			return err
		}
		if b.BackgroundOwner == nil || *b.BackgroundOwner != x.Target.Key || (owner.Bot.Hidden && !leadDirect) ||
			owner.Bot.Project != x.DestinationProject() || owner.Conversation.ID != x.Target.ConversationID {
			return failure(pa.ScopeDenied, "exchange_recipient")
		}
	}
	if x.Outcome == pa.ExchangeSent || x.Outcome == pa.ExchangeWorking {
		return nil
	}
	prior := x.Revision
	x.Revision++
	x.Outcome = pa.ExchangeSent
	if err = exchangeWrite(ctx, tx, x, prior); err != nil {
		return err
	}
	return tx.Commit()
}

func applyExchangeOutcome(x *pa.Exchange, turn pa.Turn, text string, at time.Time) error {
	switch turn.State {
	case pa.TurnSucceeded:
		x.Outcome = pa.ExchangeCompleted
		x.Reply = pa.CollaborationReply(text)
		if x.Reply != "" {
			x.ReplyAt = at
		}
	case pa.TurnUnknown:
		x.Outcome = pa.ExchangeUnknown
	case pa.TurnCancelled:
		x.Outcome = pa.ExchangeCancelled
	case pa.TurnFailed:
		x.Outcome = pa.ExchangeFailed
	default:
		return failure(pa.Invalid, "exchange_completion")
	}
	if turn.Failure != nil {
		x.Detail = string(turn.Failure.Code) + ":" + turn.Failure.Field
	}
	return nil
}

// FinishExchange commits terminal target facts, surviving projections, the
// source reply queue and delivery CAS together. It never waits on an actor.
func (s *Store) FinishExchange(ctx context.Context, m app.Mutation, text string) (pa.Exchange, error) {
	ctx = captureChatChanges(ctx)
	if m.Turn == nil || m.Turn.ExchangeID == "" {
		return pa.Exchange{}, failure(pa.Invalid, "exchange_finish")
	}
	x, err := s.Exchange(ctx, m.Command.Key, m.Turn.ExchangeID)
	if err != nil {
		return x, err
	}
	u := s.lockExchange(x.Source.Key, x.Target.Key, m.Command.Key)
	defer u()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return x, err
	}
	defer tx.Rollback()
	x, err = exchangeRead(ctx, tx, m.Command.Key.MachineID, x.ID)
	if err != nil {
		return x, err
	}
	if p, e := receipt(ctx, tx, m.Command); e != nil {
		return x, e
	} else if p != nil {
		return x, nil
	}
	a, err := load(ctx, tx, m.Command.Key)
	if err != nil {
		return x, err
	}
	t := *m.Turn
	prior := x.Revision
	if x.FollowUpWorkerTurn(t) && a.BackgroundOwner != nil && *a.BackgroundOwner == x.Target.Key {
		if err = finishPeerWorker(ctx, tx, a, m, text); err != nil {
			return x, err
		}
		return x, s.commitRoster(ctx, tx, x.Project.MachineID)
	}
	x.Revision++
	if t.Origin == pa.BotReplyOrigin {
		if err = finishSourceExchangeReply(ctx, tx, a, m, &x); err != nil {
			return x, err
		}
	} else {
		if !exchangeRequestTurn(x, t) || x.Recipient() != (pa.ExchangeEndpoint{Key: a.Bot.Key, ConversationID: a.Conversation.ID}) ||
			x.DestinationProject() != a.Bot.Project || !x.Outstanding() ||
			x.RequestWorkerID != "" && (a.BackgroundOwner == nil || *a.BackgroundOwner != x.Target.Key) {
			return x, failure(pa.StaleVersion, "request_completion")
		}
		at := m.Bot.UpdatedAt
		if holdsWorkingRequest(a, x, t) {
			x.Revision = prior
			if err = holdWorkingRequest(ctx, tx, &a, m, x); err != nil {
				return x, err
			}
			return x, s.commitRoster(ctx, tx, x.Project.MachineID)
		}
		if err = applyExchangeOutcome(&x, t, text, at); err != nil {
			return x, err
		}
		if err = closePeerWork(ctx, tx, x); err != nil {
			return x, err
		}
		// A question the recipient asked the person keeps the exchange open
		// for the person instead of replying to the requester; any other
		// ending withdraws it.
		decisionOwner := a
		if x.RequestWorkerID != "" {
			if decisionOwner, err = load(ctx, tx, x.Target.Key); err != nil && pa.Code(err) != pa.NotFound {
				return x, err
			}
		}
		decision, asked := pendingDecision(decisionOwner, x.ID)
		if asked && x.Outcome == pa.ExchangeCompleted {
			x.Outcome = pa.ExchangeNeedsPerson
			asked = false
		} else if asked && x.RequestWorkerID == "" {
			withdrawDecision(&m, decision, pa.PermissionCancelled, at)
			asked = false
		}
		if err = queueExchangeResult(ctx, tx, &x, at); err != nil {
			return x, err
		}
		// Completion is a structured notice (or worker reply), not an ordinary
		// answer in the recipient's chat. Preserve pending permission closures.
		m.Messages = nil
		events := m.Events[:0]
		for _, e := range m.Events {
			if e.Kind != pa.MessageCreated {
				events = append(events, e)
			}
		}
		m.Events = events
		var message *pa.Message
		if x.RequestWorkerID == "" {
			msg := exchangeNotice(a, x, x.ID+"-result-target", x.Request, "", at)
			message = &msg
		} else if x.Reply != "" {
			message = &pa.Message{ID: x.ID + "-worker-reply", Fence: t.Fence, TurnID: t.ID, Kind: pa.AssistantMessage, Text: x.Reply, At: at}
		}
		if message != nil {
			message.Seq = a.Conversation.LastMessageSeq + 1
			m.Messages = []pa.Message{*message}
			if m.Conversation != nil {
				m.Conversation.LastMessageSeq = message.Seq
			}
			m.Events = append(m.Events, pa.Event{Version: pa.ContractVersion, ID: message.ID, At: at, Fence: message.Fence, Kind: pa.MessageCreated, Message: message})
		}
		previousBackgroundTurn := a.backgroundTurnState()
		if err = exchangeApply(ctx, tx, &a, m); err != nil {
			return x, err
		}
		if x.RequestWorkerID != "" {
			owner, err := load(ctx, tx, x.Target.Key)
			if err != nil {
				return x, err
			}
			if owner.Bot.Project != x.DestinationProject() || owner.Conversation.ID != x.Target.ConversationID {
				return x, failure(pa.ScopeDenied, "exchange_recipient")
			}
			msg := exchangeNotice(owner, x, x.ID+"-result-target", x.Request, "", at)
			mo := exchangeMutation(owner, x.ID+"-finish-target", at, nil, []pa.Message{msg})
			if asked {
				withdrawDecision(&mo, decision, pa.PermissionCancelled, at)
			}
			if err = exchangeApply(ctx, tx, &owner, mo); err != nil {
				return x, err
			}
			if err = projectBackgroundTurn(ctx, tx, a, m, previousBackgroundTurn); err != nil {
				return x, err
			}
		}
	}
	if err = exchangeWrite(ctx, tx, x, prior); err != nil {
		return x, err
	}
	return x, s.commitRoster(ctx, tx, x.Project.MachineID)
}

func finishSourceExchangeReply(ctx context.Context, tx *sql.Tx, a aggregate, m app.Mutation, x *pa.Exchange) error {
	if x.Source.Key != a.Bot.Key || x.ReplyTurnID != m.Turn.ID || x.Delivery != "queued" {
		return failure(pa.ScopeDenied, "reply_delivery")
	}
	x.Delivery = "delivered"
	if m.Turn.State != pa.TurnSucceeded {
		x.Delivery = "dropped"
	}
	previous := a.backgroundTurnState()
	if err := exchangeApply(ctx, tx, &a, m); err != nil {
		return err
	}
	if a.BackgroundOwner != nil {
		return projectBackgroundTurn(ctx, tx, a, m, previous)
	}
	return nil
}

// Cancel queued peer work before deleting its recipient. Active workers must
// reach a terminal outcome through their own fence first.
func cancelWaitingBackgroundExchanges(ctx context.Context, tx *sql.Tx, target aggregate, now time.Time) error {
	key := target.Bot.Key
	rows, err := tx.QueryContext(ctx, `SELECT task FROM project_assistant_background_tasks
		WHERE machine=? AND bot=? AND state='waiting' AND json_extract(CAST(data AS TEXT),'$.exchange_id') IS NOT NULL AND json_extract(CAST(data AS TEXT),'$.origin_turn_id')=''`,
		key.MachineID, key.BotID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var IDs []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		IDs = append(IDs, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, id := range IDs {
		x, err := exchangeRead(ctx, tx, key.MachineID, id)
		if err != nil {
			return err
		}
		if x.Target != (pa.ExchangeEndpoint{Key: key, ConversationID: target.Conversation.ID}) ||
			x.DestinationProject() != target.Bot.Project || x.RequestWorkerID != backgroundWorkerID(id) || x.Outcome != pa.ExchangeQueued {
			return failure(pa.ScopeDenied, "background_exchange")
		}
		prior := x.Revision
		x.Revision++
		x.Outcome, x.Delivery = pa.ExchangeCancelled, "dropped"
		source, err := load(ctx, tx, x.Source.Key)
		if err != nil && pa.Code(err) != pa.NotFound {
			return err
		}
		if err == nil && source.Bot.Project == x.Project && source.Conversation.ID == x.Source.ConversationID {
			msg := exchangeNotice(source, x, x.ID+"-result-source", x.Request, "", now)
			if err = exchangeApply(ctx, tx, &source, exchangeMutation(source, x.ID+"-cancel-source", now, nil, []pa.Message{msg})); err != nil {
				return err
			}
		}
		if err = exchangeWrite(ctx, tx, x, prior); err != nil {
			return err
		}
	}
	return nil
}

func collaborationQueueFull(a aggregate) bool {
	pending := 0
	for _, t := range a.Turns {
		switch t.State {
		case pa.TurnQueued, pa.TurnAccepted, pa.TurnRunning, pa.TurnWaitingPermission, pa.TurnUnknown:
			pending++
		}
	}
	return pending >= pa.MaxAutomationBacklog
}
func exchangeReplyTurn(a aggregate, x pa.Exchange) *pa.Turn {
	return &pa.Turn{ID: x.ReplyTurnID, Fence: exchangeFence(a), MessageID: x.ID + "-reply-input", State: pa.TurnQueued, Origin: pa.BotReplyOrigin, ExchangeID: x.ID, Hops: x.Hops, IdempotencyKey: x.ID + "-reply"}
}

// HasPendingExchangeReply looks only at the sender's pending delivery index.
func (s *Store) HasPendingExchangeReply(ctx context.Context, key pa.BotKey) (bool, error) {
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_assistant_exchanges
		WHERE machine=? AND source=? AND json_extract(CAST(data AS TEXT),'$.delivery') IN ('waiting','queued'))`, key.MachineID, key.BotID).Scan(&pending)
	return pending, err
}

// Promotion is only a local transfer from a durable completed result into
// available chat queue space. It cannot repeat the recipient invocation.
func (s *Store) PromoteExchangeReply(ctx context.Context, key pa.BotKey, at time.Time) (bool, error) {
	ctx = captureChatChanges(ctx)
	unlock := s.lock(key)
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	a, err := load(ctx, tx, key)
	if err != nil {
		return false, err
	}
	if collaborationQueueFull(a) {
		return false, nil
	}
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_exchanges WHERE machine=? AND source=? AND json_extract(CAST(data AS TEXT),'$.delivery')='waiting' ORDER BY rowid LIMIT 1`, key.MachineID, key.BotID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var x pa.Exchange
	if err = json.Unmarshal(raw, &x); err != nil {
		return false, err
	}
	if x.Source.Key != key || x.Source.ConversationID != a.Conversation.ID || x.Project != a.Bot.Project || !repliesToSource(x.Outcome) || x.ReplyTurnID == "" {
		return false, failure(pa.ScopeDenied, "reply_promotion")
	}
	prior := x.Revision
	x.Revision++
	x.Delivery = "queued"
	turn := exchangeReplyTurn(a, x)
	body := x.Reply
	if body == "" {
		body = x.Request
	}
	m := exchangeMutation(a, x.ID+"-promote-source", at, turn, []pa.Message{exchangeNotice(a, x, turn.MessageID, body, turn.ID, at)})
	if err = exchangeApply(ctx, tx, &a, m); err != nil {
		return false, err
	}
	if err = exchangeWrite(ctx, tx, x, prior); err != nil {
		return false, err
	}
	return true, s.commitRoster(ctx, tx, key.MachineID)
}

// Explicit Stop drops source replies which had no queue space yet.
// The completed payload survives in both the exchange and historical notices.
func (s *Store) DropExchangeReplies(ctx context.Context, key pa.BotKey, at time.Time) error {
	ctx = captureChatChanges(ctx)
	unlock := s.lock(key)
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_exchanges WHERE machine=? AND source=? AND json_extract(CAST(data AS TEXT),'$.delivery')='waiting' ORDER BY rowid`, key.MachineID, key.BotID)
	if err != nil {
		return err
	}
	var pending []pa.Exchange
	for rows.Next() {
		var raw []byte
		var x pa.Exchange
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return err
		}
		if err = json.Unmarshal(raw, &x); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, x)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	a, err := load(ctx, tx, key)
	if err != nil {
		return err
	}
	for _, x := range pending {
		if x.Source.Key != key || x.Source.ConversationID != a.Conversation.ID || x.Project != a.Bot.Project {
			return failure(pa.ScopeDenied, "reply_drop")
		}
		prior := x.Revision
		x.Revision++
		x.Delivery = "dropped"
		m := exchangeMutation(a, x.ID+"-drop-source", at, nil, []pa.Message{exchangeNotice(a, x, x.ID+"-reply-dropped", x.Reply, "", at)})
		if err = exchangeApply(ctx, tx, &a, m); err != nil {
			return err
		}
		if err = exchangeWrite(ctx, tx, x, prior); err != nil {
			return err
		}
	}
	if len(pending) == 0 {
		return nil
	}
	return s.commitRoster(ctx, tx, key.MachineID)
}

// repliesToSource reports whether a finished request comes back to the
// requesting Bot as a turn of its own. As in Codync (message_bot: "its final
// reply (or why it couldn't finish) comes back to you"), that includes a
// request a restart cut off (unknown) or the recipient's Stop cancelled: the
// requester then knows it is over and can tell the person, instead of waiting
// for a reply that will never arrive. The request itself is never replayed.
func repliesToSource(outcome pa.ExchangeOutcome) bool {
	switch outcome {
	case pa.ExchangeCompleted, pa.ExchangeFailed, pa.ExchangeUnknown, pa.ExchangeCancelled:
		return true
	}
	return false
}

// PostPeerNote puts a short message from a Bot handling another Bot's request
// into that Bot's own main chat. Only the exchange's recipient, during its
// outstanding request turn, may post; a hidden worker posts into the chat of
// the Bot that owns it. Nothing reaches the requester or another chat.
func (s *Store) PostPeerNote(ctx context.Context, q app.PeerNote) (pa.Message, error) {
	ctx = captureChatChanges(ctx)
	x, err := s.Exchange(ctx, q.Caller.Key, q.ExchangeID)
	if err != nil {
		return pa.Message{}, err
	}
	u := s.lockExchange(q.Caller.Key, x.Source.Key, x.Target.Key)
	defer u()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return pa.Message{}, err
	}
	defer tx.Rollback()
	if x, err = exchangeRead(ctx, tx, q.Caller.Key.MachineID, q.ExchangeID); err != nil {
		return pa.Message{}, err
	}
	if q.TurnID != x.RequestTurnID && !(x.Outcome == pa.ExchangeWorking && q.TurnID == x.ReviewTurnID()) ||
		!x.Outstanding() || x.Recipient().Key != q.Caller.Key || x.DestinationProject() != q.Caller.Project {
		return pa.Message{}, failure(pa.ScopeDenied, "peer_note")
	}
	var worker aggregate
	if x.RequestWorkerID != "" {
		if worker, err = load(ctx, tx, q.Caller.Key); err != nil {
			return pa.Message{}, err
		}
		if worker.BackgroundOwner == nil || *worker.BackgroundOwner != x.Target.Key {
			return pa.Message{}, failure(pa.ScopeDenied, "peer_note")
		}
	}
	owner, err := load(ctx, tx, x.Target.Key)
	if err != nil {
		return pa.Message{}, err
	}
	if owner.Bot.Project != x.DestinationProject() || owner.Conversation.ID != x.Target.ConversationID {
		return pa.Message{}, failure(pa.ScopeDenied, "peer_note")
	}
	// A note for the person goes to the owner's own chat. Anything else the
	// recipient says belongs to the request's thread: the worker's
	// conversation when the request runs in one, and the exchange record
	// both participants' panels read.
	dest := owner
	if x.RequestWorkerID != "" && !q.ForPerson {
		dest = worker
	}
	note := pa.Message{ID: q.ID, Fence: exchangeFence(dest), Kind: pa.AssistantMessage, Text: q.Text, At: q.At, PeerExchangeID: x.ID}
	if dest.Bot.Key == worker.Bot.Key {
		note.TurnID = q.TurnID
	}
	if q.ForPerson {
		note.ForPerson = pa.ForPersonFlag(true)
	}
	m := exchangeMutation(dest, q.ID, q.At, nil, []pa.Message{note})
	if p, e := receipt(ctx, tx, m.Command); e != nil {
		return pa.Message{}, e
	} else if p != nil {
		return m.Messages[0], nil
	}
	prefix, sent := "peer-note-"+x.ID+"-", 0
	for _, msg := range append(owner.Messages, worker.Messages...) {
		if strings.HasPrefix(msg.ID, prefix) {
			sent++
		}
	}
	if !pa.PeerNoteFits(sent) {
		return pa.Message{}, failure(pa.CapacityFull, "peer_notes")
	}
	if err = exchangeApply(ctx, tx, &dest, m); err != nil {
		return pa.Message{}, err
	}
	if !q.ForPerson {
		prior := x.Revision
		x.Revision++
		x.Notes = append(x.Notes, pa.ExchangeNote{ID: q.ID, Text: q.Text, At: q.At})
		if err = exchangeWrite(ctx, tx, x, prior); err != nil {
			return pa.Message{}, err
		}
		// Each participant's chat card reads the newest exchange snapshot,
		// so the requester and the owner see the note while work goes on.
		if err = s.noticeExchangeNote(ctx, tx, x, x.Source, "-note-source-"+q.ID, q.At); err != nil {
			return pa.Message{}, err
		}
		if err = s.noticeExchangeNote(ctx, tx, x, x.Target, "-note-target-"+q.ID, q.At); err != nil {
			return pa.Message{}, err
		}
	}
	if dest.Bot.Key == owner.Bot.Key {
		if err = s.tellPerson(ctx, tx, owner, owner.addressed); err != nil {
			return pa.Message{}, err
		}
	}
	return m.Messages[0], s.commitRoster(ctx, tx, x.Project.MachineID)
}

// noticeExchangeNote records the exchange with its new note in one
// participant's chat as a structured notice, the same way its admission and
// completion are recorded there.
func (s *Store) noticeExchangeNote(ctx context.Context, tx *sql.Tx, x pa.Exchange, party pa.ExchangeEndpoint, suffix string, at time.Time) error {
	a, err := load(ctx, tx, party.Key)
	if err != nil {
		return err
	}
	if a.Conversation.ID != party.ConversationID {
		// The participant has since started a fresh conversation; its
		// earlier exchange is read from the panel instead.
		return nil
	}
	m := exchangeMutation(a, x.ID+suffix, at, nil, []pa.Message{exchangeNotice(a, x, x.ID+suffix, x.Request, "", at)})
	return exchangeApply(ctx, tx, &a, m)
}

// contactSource is the Bot whose contacts a caller may reach: the caller
// itself, or for a private background worker, the Bot that owns it. A worker
// is hidden only from directories; it messages the Bots its owner may, and
// replies still return to the worker's own conversation.
func contactSource(ctx context.Context, tx *sql.Tx, a aggregate) (pa.Bot, error) {
	if a.BackgroundOwner == nil {
		return a.Bot, nil
	}
	owner, err := load(ctx, tx, *a.BackgroundOwner)
	if err != nil {
		return pa.Bot{}, err
	}
	return owner.Bot, nil
}
