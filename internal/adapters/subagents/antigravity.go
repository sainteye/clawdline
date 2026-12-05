package subagents

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type antigravitySpawn struct {
	ID        string
	What      string
	Type      string
	Model     string
	At        time.Time
	RevivedAt time.Time
}

type antigravityPendingTool struct {
	IsInvoke bool
	Role     string
	TypeName string
	Model    string
	At       time.Time
}

type antigravityVerdict struct {
	State  session.AgentState
	Result string
	At     time.Time
}

type antigravityCache struct {
	offset       int64
	spawns       []antigravitySpawn
	pending      []antigravityPendingTool
	verdicts     map[string]antigravityVerdict
	msgDirSeen   bool
	msgDirMod    time.Time
	msgVerdicts  map[string]antigravityVerdict
	msgStoppedAt time.Time
	used         uint64
}

func oldestAntigravity(rows map[string]antigravityCache) string {
	key, at := "", ^uint64(0)
	for k, v := range rows {
		if v.used < at {
			key, at = k, v.used
		}
	}
	return key
}

func isUUID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, c := range id {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		default:
			return false
		}
	}
	return true
}

func (r *Reader) antigravityRecord(s session.Session, cost *Measurement) (recordPath, brainDir string, reason session.AgentUnknownReason, ok bool) {
	if !isUUID(s.ConversationID) {
		return "", "", session.AgentsNoRecord, false
	}
	candidates := make([]string, 0, 3)
	if resolve := r.recordResolver(); resolve != nil {
		if p := resolve(s); p != "" {
			candidates = append(candidates, p)
		}
	}
	appDirs := []string{"antigravity-cli", "antigravity-acp"}
	if s.Backend == session.BackendOwned {
		appDirs = []string{"antigravity-acp", "antigravity-cli"}
	}
	for _, appDir := range appDirs {
		if p, valid := transcript.AntigravityPathForApp(r.Home, appDir, s.ConversationID); valid {
			candidates = append(candidates, p)
		}
	}
	seen := map[string]bool{}
	for _, p := range candidates {
		if seen[p] {
			continue
		}
		seen[p] = true
		cost.Stats++
		st, err := os.Lstat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", "", session.AgentsUnreadable, false
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return "", "", session.AgentsUnrecognized, false
		}
		// Path structure: <brainDir>/<conversationID>/.system_generated/logs/transcript_full.jsonl
		brain := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(p))))
		return p, brain, "", true
	}
	return "", "", session.AgentsNoRecord, false
}

func (r *Reader) readAntigravity(s session.Session, cost *Measurement) ([]session.Agent, session.AgentReading) {
	record, brainDir, reason, ok := r.antigravityRecord(s, cost)
	if !ok {
		return nil, unknown(reason)
	}
	state, ok := r.readAntigravityParent(record, brainDir, s.ConversationID, cost)
	if !ok {
		return nil, unknown(session.AgentsUnreadable)
	}
	if len(state.spawns) == 0 {
		return nil, session.AgentReading{State: session.AgentsComplete}
	}
	now := r.Now()
	agents := make([]session.Agent, 0, len(state.spawns))
	for _, sp := range state.spawns {
		agent, keep, readErr := r.resolveAntigravitySpawn(sp, state, brainDir, now, cost)
		if readErr != "" {
			return nil, unknown(readErr)
		}
		if keep {
			agents = append(agents, agent)
		}
	}
	sort.SliceStable(agents, func(i, j int) bool {
		ri, rj := agents[i].State == session.AgentRunning, agents[j].State == session.AgentRunning
		if ri != rj {
			return ri
		}
		return agents[i].At.After(agents[j].At)
	})
	omitted := max(0, len(agents)-MaximumShown)
	if len(agents) > MaximumShown {
		agents = agents[:MaximumShown]
	}
	return agents, session.AgentReading{State: session.AgentsComplete, Truncated: omitted}
}

