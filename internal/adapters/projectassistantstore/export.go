package projectassistantstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"sort"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Archive adds an integrity manifest without changing the frozen port Export.
// SHA256 detects damaged transfer bytes; it is not a signature or authorization.
type Archive struct {
	Data     app.Export `json:"data"`
	Manifest Manifest   `json:"manifest"`
}
type Manifest struct {
	ContractVersion string `json:"contract_version"`
	SchemaVersion   int    `json:"schema_version"`
	SHA256          string `json:"sha256"`
}

func digest(data app.Export) (string, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
func (s *Store) ExportArchive(ctx context.Context, key pa.BotKey) (Archive, error) {
	data, err := s.Export(ctx, key)
	if err != nil {
		return Archive{}, err
	}
	sum, err := digest(data)
	return Archive{Data: data, Manifest: Manifest{ContractVersion: pa.ContractVersion, SchemaVersion: pa.SchemaVersion, SHA256: sum}}, err
}
func (s *Store) RestoreArchive(ctx context.Context, in Archive) error {
	sum, err := digest(in.Data)
	if err != nil {
		return err
	}
	if in.Manifest.ContractVersion != pa.ContractVersion || !SupportsArchiveSchema(in.Manifest.SchemaVersion) || in.Manifest.SchemaVersion != in.Data.SchemaVersion {
		return failure(pa.Unsupported, "manifest_version")
	}
	if sum != in.Manifest.SHA256 {
		return failure(pa.Invalid, "manifest_integrity")
	}
	return s.Restore(ctx, in.Data)
}

// Legacy exports retain their original facts and command identities. Restore
// validates both versions identically; the next export uses the current schema.
// SupportsArchiveSchema identifies versions the feature archive decoder can restore.
func SupportsArchiveSchema(version int) bool {
	return version >= 1 && version <= pa.SchemaVersion
}

// RestartHistoryStore reads only the Bot head and turn-scoped facts needed to
// decide whether an interrupted turn can be resumed, using the WAL reader pool
// instead of exporting the Bot's full history on the write handle.
type RestartHistoryStore struct{ reader *sql.DB }

func NewRestartHistoryStore(reader *sql.DB) *RestartHistoryStore {
	if reader == nil {
		return nil
	}
	return &RestartHistoryStore{reader: reader}
}

func (s *RestartHistoryStore) RestartCheckSnapshot(ctx context.Context, key pa.BotKey, turnID string) (app.Export, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return app.Export{}, err
	}
	defer tx.Rollback()
	a, err := loadHead(ctx, tx, key)
	if err != nil {
		return app.Export{}, err
	}
	out := app.Export{
		ContractVersion: pa.ContractVersion,
		SchemaVersion:   pa.SchemaVersion,
		Bot:             a.Bot,
		Conversation:    a.Conversation,
		Memory:          a.Memory,
		Turns:           []pa.Turn{},
		Permissions:     []pa.PermissionOffer{},
		WorkLinks:       []pa.WorkLink{},
		Events:          []pa.Event{},
		Receipts:        []pa.Receipt{},
	}
	var turnRaw []byte
	err = tx.QueryRowContext(ctx, `SELECT data FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection='Turns' AND member=?`,
		key.MachineID, key.BotID, turnID).Scan(&turnRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return app.Export{}, err
	}
	if err == nil {
		var t pa.Turn
		if err = json.Unmarshal(turnRaw, &t); err != nil {
			return app.Export{}, err
		}
		out.Turns = append(out.Turns, t)
	}
	rows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection='Permissions' AND `+
		safeJSONExtract("data", "$.turn_id")+`=?`, key.MachineID, key.BotID, turnID)
	if err != nil {
		return app.Export{}, err
	}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return app.Export{}, err
		}
		var offer pa.PermissionOffer
		if err = json.Unmarshal(raw, &offer); err != nil {
			rows.Close()
			return app.Export{}, err
		}
		out.Permissions = append(out.Permissions, offer)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return app.Export{}, err
	}
	rows.Close()

	rows, err = tx.QueryContext(ctx, `SELECT data FROM project_assistant_bot_facts WHERE machine=? AND bot=? AND collection='WorkLinks' AND CAST(`+
		safeJSONExtract("data", "$.turn_id")+` AS TEXT)=?`, key.MachineID, key.BotID, turnID)
	if err != nil {
		return app.Export{}, err
	}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return app.Export{}, err
		}
		var link pa.WorkLink
		if err = json.Unmarshal(raw, &link); err != nil {
			rows.Close()
			return app.Export{}, err
		}
		out.WorkLinks = append(out.WorkLinks, link)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return app.Export{}, err
	}
	rows.Close()

	rows, err = tx.QueryContext(ctx, `SELECT data FROM project_assistant_events WHERE machine=? AND bot=? AND `+
		safeJSONExtract("data", "$.kind")+`='trace_updated' AND `+
		safeJSONExtract("data", "$.trace.turn_id")+`=? AND `+
		safeJSONExtract("data", "$.trace.category")+`='tool_call' ORDER BY seq`,
		key.MachineID, key.BotID, turnID)
	if err != nil {
		return app.Export{}, err
	}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return app.Export{}, err
		}
		var e pa.Event
		if err = json.Unmarshal(raw, &e); err != nil {
			rows.Close()
			return app.Export{}, err
		}
		out.Events = append(out.Events, e)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return app.Export{}, err
	}
	rows.Close()

	rows, err = tx.QueryContext(ctx, `SELECT data FROM project_assistant_receipts WHERE machine=? AND bot=? AND operation=? AND `+
		safeJSONExtract("data", "$.resource_id")+`=?`,
		key.MachineID, key.BotID, string(pa.DispatchOperation), turnID)
	if err != nil {
		return app.Export{}, err
	}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return app.Export{}, err
		}
		var rec pa.Receipt
		if err = json.Unmarshal(raw, &rec); err != nil {
			rows.Close()
			return app.Export{}, err
		}
		out.Receipts = append(out.Receipts, rec)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return app.Export{}, err
	}
	rows.Close()
	return out, nil
}

func (s *Store) Export(ctx context.Context, key pa.BotKey) (app.Export, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return app.Export{}, err
	}
	defer tx.Rollback()
	a, err := load(ctx, tx, key)
	if err != nil {
		return app.Export{}, err
	}
	out := app.Export{ArtifactTitles: a.ArtifactTitles, ContractVersion: pa.ContractVersion, SchemaVersion: pa.SchemaVersion, Bot: a.Bot, Conversation: a.Conversation, Messages: a.Messages, Memory: a.Memory, Context: snapshot(a), Turns: []pa.Turn{}, Bindings: []pa.ExecutionBinding{}, Permissions: []pa.PermissionOffer{}, WorkLinks: []pa.WorkLink{}, MemoryEntries: []pa.MemoryEntry{}, ReadCursors: []pa.ReadCursor{}, Events: []pa.Event{}, Receipts: []pa.Receipt{}}
	for _, v := range a.Turns {
		out.Turns = append(out.Turns, v)
	}
	sort.Slice(out.Turns, func(i, j int) bool { return out.Turns[i].ID < out.Turns[j].ID })
	for _, v := range a.Bindings {
		out.Bindings = append(out.Bindings, v)
	}
	sort.Slice(out.Bindings, func(i, j int) bool { return out.Bindings[i].Fence.BindingID < out.Bindings[j].Fence.BindingID })
	for _, v := range a.Permissions {
		out.Permissions = append(out.Permissions, v)
	}
	sort.Slice(out.Permissions, func(i, j int) bool { return out.Permissions[i].ID < out.Permissions[j].ID })
	for _, v := range a.WorkLinks {
		out.WorkLinks = append(out.WorkLinks, v)
	}
	sort.Slice(out.WorkLinks, func(i, j int) bool { return out.WorkLinks[i].ID < out.WorkLinks[j].ID })
	for _, v := range a.Entries {
		out.MemoryEntries = append(out.MemoryEntries, v)
	}
	sort.Slice(out.MemoryEntries, func(i, j int) bool { return out.MemoryEntries[i].ID < out.MemoryEntries[j].ID })
	for _, v := range a.ReadCursors {
		out.ReadCursors = append(out.ReadCursors, v)
	}
	sort.Slice(out.ReadCursors, func(i, j int) bool { return out.ReadCursors[i].ReaderID < out.ReadCursors[j].ReaderID })
	rows, err := tx.QueryContext(ctx, `SELECT data FROM project_assistant_events WHERE machine=? AND bot=? ORDER BY seq`, key.MachineID, key.BotID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return out, err
		}
		var e pa.Event
		if err = json.Unmarshal(raw, &e); err != nil {
			rows.Close()
			return out, err
		}
		out.Events = append(out.Events, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT data FROM project_assistant_receipts WHERE machine=? AND bot=? ORDER BY operation,command_key`, key.MachineID, key.BotID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return out, err
		}
		var r pa.Receipt
		if err = json.Unmarshal(raw, &r); err != nil {
			rows.Close()
			return out, err
		}
		out.Receipts = append(out.Receipts, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	out.Routines, out.RoutineRuns, err = readRoutines(ctx, tx, key)
	if err != nil {
		return out, err
	}
	out.Exchanges, err = readExchanges(ctx, tx, key)
	if err != nil {
		return out, err
	}
	out.Groups, err = readMemberGroups(ctx, tx, key)
	if err != nil {
		return out, err
	}
	if len(out.Groups) > 0 {
		out.GroupSchemaVersion = GroupSchemaVersion
	}
	out.Reactions, err = exportReactions(ctx, tx, out.Messages)
	if err != nil {
		return out, err
	}
	return out, tx.Commit()
}

