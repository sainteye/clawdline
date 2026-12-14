package publish

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// SessionNoMovementSecondsLimit is the fleet-list policy for recent record
// movement. It says nothing about the quality or completion of the work.
const SessionNoMovementSecondsLimit = 1800

// SessionStatusIdentity holds the routing and scope identifiers for ss/.
type SessionStatusIdentity struct {
	MachineID           string `json:"machine_id"`
	SessionID           string `json:"session_id"`
	ExecutionGeneration string `json:"execution_generation,omitempty"`
	SnapshotGeneration  string `json:"snapshot_generation"`
	Assistant           string `json:"assistant,omitempty"`
	Backend             string `json:"backend,omitempty"`
	ExecutionMode       string `json:"execution_mode,omitempty"`
	ParentSessionID     string `json:"parent_session_id,omitempty"`
	MachineScope        bool   `json:"machine_scope,omitempty"`
	CoordinatorBound    bool   `json:"coordinator_bound,omitempty"`
}

// SessionStatusSource holds the observation provenance and freshness metadata.
type SessionStatusSource struct {
	Provenance string `json:"provenance"`
	ObservedAt int64  `json:"observed_at"`
	Freshness  string `json:"freshness"`
}

// SessionStatusSignals holds the scalar progress and agent counts for ss/.
type SessionStatusSignals struct {
	NoProgressAfterMS    int64  `json:"no_progress_after_ms"`
	NoMovement           *bool  `json:"no_movement,omitempty"`
	WaitingForReply      bool   `json:"waiting_for_reply,omitempty"`
	CompletedUnconfirmed bool   `json:"completed_unconfirmed,omitempty"`
	AttentionRequired    bool   `json:"attention_required,omitempty"`
	ProviderBlock        string `json:"provider_block,omitempty"`
	CloseBlocked         *bool  `json:"close_blocked,omitempty"`
	FailedAgentCount     *int64 `json:"failed_agent_count,omitempty"`
	RunningAgentCount    *int64 `json:"running_agent_count,omitempty"`
	AgentCountUnknown    bool   `json:"agent_count_unknown,omitempty"`
	// ContextPercent is how full the conversation's context window is, 0…100,
	// absent when the local row could not state it.
	ContextPercent *int64 `json:"context_percent,omitempty"`
	// ShellCount is how many shells and daemon callbacks the local row lists,
	// absent when that list could not be read.
	ShellCount *int64 `json:"shell_count,omitempty"`
}

// SessionStatus is the complete allowlist for ss/. Neither its type nor the
// constructor has a field for transcript, screen, menu, shell, Git, labels,
// working directory, or any text derived from a session's content.
type SessionStatus struct {
	SessionStatusIdentity
	State             string              `json:"state"`
	Source            SessionStatusSource `json:"source"`
	InventoryComplete bool                `json:"inventory_complete"`
	ProjectedAt       int64               `json:"projected_at"`
	LastMovementAt    int64               `json:"last_movement_at,omitempty"`
	// LastReplyAt is the row's activity.reply_at: the newest person message
	// or assistant answer, a time and nothing of its words. Unlike
	// LastMovementAt it is not coalesced, so an open conversation on a
	// status-only page moves when an answer lands while the row still says
	// working.
	LastReplyAt int64 `json:"last_reply_at,omitempty"`
	SessionStatusSignals
}

func projectSessionBackendAndMode(row map[string]any) (string, string) {
	backend, mode := "", ""
	if v, _ := row["backend"].(string); v == "tmux" || v == "iterm" || v == "ps" || v == "owned" || v == "claude_remote" {
		backend = v
	}
	if v, _ := row["execution_mode"].(string); v == "codex_review" || v == "codex_exec" || v == "claude_print" {
		mode = v
	}
	return backend, mode
}