func (r *Reader) resolveAntigravitySpawn(
	sp antigravitySpawn,
	parent antigravityCache,
	brainDir string,
	now time.Time,
	cost *Measurement,
) (session.Agent, bool, session.AgentUnknownReason) {
	effectiveStart := sp.At
	if sp.RevivedAt.After(effectiveStart) {
		effectiveStart = sp.RevivedAt
	}
	at := effectiveStart
	state := session.AgentRunning
	result := ""

	// Check parent log verdict and messages/ verdict; newest verdict at/after effectiveStart wins.
	var best *antigravityVerdict
	for _, src := range []map[string]antigravityVerdict{parent.verdicts, parent.msgVerdicts} {
		if v, ok := src[sp.ID]; ok && !v.At.Before(effectiveStart) {
			if best == nil || v.At.After(best.At) {
				copy := v
				best = &copy
			}
		}
	}
	if best != nil {
		state = best.State
		result = best.Result
		if best.At.After(at) {
			at = best.At
		}
	} else if parent.msgStoppedAt.After(effectiveStart) {
		state = session.AgentFailed
		if parent.msgStoppedAt.After(at) {
			at = parent.msgStoppedAt
		}
	}

	// Skip subagent log I/O when a parent verdict or global stop already settled past settleWindow.
	if state != session.AgentRunning && !at.IsZero() && now.Sub(at) > settleWindow {
		return session.Agent{}, false, ""
	}

	// Read subagent's own transcript tail for live activity and self-reported completion.
	doing := ""
	subLog := filepath.Join(brainDir, sp.ID, ".system_generated", "logs", "transcript_full.jsonl")
	cost.Stats++
	st, err := os.Lstat(subLog)
	switch {
	case err == nil:
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return session.Agent{}, false, session.AgentsUnrecognized
		}
		if act, ok := r.readAntigravityActivity(subLog, st, cost); ok {
			if !act.TailAt.IsZero() {
				if act.TailAt.After(at) {
					at = act.TailAt
				}
			} else if st.ModTime().After(at) {
				at = st.ModTime()
			}
			if state == session.AgentRunning && act.TailState != "" && !act.TailAt.Before(effectiveStart) {
				state = act.TailState
				if result == "" {
					result = act.TailResult
				}
			}
			if state == session.AgentRunning {
				doing = act.Doing
			}
		} else if st.ModTime().After(at) {
			at = st.ModTime()
		}
	case errors.Is(err, os.ErrNotExist):
		// Newly created subagent may not have written its first step yet.
	default:
		return session.Agent{}, false, session.AgentsUnreadable
	}

	if state == session.AgentRunning {
		if !at.IsZero() && now.Sub(at) >= liveWindow {
			return session.Agent{}, false, ""
		}
	} else {
		if !at.IsZero() && now.Sub(at) > settleWindow {
			return session.Agent{}, false, ""
		}
	}
	agentType := sp.Type
	if agentType == "" {
		agentType = "subagent"
	}
	model := sp.Model
	if strings.EqualFold(model, "inherit") {
		model = ""
	}
	return session.Agent{
		ID:     sp.ID,
		What:   sp.What,
		Type:   agentType,
		Model:  model,
		Depth:  1,
		State:  state,
		Doing:  doing,
		Result: result,
		At:     at,
	}, true, ""
}

func (r *Reader) antigravityAgentPath(s session.Session, id string) (string, bool) {
	if !isUUID(id) || !isUUID(s.ConversationID) || id == s.ConversationID {
		return "", false
	}
	cost := Measurement{}
	record, brainDir, _, ok := r.antigravityRecord(s, &cost)
	if !ok {
		return "", false
	}
	state, ok := r.readAntigravityParent(record, brainDir, s.ConversationID, &cost)
	if !ok {
		return "", false
	}
	owned := false
	for _, sp := range state.spawns {
		if sp.ID == id {
			owned = true
			break
		}
	}
	if !owned {
		return "", false
	}
	candidate := filepath.Join(brainDir, id, ".system_generated", "logs", "transcript_full.jsonl")
	path, ok := contained(brainDir, candidate)
	if !ok {
		return "", false
	}
	// Verify every path component under home is free of symlinks.
	appDir := filepath.Base(filepath.Dir(brainDir))
	homeDir := filepath.Dir(filepath.Dir(filepath.Dir(brainDir)))
	if safe, valid := transcript.AntigravityPathForApp(homeDir, appDir, id); !valid || safe != path {
		return "", false
	}
	return path, true
}