// Restore inserts a missing Bot and its complete journal. It never overwrites
// existing facts. Sequence/ID collisions reject the entire transaction. The
// supported disaster-recovery path restores into a caller-owned empty schema.
func (s *Store) Restore(ctx context.Context, in app.Export) error {
	if in.ContractVersion != pa.ContractVersion || !SupportsArchiveSchema(in.SchemaVersion) {
		return failure(pa.Unsupported, "export_version")
	}
	if in.SchemaVersion < 12 {
		for _, entry := range in.MemoryEntries {
			if entry.Kind != "" || entry.Title != "" || entry.Summary != "" {
				return failure(pa.Unsupported, "topic_memory_schema")
			}
		}
	}
	// A single-Bot archive cannot authorize a two-Bot replay. Preserve all
	// exchange facts on export and refuse this transfer boundary explicitly.
	if len(in.Exchanges) > 0 {
		return failure(pa.Unsupported, "collaboration_transfer")
	}
	// Group membership names other Bots; a single-Bot archive cannot
	// authorize recreating it. A tombstone carries no authority and is not
	// restored.
	if len(in.Groups) > 0 && in.GroupSchemaVersion != GroupSchemaVersion {
		return failure(pa.Unsupported, "group_export_version")
	}
	for _, g := range in.Groups {
		if !g.Group.Deleted {
			return failure(pa.Unsupported, "group_transfer")
		}
	}
	for _, m := range in.Messages {
		if m.Exchange != nil {
			return failure(pa.Unsupported, "collaboration_transfer")
		}
	}
	for _, t := range in.Turns {
		if t.ExchangeID != "" {
			return failure(pa.Unsupported, "collaboration_transfer")
		}
	}
	unlock := s.lock(in.Bot.Key)
	defer unlock()
	a := aggregate{ArtifactTitles: in.ArtifactTitles, Bot: in.Bot, Conversation: in.Conversation, Messages: in.Messages, Memory: in.Memory, Turns: map[string]pa.Turn{}, Bindings: map[string]pa.ExecutionBinding{}, Permissions: map[string]pa.PermissionOffer{}, WorkLinks: map[string]pa.WorkLink{}, Entries: map[string]pa.MemoryEntry{}, ReadCursors: map[string]pa.ReadCursor{}}
	for _, v := range in.Turns {
		a.Turns[v.ID] = v
	}
	for _, v := range in.Bindings {
		a.Bindings[v.Fence.BindingID] = v
	}
	for _, v := range in.Permissions {
		a.Permissions[v.ID] = v
	}
	for _, v := range in.WorkLinks {
		a.WorkLinks[v.ID] = v
	}
	for _, v := range in.MemoryEntries {
		a.Entries[v.ID] = v
	}
	for _, v := range in.ReadCursors {
		a.ReadCursors[v.ReaderID] = v
	}
	if len(a.Turns) != len(in.Turns) || len(a.Bindings) != len(in.Bindings) || len(a.Permissions) != len(in.Permissions) || len(a.WorkLinks) != len(in.WorkLinks) || len(a.Entries) != len(in.MemoryEntries) || len(a.ReadCursors) != len(in.ReadCursors) {
		return failure(pa.Invalid, "duplicate_export_fact")
	}
	if err := validateAggregate(a); err != nil {
		return err
	}
	if !reflect.DeepEqual(snapshot(a), in.Context) {
		return failure(pa.ContextStale, "export_context")
	}
	last := int64(0)
	eventIDs := map[string]bool{}
	eventSeqs := map[int64]bool{}
	for _, e := range in.Events {
		if err := pa.ValidateEvent(e); err != nil {
			return err
		}
		if e.Fence.Key != a.Bot.Key || e.Fence.Project != a.Bot.Project || e.Fence.ConversationID != a.Conversation.ID {
			return failure(pa.ScopeDenied, "export_event")
		}
		if e.Seq <= last || eventIDs[e.ID] {
			return failure(pa.Invalid, "export_event_order")
		}
		last = e.Seq
		eventIDs[e.ID] = true
		eventSeqs[e.Seq] = true
		if e.Fence.Generation < 0 || e.Fence.Generation > a.Conversation.Generation {
			return failure(pa.StaleGeneration, "export_event")
		}
		if e.Fence.BindingID != "" {
			binding, ok := a.Bindings[e.Fence.BindingID]
			if !ok || binding.Fence != e.Fence {
				return failure(pa.ScopeDenied, "export_event_binding")
			}
		} else if e.Fence.Generation != 0 {
			return failure(pa.Invalid, "export_event_binding")
		}
		// Historical events retain old versions, but never a different authority.
		if e.Message != nil && e.Message.Fence != e.Fence || e.Turn != nil && e.Turn.Fence != e.Fence || e.Permission != nil && e.Permission.Fence != e.Fence || e.Work != nil && e.Work.Fence != e.Fence {
			return failure(pa.ScopeDenied, "export_event_payload")
		}
		if e.Memory != nil && (e.Memory.Key != a.Bot.Key || e.Memory.Project != a.Bot.Project || e.Memory.Revision > a.Memory.Revision) {
			return failure(pa.ScopeDenied, "export_memory_event")
		}
		if e.Bot != nil && (e.Bot.Bot.Key != a.Bot.Key || e.Bot.Bot.Project != a.Bot.Project) {
			return failure(pa.ScopeDenied, "export_bot_event")
		}
		if e.Read != nil && (e.Read.Key != a.Bot.Key || e.Read.ConversationID != a.Conversation.ID) {
			return failure(pa.ScopeDenied, "export_read_event")
		}
		if e.Source != nil && e.Source.MachineID != a.Bot.Key.MachineID {
			return failure(pa.ScopeDenied, "export_source_event")
		}
		if e.Source != nil {
			for _, c := range e.Source.Capabilities {
				if c.Key != a.Bot.Key || c.Project != a.Bot.Project {
					return failure(pa.ScopeDenied, "export_source_capability")
				}
			}
		}
		if e.Bot != nil {
			if e.Bot.ReadCursor.Key != (pa.BotKey{}) && e.Bot.ReadCursor.Key != a.Bot.Key || e.Bot.ReadCursor.ConversationID != "" && e.Bot.ReadCursor.ConversationID != a.Conversation.ID || e.Bot.Source.MachineID != "" && e.Bot.Source.MachineID != a.Bot.Key.MachineID {
				return failure(pa.ScopeDenied, "export_summary")
			}
			for _, c := range e.Bot.Source.Capabilities {
				if c.Key != a.Bot.Key || c.Project != a.Bot.Project {
					return failure(pa.ScopeDenied, "export_summary_capability")
				}
			}
		}
		if e.Trace != nil {
			turn, ok := a.Turns[e.Trace.TurnID]
			if !ok || turn.Fence != e.Fence {
				return failure(pa.ScopeDenied, "export_trace")
			}
		}
	}
	receiptIDs := map[string]bool{}
	commands := map[string]bool{}
	for _, r := range in.Receipts {
		if _, err := pa.DecideReplay(r.Command, nil); err != nil {
			return err
		}
		key := string(r.Command.Operation) + "/" + r.Command.IdempotencyKey
		if r.Command.Key != a.Bot.Key || r.ID == "" || receiptIDs[r.ID] || commands[key] || !validEffect(r.State) || r.EventSeq < 0 || r.EventSeq != 0 && !eventSeqs[r.EventSeq] {
			return failure(pa.Invalid, "export_receipt")
		}
		receiptIDs[r.ID] = true
		commands[key] = true
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM project_assistant_bots WHERE machine=? AND bot=?`, a.Bot.Key.MachineID, a.Bot.Key.BotID).Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return failure(pa.IdempotencyConflict, "restore_bot")
	}
	if err = restoreReactions(ctx, tx, a, in.Reactions); err != nil {
		return err
	}
	if a.Bot.Lead {
		var hasLead bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_assistant_bots WHERE machine=?
			AND json_extract(CAST(data AS TEXT),'$.BackgroundOwner') IS NULL
			AND json_extract(CAST(data AS TEXT),'$.Bot.lead')=1)`, a.Bot.Key.MachineID).Scan(&hasLead); err != nil {
			return err
		}
		if hasLead {
			return failure(pa.StaleVersion, "lead_sidebar")
		}
		if err = markLeadSetup(ctx, tx, a.Bot.Key.MachineID); err != nil {
			return err
		}
	}
	if err = persist(ctx, tx, a, 0); err != nil {
		return err
	}
	for _, d := range in.Routines {
		if err = applyRoutines(ctx, tx, a, app.Mutation{Routine: &d}); err != nil {
			return err
		}
	}
	for _, r := range in.RoutineRuns {
		if err = applyRoutines(ctx, tx, a, app.Mutation{RoutineRun: &r}); err != nil {
			return err
		}
	}
	for _, e := range in.Events {
		raw, e2 := json.Marshal(e)
		if e2 != nil {
			return e2
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO project_assistant_events(seq,machine,bot,event_id,data) VALUES(?,?,?,?,?)`, e.Seq, a.Bot.Key.MachineID, a.Bot.Key.BotID, e.ID, raw); err != nil {
			return err
		}
	}
	for _, r := range in.Receipts {
		if err = writeReceipt(ctx, tx, r); err != nil {
			return err
		}
	}
	return s.commitRoster(ctx, tx, a.Bot.Key.MachineID)
}