func projectSessionSourceAndActivity(row map[string]any, at int64, out *SessionStatus) {
	if source, ok := row["source"].(map[string]any); ok {
		if v, _ := source["provenance"].(string); v == "tmux" || v == "iterm" || v == "ps" || v == "owned" {
			out.Source.Provenance = v
		}
		if v, _ := source["observed_at"].(float64); v > 0 {
			out.Source.ObservedAt = int64(v)
		}
		if v, _ := source["freshness"].(string); v == "current" || v == "unverified" || v == "missing" {
			out.Source.Freshness = v
		}
	}
	if activity, ok := row["activity"].(map[string]any); ok && activity["known"] == true {
		if v, ok := activity["at"].(float64); ok && v > 0 {
			out.LastMovementAt = int64(v)
		}
		if v, ok := activity["reply_at"].(float64); ok && v > 0 {
			out.LastReplyAt = int64(v)
		}
	}
	if out.Source.Freshness == "current" && out.LastMovementAt > 0 && at >= out.LastMovementAt {
		quiet := at-out.LastMovementAt >= SessionNoMovementSecondsLimit
		out.NoMovement = &quiet
	}
}

func projectSessionSignals(row map[string]any, out *SessionStatus) {
	if out.State == "waiting" {
		if menu, ok := row["menu"].(map[string]any); ok {
			if options, ok := menu["options"].([]any); ok && len(options) > 0 {
				screen, _ := row["screen_reading"].(string)
				menuSource, _ := menu["source"].(string)
				revision, _ := menu["revision"].(string)
				native := row["backend"] == "owned" && row["identity"] == "protocol" && revision != "" && menuSource == ""
				out.WaitingForReply = screen == "read" && menuSource == "" ||
					screen == "unavailable" && menuSource == "transcript" || native
			}
		}
	}
	if acceptance, ok := row["acceptance"].(map[string]any); ok && acceptance["state"] == "pending" && acceptance["phase"] == "done" {
		out.CompletedUnconfirmed = true
	}
	if row["work_person_needed"] == true {
		out.AttentionRequired = true
	}
	switch block := row["provider_block"]; block {
	case string(session.ProviderBlockModelCapacity), string(session.ProviderBlockSignInRequired):
		out.ProviderBlock = block.(string)
		out.AttentionRequired = true
	}
	if count, ok := row["attention_count"].(float64); ok && count > 0 {
		out.AttentionRequired = true
	}
	if closeability, ok := row["closeability"].(map[string]any); ok {
		if source, ok := closeability["source"].(map[string]any); ok && source["freshness"] == "current" {
			if state, _ := closeability["state"].(string); state == "blocked" || state == "safe" || state == "needs_attestation" {
				blocked := state == "blocked"
				out.CloseBlocked = &blocked
			}
		}
	}
}

func projectSessionCounts(row map[string]any, out *SessionStatus) {
	reading, _ := row["agents_reading"].(map[string]any)
	agents, _ := row["agents"].([]any)
	truncated, _ := reading["truncated"].(float64)
	known := reading["state"] == "complete" && truncated == 0
	running, failed := int64(0), int64(0)
	for _, agent := range agents {
		info, ok := agent.(map[string]any)
		if !ok {
			known = false
			continue
		}
		switch info["state"] {
		case "running":
			running++
		case "failed":
			failed++
		case "done":
		default:
			known = false
		}
	}
	if reading["state"] == "complete" && truncated == 0 {
		out.FailedAgentCount = &failed
	}
	if v, ok := row["context_percent"].(float64); ok && v >= 0 && v <= 100 && v == float64(int64(v)) {
		percent := int64(v)
		out.ContextPercent = &percent
	}
	if background, _ := row["background_reading"].(string); background != "unavailable" {
		shells, _ := row["shells"].([]any)
		omitted, _ := row["background_omitted"].(float64)
		count := int64(len(shells)) + int64(max(0, omitted))
		out.ShellCount = &count
	}
	if known {
		out.RunningAgentCount = &running
	} else {
		out.AgentCountUnknown = len(agents) > 0 || truncated > 0
	}
}