func (r *Reader) readAntigravityParent(recordPath, brainDir, parentID string, cost *Measurement) (antigravityCache, bool) {
	r.mu.Lock()
	seen, had := r.antigravity[recordPath]
	r.mu.Unlock()

	cost.Stats++
	st, err := os.Stat(recordPath)
	if err != nil {
		return antigravityCache{}, false
	}
	if !had || st.Size() < seen.offset {
		seen = antigravityCache{
			verdicts:    map[string]antigravityVerdict{},
			msgVerdicts: map[string]antigravityVerdict{},
		}
	}
	if seen.verdicts == nil {
		seen.verdicts = map[string]antigravityVerdict{}
	}
	if seen.msgVerdicts == nil {
		seen.msgVerdicts = map[string]antigravityVerdict{}
	}
	if st.Size() > seen.offset {
		f, err := os.Open(recordPath)
		if err != nil {
			return antigravityCache{}, false
		}
		defer f.Close()
		if _, err := f.Seek(seen.offset, io.SeekStart); err != nil {
			return antigravityCache{}, false
		}
		reader := bufio.NewReaderSize(f, 256<<10)
		for {
			line, readErr := reader.ReadBytes('\n')
			if len(line) > 0 && line[len(line)-1] == '\n' {
				seen.offset += int64(len(line))
				cost.Bytes += int64(len(line))
				applyAntigravityParentLine(&seen, parentID, line)
			}
			if readErr != nil {
				if readErr != io.EOF {
					return antigravityCache{}, false
				}
				break
			}
		}
		cost.Opened++
	}

	// Refresh messages/ directory only when its mtime changes.
	msgDir := filepath.Join(brainDir, parentID, ".system_generated", "messages")
	cost.Stats++
	mst, err := os.Lstat(msgDir)
	if err == nil && mst.IsDir() && mst.Mode()&os.ModeSymlink == 0 {
		if !seen.msgDirSeen || !mst.ModTime().Equal(seen.msgDirMod) {
			verdicts, stoppedAt := readAntigravityMessagesDir(msgDir, cost)
			seen.msgVerdicts = verdicts
			seen.msgStoppedAt = stoppedAt
			seen.msgDirMod = mst.ModTime()
			seen.msgDirSeen = true
		}
	}

	r.mu.Lock()
	r.clock++
	seen.used = r.clock
	r.antigravity[recordPath] = cloneAntigravityCache(seen)
	r.trimLocked()
	r.mu.Unlock()
	return seen, true
}

func cloneAntigravityCache(in antigravityCache) antigravityCache {
	out := in
	out.spawns = append([]antigravitySpawn(nil), in.spawns...)
	out.pending = append([]antigravityPendingTool(nil), in.pending...)
	out.verdicts = make(map[string]antigravityVerdict, len(in.verdicts))
	for k, v := range in.verdicts {
		out.verdicts[k] = v
	}
	out.msgVerdicts = make(map[string]antigravityVerdict, len(in.msgVerdicts))
	for k, v := range in.msgVerdicts {
		out.msgVerdicts[k] = v
	}
	return out
}

