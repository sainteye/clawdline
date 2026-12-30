package projectassistantstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// persistHead updates only the project_assistant_bots head row and roster
// wakeup journal, without reading or rewriting any project_assistant_bot_facts
// rows. Callers must guarantee no fact collection changed.
func persistHead(ctx context.Context, tx *sql.Tx, a aggregate, expected int64) error {
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE project_assistant_bots SET version=?,data=? WHERE machine=? AND bot=? AND version=?`,
		a.Bot.Version, data, a.Bot.Key.MachineID, a.Bot.Key.BotID, expected)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return failure(pa.StaleVersion, "bot")
	}
	if err != nil {
		return err
	}
	return appendRosterChange(ctx, tx, a, false)
}

func persistFactsWithStored(ctx context.Context, tx *sql.Tx, key pa.BotKey, next, stored map[factKey]factRow) error {
	for k := range stored {
		if _, ok := next[k]; ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection=? AND member=?`,
			key.MachineID, key.BotID, k.collection, k.member); err != nil {
			return err
		}
	}
	return upsertChangedFacts(ctx, tx, key, next, stored)
}

func upsertChangedFacts(ctx context.Context, tx *sql.Tx, key pa.BotKey, next, stored map[factKey]factRow) error {
	keys := make([]factKey, 0, len(next))
	for k := range next {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].collection != keys[j].collection {
			return keys[i].collection < keys[j].collection
		}
		return keys[i].member < keys[j].member
	})
	for _, k := range keys {
		r := next[k]
		if old, ok := stored[k]; ok && old.ord == r.ord && bytes.Equal(old.data, r.data) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_assistant_bot_facts(machine,bot,collection,member,ord,data) VALUES(?,?,?,?,?,?)
 ON CONFLICT(machine,bot,collection,member) DO UPDATE SET ord=excluded.ord,data=excluded.data`,
			key.MachineID, key.BotID, k.collection, k.member, r.ord, r.data); err != nil {
			return err
		}
	}
	return nil
}

// persistDirtyFacts encodes and upserts only the fact rows mutated during this
// commit, avoiding re-marshaling untouched historical facts and skipping the
// second full-table SELECT.
func persistDirtyFacts(ctx context.Context, tx *sql.Tx, a aggregate) error {
	if len(a.dirtyFacts) == 0 {
		return nil
	}
	next := make(map[factKey]factRow, len(a.dirtyFacts))
	var msgByID map[string]pa.Message
	for k := range a.dirtyFacts {
		var ord int64
		var v any
		var ok bool
		switch k.collection {
		case factMessages:
			if msgByID == nil {
				msgByID = make(map[string]pa.Message, len(a.dirtyFacts))
				for i := len(a.Messages) - 1; i >= 0; i-- {
					m := a.Messages[i]
					if a.dirtyFacts[factKey{factMessages, m.ID}] {
						msgByID[m.ID] = m
					}
				}
			}
			var m pa.Message
			if m, ok = msgByID[k.member]; ok {
				ord, v = m.Seq, m
			}
		case factTurns:
			var t pa.Turn
			if t, ok = a.Turns[k.member]; ok {
				v = t
			}
		case factBindings:
			var b pa.ExecutionBinding
			if b, ok = a.Bindings[k.member]; ok {
				v = b
			}
		case factPermissions:
			var p pa.PermissionOffer
			if p, ok = a.Permissions[k.member]; ok {
				v = p
			}
		case factWorkLinks:
			var w pa.WorkLink
			if w, ok = a.WorkLinks[k.member]; ok {
				v = w
			}
		}
		if !ok {
			if _, err := tx.ExecContext(ctx, `DELETE FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection=? AND member=?`,
				a.Bot.Key.MachineID, a.Bot.Key.BotID, k.collection, k.member); err != nil {
				return err
			}
			continue
		}
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		next[k] = factRow{ord: ord, data: data}
	}
	return upsertChangedFacts(ctx, tx, a.Bot.Key, next, a.loadedFacts)
}

// applyCommitMutation applies m to a and marks the exact fact keys it modified
// so persist can skip re-encoding untouched historical facts.
func applyCommitMutation(a *aggregate, m app.Mutation) error {
	oldMsgCount := len(a.Messages)
	agentChanged := m.ExpectedVersion > 0 && m.Bot != nil && m.Bot.Agent != a.Bot.Agent
	if err := applyMutation(a, m); err != nil {
		return err
	}
	if m.ExpectedVersion > 0 {
		markMutationDirtyFacts(a, m, oldMsgCount, agentChanged)
	}
	return nil
}

func prepareReceipt(m app.Mutation) (pa.Receipt, error) {
	result := m.Receipt
	if result.Command != (pa.Command{}) && result.Command != m.Command {
		return pa.Receipt{}, failure(pa.ScopeDenied, "receipt_command")
	}
	result.Command = m.Command
	if result.ID == "" {
		return pa.Receipt{}, failure(pa.Invalid, "receipt_id")
	}
	if !validEffect(result.State) {
		return pa.Receipt{}, failure(pa.Invalid, "receipt_state")
	}
	return result, nil
}

// markMutationDirtyFacts records the exact fact keys modified by applyMutation
// so persist can skip re-encoding untouched historical Messages and Turns.
func markMutationDirtyFacts(a *aggregate, m app.Mutation, oldMsgCount int, agentChanged bool) {
	dirty := map[factKey]bool{}
	if agentChanged {
		for id := range a.Bindings {
			dirty[factKey{factBindings, id}] = true
		}
	}
	if m.Binding != nil {
		dirty[factKey{factBindings, m.Binding.Fence.BindingID}] = true
	}
	for _, id := range m.AcknowledgeUnknown {
		dirty[factKey{factTurns, id}] = true
	}
	if m.Turn != nil {
		dirty[factKey{factTurns, m.Turn.ID}] = true
	}
	if m.QueuedMessageEdit != nil {
		dirty[factKey{factMessages, m.QueuedMessageEdit.ID}] = true
	}
	for i := oldMsgCount; i < len(a.Messages); i++ {
		dirty[factKey{factMessages, a.Messages[i].ID}] = true
	}
	for _, item := range a.addressed {
		dirty[factKey{factMessages, item.message.ID}] = true
	}
	for _, p := range m.Permissions {
		dirty[factKey{factPermissions, p.ID}] = true
	}
	for _, w := range m.WorkLinks {
		dirty[factKey{factWorkLinks, w.ID}] = true
	}
	a.dirtyFacts = dirty
}

func isEventOnlyMutation(m app.Mutation) bool {
	if m.ExpectedVersion <= 0 || len(m.Events) == 0 {
		return false
	}
	if m.QueuedMessageEdit != nil || m.StartFreshSession || m.DesignateLead ||
		m.ArtifactTitle != nil || len(m.DeleteLibraryFiles) != 0 || m.AgentRest != nil || m.ClearAgentRest != "" ||
		m.ClearLoginProfile != "" || m.ClearEngineLimitAgent != "" || m.ClearEngineLimitProfile != "" ||
		m.Routine != nil || m.RotateRoutineHook ||
		m.RoutineNotStarted || m.RoutineRun != nil || m.Bot != nil ||
		m.Conversation != nil || m.Turn != nil || len(m.AcknowledgeUnknown) != 0 ||
		m.Binding != nil || len(m.Messages) != 0 || len(m.Permissions) != 0 ||
		len(m.WorkLinks) != 0 || m.Memory != nil {
		return false
	}
	for _, e := range m.Events {
		switch e.Kind {
		case pa.TraceUpdated, pa.SourceUpdated, pa.FeatureDisabled:
		default:
			return false
		}
	}
	return true
}

// commitEventOnly persists high-frequency trace/source events without loading
// or re-encoding the Bot's full fact history. Only the Bot header and the
// single referenced Binding/Turn rows are read inside the transaction.
func (s *Store) commitEventOnly(ctx context.Context, tx *sql.Tx, m app.Mutation) (pa.Receipt, error) {
	a, err := loadHead(ctx, tx, m.Command.Key)
	if err != nil {
		return pa.Receipt{}, err
	}
	if a.Bot.Version != m.ExpectedVersion {
		return pa.Receipt{}, failure(pa.StaleVersion, "bot")
	}
	a.Turns = map[string]pa.Turn{}
	a.Bindings = map[string]pa.ExecutionBinding{}
	for _, e := range m.Events {
		if bid := e.Fence.BindingID; bid != "" {
			if _, ok := a.Bindings[bid]; !ok {
				var b pa.ExecutionBinding
				if err := loadFactMember(ctx, tx, m.Command.Key, factBindings, bid, &b); err == nil {
					a.Bindings[bid] = b
				} else if !errors.Is(err, sql.ErrNoRows) {
					return pa.Receipt{}, err
				}
			}
		}
		if e.Kind == pa.TraceUpdated && e.Trace != nil && e.Trace.TurnID != "" {
			tid := e.Trace.TurnID
			if _, ok := a.Turns[tid]; !ok {
				var t pa.Turn
				if err := loadFactMember(ctx, tx, m.Command.Key, factTurns, tid, &t); err == nil {
					a.Turns[tid] = t
				} else if !errors.Is(err, sql.ErrNoRows) {
					return pa.Receipt{}, err
				}
			}
		}
	}
	a.Bot.Version = m.ExpectedVersion + 1
	result, err := prepareReceipt(m)
	if err != nil {
		return pa.Receipt{}, err
	}
	if err = appendEvents(ctx, tx, &a, m.Events, &result, a.Conversation.ActiveTurnID); err != nil {
		return pa.Receipt{}, err
	}
	if err = persistHead(ctx, tx, a, m.ExpectedVersion); err != nil {
		return pa.Receipt{}, err
	}
	if err = writeReceipt(ctx, tx, result); err != nil {
		return pa.Receipt{}, err
	}
	if err = s.commitRoster(ctx, tx, m.Command.Key.MachineID); err != nil {
		return pa.Receipt{}, err
	}
	return result, nil
}