// ProjectSessionStatus copies scalar facts from a full local row into ss/.
func ProjectSessionStatus(machine, id string, row map[string]any, complete bool, at int64) SessionStatus {
	out := SessionStatus{
		SessionStatusIdentity: SessionStatusIdentity{MachineID: machine, SessionID: id},
		State:                 "unknown",
		Source:                SessionStatusSource{Freshness: "missing"},
		InventoryComplete:     complete,
		ProjectedAt:           at,
		SessionStatusSignals:  SessionStatusSignals{NoProgressAfterMS: SessionNoMovementSecondsLimit * 1000},
	}
	if row == nil {
		out.InventoryComplete = false
		return out
	}
	if v, _ := row["execution_generation"].(string); len(v) == 32 && strings.Trim(v, "0123456789abcdef") == "" {
		out.ExecutionGeneration = v
	}
	if v, _ := row["assistant"].(string); v == "claude" || v == "codex" || v == "antigravity" {
		out.Assistant = v
	}
	out.Backend, out.ExecutionMode = projectSessionBackendAndMode(row)
	out.MachineScope, _ = row["machine_scope"].(bool)
	_, out.CoordinatorBound = row["coordinator"].(map[string]any)
	if v, _ := row["state"].(string); v == "working" || v == "waiting" || v == "idle" || v == "unknown" {
		out.State = v
	}
	projectSessionSourceAndActivity(row, at, &out)
	if out.Source.Freshness != "current" {
		out.ExecutionGeneration = ""
		return out
	}
	projectSessionSignals(row, &out)
	projectSessionCounts(row, &out)
	return out
}

func statusRowKey(id string) string { return "ss/" + id }

var statusMarkerKey = statusRowKey(InventorySessionID)

// The pass id used to be a fresh random value, and every row carried it, so a
// pass had to restate the whole set: one row's clock moving re-sent nine rows
// that said exactly what the viewer already held (266 status frames per
// Session-hour in the replay). Derived, it changes only when the thing it
// names changes, which is what lets a row be left alone.
func statusGeneration(value any) string {
	sum := sha256.Sum256(mustJSON(value))
	return hex.EncodeToString(sum[:16])
}

// The viewer fetches one pinned list per machine when the presentation id
// changes. Include the original row's display facts in that id, but never
// in ss/: a line or shell update must wake the list without disclosing its
// words to a read_sessions-only viewer. The working clock is not news here
// either (WithoutElapsed).
func statusDisplayDigestInput(row map[string]any) map[string]any {
	line, _ := row["line"].(string)
	if row["state"] == "working" {
		line = session.WithoutElapsed(line)
	}
	return map[string]any{
		"line": line, "persona": row["persona"], "work_state": row["work_state"],
		"work_note": row["work_note"], "work_provenance": row["work_provenance"],
		"work_moved_by": row["work_moved_by"], "work_person_needed": row["work_person_needed"],
		"shells": row["shells"], "heavy_work": row["heavy_work"],
		"waiting_for": row["waiting_for"], "waiting_for_omitted": row["waiting_for_omitted"],
		"background_reading": row["background_reading"], "background_omitted": row["background_omitted"],
		"attention_count": row["attention_count"], "owed": row["owed"],
		"acceptance": row["acceptance"], "disposition": row["disposition"], "report_close": row["report_close"],
		"coordination": row["coordination"],
		"label":        row["label"], "cwd": row["cwd"], "icon": row["icon"], "bot_dispatch": row["bot_dispatch"],
		"project_key": row["project_key"],
		"menu":        row["menu"],
	}
}

func (p *Publisher) statusRowsForPass(reading sessionReading, ids []string) map[string]map[string]any {
	rows := make(map[string]map[string]any, len(reading.sessions))
	for _, row := range reading.sessions {
		if id, _ := row["id"].(string); id != "" {
			rows[id] = row
		}
	}
	for _, id := range ids {
		if rows[id] != nil {
			continue
		}
		var held struct {
			Session map[string]any `json:"session"`
		}
		if json.Unmarshal(p.index.held[id].body, &held) == nil && held.Session != nil {
			previous, _ := held.Session["source"].(map[string]any)
			held.Session["source"] = map[string]any{"freshness": "unverified", "observed_at": previous["observed_at"], "provenance": previous["provenance"]}
			rows[id] = held.Session
		}
	}
	return rows
}