func applyAntigravityParentLine(state *antigravityCache, parentID string, line []byte) {
	if !bytes.Contains(line, []byte("invoke_subagent")) &&
		!bytes.Contains(line, []byte("Created the following subagent:")) &&
		!bytes.Contains(line, []byte("manage_subagents")) &&
		!bytes.Contains(line, []byte("send_message")) &&
		!bytes.Contains(line, []byte("SYSTEM_MESSAGE")) &&
		!bytes.Contains(line, []byte("PLANNER_RESPONSE")) &&
		!bytes.Contains(line, []byte("GENERIC")) {
		return
	}
	var row struct {
		Source    string `json:"source"`
		Type      string `json:"type"`
		Status    string `json:"status"`
		CreatedAt string `json:"created_at"`
		Content   string `json:"content"`
		Tools     []struct {
			Name string          `json:"name"`
			Args json.RawMessage `json:"args"`
		} `json:"tool_calls"`
	}
	if json.Unmarshal(bytes.TrimSpace(line), &row) != nil {
		return
	}
	at, _ := time.Parse(time.RFC3339Nano, row.CreatedAt)

	switch {
	case row.Source == "MODEL" && row.Type == "PLANNER_RESPONSE":
		state.pending = state.pending[:0]
		for _, tc := range row.Tools {
			switch tc.Name {
			case "invoke_subagent":
				var args struct {
					Role     string `json:"Role"`
					TypeName string `json:"TypeName"`
					Model    string `json:"Model"`
				}
				_ = json.Unmarshal(tc.Args, &args)
				state.pending = append(state.pending, antigravityPendingTool{
					IsInvoke: true, Role: args.Role, TypeName: args.TypeName, Model: args.Model, At: at,
				})
			case "manage_subagents":
				var args struct {
					Action          string   `json:"Action"`
					ConversationIds []string `json:"ConversationIds"`
				}
				_ = json.Unmarshal(tc.Args, &args)
				if args.Action == "kill_all" {
					markAllActiveStopped(state, at)
				} else if args.Action == "kill" {
					for _, cid := range args.ConversationIds {
						if isUUID(cid) {
							recordAntigravityVerdict(state.verdicts, cid, antigravityVerdict{State: session.AgentFailed, At: at})
						}
					}
				}
				state.pending = append(state.pending, antigravityPendingTool{})
			case "send_message":
				var args struct {
					Recipient string `json:"Recipient"`
				}
				_ = json.Unmarshal(tc.Args, &args)
				if isUUID(args.Recipient) {
					for i := range state.spawns {
						if state.spawns[i].ID == args.Recipient && at.After(state.spawns[i].RevivedAt) {
							state.spawns[i].RevivedAt = at
						}
					}
				}
				state.pending = append(state.pending, antigravityPendingTool{})
			default:
				state.pending = append(state.pending, antigravityPendingTool{})
			}
		}

	case row.Source == "MODEL" && row.Type == "GENERIC":
		var popped antigravityPendingTool
		hasPopped := false
		if len(state.pending) > 0 {
			popped = state.pending[0]
			state.pending = state.pending[1:]
			hasPopped = true
		}
		if subID, ok := extractCreatedSubagentID(row.Content); ok && subID != parentID {
			meta := popped
			if !hasPopped || !meta.IsInvoke {
				for idx, p := range state.pending {
					if p.IsInvoke {
						meta = p
						state.pending = append(state.pending[:idx], state.pending[idx+1:]...)
						break
					}
				}
			}
			spawnAt := at
			if spawnAt.IsZero() {
				spawnAt = meta.At
			}
			upsertAntigravitySpawn(state, antigravitySpawn{
				ID:    subID,
				What:  meta.Role,
				Type:  meta.TypeName,
				Model: meta.Model,
				At:    spawnAt,
			})
		}

	case row.Source == "SYSTEM" && row.Type == "SYSTEM_MESSAGE":
		sender, msgAt, body, ok := parseAntigravitySystemMessage(row.Content)
		if !ok {
			return
		}
		if msgAt.IsZero() {
			msgAt = at
		}
		if sender == "system" && isSubagentsStoppedNotice(body) {
			markAllActiveStopped(state, msgAt)
		} else if isUUID(sender) && sender != parentID {
			recordAntigravityVerdict(state.verdicts, sender, antigravityVerdict{
				State:  session.AgentDone,
				Result: firstLine(body),
				At:     msgAt,
			})
		}
	}
}

func markAllActiveStopped(state *antigravityCache, at time.Time) {
	for _, sp := range state.spawns {
		effectiveStart := sp.At
		if sp.RevivedAt.After(effectiveStart) {
			effectiveStart = sp.RevivedAt
		}
		if v, exists := state.verdicts[sp.ID]; exists && !v.At.Before(effectiveStart) {
			continue
		}
		recordAntigravityVerdict(state.verdicts, sp.ID, antigravityVerdict{State: session.AgentFailed, At: at})
	}
}

func recordAntigravityVerdict(dst map[string]antigravityVerdict, id string, v antigravityVerdict) {
	if prev, ok := dst[id]; !ok || !v.At.Before(prev.At) {
		dst[id] = v
	}
}

func upsertAntigravitySpawn(state *antigravityCache, sp antigravitySpawn) {
	for i := range state.spawns {
		if state.spawns[i].ID == sp.ID {
			if sp.What != "" {
				state.spawns[i].What = sp.What
			}
			if sp.Type != "" {
				state.spawns[i].Type = sp.Type
			}
			if sp.Model != "" {
				state.spawns[i].Model = sp.Model
			}
			if sp.At.After(state.spawns[i].At) {
				state.spawns[i].At = sp.At
			}
			return
		}
	}
	state.spawns = append(state.spawns, sp)
}

