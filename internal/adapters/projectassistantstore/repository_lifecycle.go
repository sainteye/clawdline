package projectassistantstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type listCursor struct{ Machine, Query, LastMachine, LastBot string }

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
	if p.Kind != pa.DecisionOfferKind && p.Kind != pa.SecretHandoffOfferKind {
		return true
	}
	return p.ExpiresAt.IsZero() || now.Before(p.ExpiresAt)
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