// publishStatuses uses its own failure lane: an older relay that does not yet
// accept ss/ must not prevent the existing s/ inventory marker from moving.
// The shared inventory retained unverified ids because their source could not
// establish absence; their display ancestry is kept without advancing time or
// actionable facts.
func (p *Publisher) publishStatuses(ctx context.Context, reading sessionReading, ids []string) {
	if p.Publish == nil {
		return
	}
	complete := reading.whole()
	rows := p.statusRowsForPass(reading, ids)
	var at int64
	_ = json.Unmarshal(reading.at, &at)
	tasks := p.tasks.rows
	if tasks == nil {
		tasks = p.tasks.tasks
	}
	parents, causes := statusParents(rows, tasks, p.tasks.roots)
	p.noteChildParents(rows, parents, causes)

	statuses := make([]SessionStatus, 0, len(ids))
	executions := make([]string, 0, len(ids))
	parentIDs := make([]string, 0, len(ids))
	displays := make([]map[string]any, 0, len(ids))
	steadyDisplays := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		row := rows[id]
		status := ProjectSessionStatus(p.MachineID, id, row, complete, at)
		if status.Source.Freshness != "current" {
			if prior, ok := p.index.statusRows[id]; ok && prior.ExecutionGeneration != "" {
				generation, _ := row["execution_generation"].(string)
				if generation == "" || generation == prior.ExecutionGeneration {
					status = prior
					status.InventoryComplete = complete
					status.Source.Freshness = "unverified"
					status.WaitingForReply = false
					status.CloseBlocked = nil
					status.NoMovement = nil
				}
			}
		}
		status.ParentSessionID = parents[id]
		statuses = append(statuses, status)
		executions = append(executions, status.ExecutionGeneration)
		parentIDs = append(parentIDs, status.ParentSessionID)
		display := statusDisplayDigestInput(row)
		displays = append(displays, display)
		steadyDisplays = append(steadyDisplays, volatileFree(display))
	}

	pass := statusGeneration(struct {
		IDs        []string `json:"ids"`
		Executions []string `json:"executions"`
		Parents    []string `json:"parents"`
		Complete   bool     `json:"complete"`
	}{IDs: ids, Executions: executions, Parents: parentIDs, Complete: complete})
	p.pruneAbsentStatusRows(ids)
	if !p.publishStatusRows(ctx, ids, statuses, pass) {
		return
	}
	p.publishStatusMarker(ctx, at, complete, ids, pass, statusGeneration(displays), steadyDisplays)
}

func (p *Publisher) pruneAbsentStatusRows(ids []string) {
	if p.index.statusRows == nil {
		p.index.statusRows = map[string]SessionStatus{}
	}
	listed := make(map[string]bool, len(ids))
	for _, id := range ids {
		listed[id] = true
	}
	for id := range p.index.statusRows {
		if !listed[id] {
			p.forget(statusRowKey(id))
			delete(p.index.statusRows, id)
		}
	}
}

func (p *Publisher) publishStatusRows(ctx context.Context, ids []string, statuses []SessionStatus, pass string) bool {
	for i, id := range ids {
		status := statuses[i]
		status.SnapshotGeneration = pass
		identity := status
		identity.ProjectedAt = 0
		identity.Source.ObservedAt = 0
		steady := identity
		steady.LastMovementAt = 0
		steady.RunningAgentCount = nil
		steady.AgentCountUnknown = false
		steady.ContextPercent = nil
		steady.ShellCount = nil
		if !p.changedCoalesced(statusRowKey(id), mustJSON(identity), mustJSON(steady)) {
			continue
		}
		body, err := json.Marshal(status)
		if err != nil {
			p.forget(statusRowKey(id))
			return false
		}
		channel := "ss/" + cloudops.ChannelSegment(p.MachineID) + "/" + cloudops.ChannelSegment(id)
		if err := p.Publish(ctx, cloudport.SnapshotFrame{Channel: channel, Class: string(domaincloud.ClassStream), Payload: body}); err != nil {
			p.forget(statusRowKey(id))
			p.logf("cloud: the status row was not published: %v", err)
			return false
		}
		p.index.statusRows[id] = status
	}
	return true
}