func extractCreatedSubagentID(content string) (string, bool) {
	const marker = "Created the following subagent:"
	_, rest, ok := strings.Cut(content, marker)
	if !ok {
		return "", false
	}
	start := strings.IndexByte(rest, '{')
	if start < 0 {
		return "", false
	}
	dec := json.NewDecoder(strings.NewReader(rest[start:]))
	var payload struct {
		ConversationID string `json:"conversationId"`
	}
	if err := dec.Decode(&payload); err != nil || !isUUID(payload.ConversationID) {
		return "", false
	}
	return payload.ConversationID, true
}

func parseAntigravitySystemMessage(content string) (sender string, at time.Time, body string, ok bool) {
	const open, closeTag = "<SYSTEM_MESSAGE>", "</SYSTEM_MESSAGE>"
	beforeClose, _, found := strings.Cut(content, closeTag)
	if !found {
		return "", time.Time{}, "", false
	}
	idx := strings.LastIndex(beforeClose, open)
	if idx < 0 {
		return "", time.Time{}, "", false
	}
	block := strings.TrimSpace(beforeClose[idx+len(open):])
	if !strings.HasPrefix(block, "[Message] ") {
		return "", time.Time{}, "", false
	}
	if _, afterTS, hasTS := strings.Cut(block, "timestamp="); hasTS {
		if tsText, _, hasSpace := strings.Cut(afterTS, " "); hasSpace {
			at, _ = time.Parse(time.RFC3339Nano, tsText)
		}
	}
	_, afterSender, found := strings.Cut(block, "sender=")
	if !found {
		return "", time.Time{}, "", false
	}
	sender, tail, found := strings.Cut(afterSender, " ")
	if !found || sender == "" {
		return "", time.Time{}, "", false
	}
	_, body, found = strings.Cut(tail, "content=")
	if !found {
		return "", time.Time{}, "", false
	}
	return sender, at, strings.TrimSpace(body), true
}

func isSubagentsStoppedNotice(body string) bool {
	return strings.Contains(body, "All your subagents and background tasks have been stopped")
}

func readAntigravityMessagesDir(dir string, cost *Measurement) (map[string]antigravityVerdict, time.Time) {
	verdicts := map[string]antigravityVerdict{}
	var stoppedAt time.Time
	entries, err := os.ReadDir(dir)
	if err != nil {
		return verdicts, stoppedAt
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || name == "read.json" || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		fp := filepath.Join(dir, name)
		cost.Stats++
		st, err := os.Lstat(fp)
		if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() || st.Size() > 1<<20 {
			continue
		}
		f, err := os.Open(fp)
		if err != nil {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(f, 1<<20))
		_ = f.Close()
		cost.Opened++
		cost.Bytes += int64(len(raw))
		if err != nil {
			continue
		}
		var msg struct {
			Sender    string `json:"sender"`
			Timestamp string `json:"timestamp"`
			Content   string `json:"content"`
		}
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		ts, _ := time.Parse(time.RFC3339Nano, msg.Timestamp)
		if ts.IsZero() {
			ts = st.ModTime()
		}
		if msg.Sender == "system" && isSubagentsStoppedNotice(msg.Content) {
			if ts.After(stoppedAt) {
				stoppedAt = ts
			}
			continue
		}
		if isUUID(msg.Sender) {
			recordAntigravityVerdict(verdicts, msg.Sender, antigravityVerdict{
				State:  session.AgentDone,
				Result: firstLine(msg.Content),
				At:     ts,
			})
		}
	}
	return verdicts, stoppedAt
}