func (p *Publisher) publishStatusMarker(ctx context.Context, at int64, complete bool, ids []string, pass, presentation string, steadyDisplays []map[string]any) {
	marker := struct {
		Inventory struct {
			Version  int      `json:"version"`
			Sessions []string `json:"sessions"`
		} `json:"inventory"`
		At                     int64  `json:"at"`
		Complete               bool   `json:"complete"`
		SnapshotGeneration     string `json:"snapshot_generation"`
		PresentationGeneration string `json:"presentation_generation"`
	}{At: at, Complete: complete, SnapshotGeneration: pass, PresentationGeneration: presentation}
	marker.Inventory.Version = 1
	marker.Inventory.Sessions = append([]string{}, ids...)
	type markerIdentity struct {
		IDs          []string `json:"ids"`
		Pass         string   `json:"pass"`
		Presentation string   `json:"presentation"`
		Complete     bool     `json:"complete"`
	}
	if !p.changedCoalesced(statusMarkerKey,
		mustJSON(markerIdentity{IDs: ids, Pass: pass, Presentation: presentation, Complete: complete}),
		mustJSON(markerIdentity{IDs: ids, Pass: pass, Presentation: statusGeneration(steadyDisplays), Complete: complete})) {
		p.index.statusPass = pass
		return
	}
	body, err := json.Marshal(marker)
	if err != nil {
		p.forget(statusMarkerKey)
		return
	}
	channel := "ss/" + cloudops.ChannelSegment(p.MachineID) + "/" + InventorySessionID
	if err := p.Publish(ctx, cloudport.SnapshotFrame{Channel: channel, Class: string(domaincloud.ClassStream), Payload: body}); err != nil {
		p.forget(statusMarkerKey)
		p.logf("cloud: the status inventory was not published: %v", err)
		return
	}
	p.index.statusPass = pass
}

func statusParents(rows map[string]map[string]any, tasks []map[string]any, kept map[string]string) (map[string]string, map[string]string) {
	parents := make(map[string]string)
	causes := make(map[string]string)
	conversations := conversationOwners(rows)
	for _, task := range tasks {
		child, _ := task["child"].(map[string]any)
		kid, _ := child["terminalId"].(string)
		if kid == "" || rows[kid] == nil || rows[kid]["machine_scope"] == true {
			continue
		}
		owner, cause := taskRootIn(task, rows, conversations)
		if owner == "" {
			owner = carriedRootIn(task, kept, rows)
		}
		if owner == kid {
			owner, cause = "", rootCauseIsTheChild
		}
		if owner != "" {
			parents[kid] = owner
			continue
		}
		if _, noted := causes[kid]; !noted && cause != rootCauseNoSession {
			causes[kid] = cause
		}
	}
	for kid := range parents {
		delete(causes, kid)
	}
	for id, row := range rows {
		if parents[id] != "" || row["machine_scope"] == true || row["coordinator"] != nil {
			continue
		}
		epic, _ := row["epic_parent"].(map[string]any)
		conversation, _ := epic["owner_session_id"].(string)
		if owner := conversations[conversation]; conversation != "" && owner != "" && owner != id {
			parents[id] = owner
		}
	}
	return parents, causes
}

func (p *Publisher) noteChildParents(rows map[string]map[string]any, parents, causes map[string]string) {
	if p.tasks.childCauses == nil {
		p.tasks.childCauses = map[string]string{}
	}
	for kid := range p.tasks.childCauses {
		switch {
		case parents[kid] != "" && rows[kid] != nil:
			p.logf("cloud: child %s is listed under %s again", kid, parents[kid])
			delete(p.tasks.childCauses, kid)
		case causes[kid] == "":
			delete(p.tasks.childCauses, kid)
		}
	}
	ids := make([]string, 0, len(causes))
	for kid := range causes {
		ids = append(ids, kid)
	}
	sort.Strings(ids)
	for _, kid := range ids {
		if p.tasks.childCauses[kid] == causes[kid] {
			continue
		}
		p.tasks.childCauses[kid] = causes[kid]
		p.logf("cloud: child %s has no listed parent: %s", kid, causes[kid])
	}
}