func (r *Reader) readAntigravityActivity(path string, st os.FileInfo, cost *Measurement) (agentActivity, bool) {
	r.mu.Lock()
	if hit, ok := r.doings[path]; ok && hit.size == st.Size() && hit.mod.Equal(st.ModTime()) {
		r.clock++
		hit.used = r.clock
		r.doings[path] = hit
		r.mu.Unlock()
		return hit.value, true
	}
	r.mu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return agentActivity{}, false
	}
	defer f.Close()
	start := st.Size() - latestToolWindow
	if start < 0 {
		start = 0
	}
	data := make([]byte, st.Size()-start)
	n, err := f.ReadAt(data, start)
	cost.Opened++
	cost.Bytes += int64(n)
	if err != nil && err != io.EOF {
		return agentActivity{}, false
	}
	data = data[:n]
	if start > 0 {
		if cut := bytes.IndexByte(data, '\n'); cut >= 0 {
			data = data[cut+1:]
		}
	}
	value := latestAntigravityActivity(data)
	r.mu.Lock()
	r.clock++
	r.doings[path] = doingCache{size: st.Size(), mod: st.ModTime(), value: value, used: r.clock}
	r.trimLocked()
	r.mu.Unlock()
	return value, true
}

func latestAntigravityActivity(data []byte) agentActivity {
	latest := agentActivity{}
	pending := 0
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var row struct {
			Source    string `json:"source"`
			Type      string `json:"type"`
			Status    string `json:"status"`
			CreatedAt string `json:"created_at"`
			Content   string `json:"content"`
			Error     string `json:"error"`
			Tools     []struct {
				Name string `json:"name"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(trimmed, &row) != nil || row.Source == "" || row.Type == "" {
			continue
		}
		if at, err := time.Parse(time.RFC3339Nano, row.CreatedAt); err == nil && at.After(latest.TailAt) {
			latest.TailAt = at
		}
		latest.TailState = ""
		latest.TailResult = ""
		switch {
		case row.Source == "MODEL" && row.Type == "PLANNER_RESPONSE":
			pending = len(row.Tools)
			for _, tc := range row.Tools {
				if tc.Name != "" {
					latest.Doing = tc.Name
				}
			}
			if row.Status == "ERROR" || row.Status == "INVALID" || row.Error != "" {
				pending = 0
				latest.TailState = session.AgentFailed
				latest.TailResult = firstLine(row.Error)
			} else if row.Status == "DONE" && len(row.Tools) == 0 {
				latest.TailState = session.AgentDone
				latest.TailResult = firstLine(row.Content)
			}
		case row.Source == "MODEL" && row.Type == "GENERIC":
			if row.Status != "RUNNING" && pending > 0 {
				pending--
			}
		default:
			pending = 0
		}
	}
	latest.PendingTools = pending > 0
	return latest
}

// LatestActiveAntigravitySubagent inspects the parent's native log and answers
// the newest activity time among subagents that are still running within
// activeWindow (or within liveWindow while a subagent is waiting on its own
// in-flight tool call). The inactivity watchdog uses this so a long-running
// subagent does not cause the parent turn to be cancelled at three minutes.
func LatestActiveAntigravitySubagent(parentLogPath, parentConvID string, now time.Time, activeWindow time.Duration) (time.Time, bool) {
	if parentLogPath == "" || !isUUID(parentConvID) || activeWindow <= 0 {
		return time.Time{}, false
	}
	brainDir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(parentLogPath))))
	r := &Reader{
		Now:         func() time.Time { return now },
		limit:       MaximumCache,
		metas:       map[string]metaCache{},
		doings:      map[string]doingCache{},
		notices:     map[string]noticeCache{},
		antigravity: map[string]antigravityCache{},
	}
	cost := Measurement{}
	parent, ok := r.readAntigravityParent(parentLogPath, brainDir, parentConvID, &cost)
	if !ok || len(parent.spawns) == 0 {
		return time.Time{}, false
	}
	var newest time.Time
	for _, sp := range parent.spawns {
		agent, keep, readErr := r.resolveAntigravitySpawn(sp, parent, brainDir, now, &cost)
		if readErr != "" || !keep || agent.State != session.AgentRunning {
			continue
		}
		subLog := filepath.Join(brainDir, sp.ID, ".system_generated", "logs", "transcript_full.jsonl")
		r.mu.Lock()
		pendingTools := r.doings[subLog].value.PendingTools
		r.mu.Unlock()
		candidateAt := agent.At
		if pendingTools {
			// A tool call inside the subagent is still running (bounded by
			// liveWindow inside resolveAntigravitySpawn).
			candidateAt = now
		} else if candidateAt.IsZero() || now.Sub(candidateAt) >= activeWindow {
			continue
		}
		if candidateAt.After(newest) {
			newest = candidateAt
		}
	}
	return newest, !newest.IsZero()
}
