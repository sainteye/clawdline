package transcript

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// When a session last moved, out of the record the assistant keeps about it.
//
// `session.Activity` says why this record and no other: both an assistant turn
// and a person's message are appended to it, so one reading follows both.
//
// **It is the newest record's own timestamp, not the file's.** The file's
// modification time was the first thing tried, because it costs a stat and
// nothing else. Measured against this machine on 2026-09-20 it is wrong in the
// way that matters: three transcripts in three unrelated projects all carried
// `15:25:30` that afternoon while the newest turn in each of them was from the
// previous day. Something touches those files without appending a turn — and a
// list ordered by that would put three sessions nobody had spoken to since
// yesterday above one somebody replied to an hour ago, which is exactly the
// wrong answer given confidently. So the answer is the `timestamp` the
// assistant itself wrote on the last record, which both Claude Code and Codex
// put on every line.
//
// **The file is opened only when it has changed.** The answer is kept against
// the file's size and modification time, as the title cache is, so a list
// redrawn every two seconds costs one stat per row and a read only of the rows
// that moved — never the transcript sweep this was asked not to become.
//
// **The path is the other thing that costs something.** Claude Code's is
// computed from the working directory and the conversation id. Codex files its
// rollout under the date it started, with the id only in the file's name, so
// finding it means walking `~/.codex/sessions` — which is why that answer is
// kept too and a thread that has one is never walked for twice.

// activityTail is how much of a record's end the last turn is read from. It is
// `titleTail`'s size and for the same reason: one line carries a whole tool
// result, so a tail measured in kilobytes can land inside a single record. It
// is not a capacity row for the same reason `titleTail` is not — it bounds one
// read, not something this daemon holds.
const activityTail = 512_000

// rolloutRetry is how long a walk that found nothing stands before another is
// made. A Codex thread writes its rollout at the first message, not at
// startup, so "not there yet" is a real and temporary answer and re-walking
// the tree for it on every two-second reading would be the scan this is meant
// not to be.
const rolloutRetry = 30 * time.Second

// Movements is what this daemon remembers about when each session last moved:
// where its record is, and what the newest turn in it said the time was when
// the file was last this size.
//
// It holds the register's `cache.session_activity` rows at most, letting go of
// the one read longest ago; everything in it is found again on a miss.
type Movements struct {
	mu   sync.Mutex
	seen *lru[movementReading]
	now  func() time.Time
}

type movementReading struct {
	// path is where the record is, or empty when no walk found one. Only
	// Codex needs it; Claude Code's path is computed.
	path string
	// pathAt is when that walk was made, so a negative answer can be retried
	// without being retried every time.
	pathAt time.Time
	// size and mod are the file as it was when at was read.
	size     int64
	mod      time.Time
	identity string
	// at is the newest record's own timestamp, and read whether that was
	// found.
	at      time.Time
	replyAt time.Time
	// replyEnd is the byte offset just past the last complete row the reply
	// reading has parsed, so the next reading parses only what follows it.
	replyEnd  int64
	read      bool
	block     session.ProviderBlock
	completed time.Time
}

// NewMovements is an empty cache at the register row's default limit.
func NewMovements() *Movements {
	return &Movements{seen: newLRU[movementReading](capacity.CacheSessionActivity), now: time.Now}
}

// SetLimit is the capacity override for `cache.session_activity`.
func (m *Movements) SetLimit(n int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seen.setLimit(n)
}

// Reading is the `cache.session_activity` row.
func (m *Movements) Reading() capacity.Reading {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seen.reading()
}

func (m *Movements) get(id string) (movementReading, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seen.get(id)
}

func (m *Movements) put(id string, r movementReading) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seen.put(id, r)
}

// rollout is where this Codex thread's record is, and false when no walk found
// one recently enough to be worth believing.
func (m *Movements) rollout(home, id string) (string, bool) {
	prev, had := m.get(id)
	if had && prev.path != "" {
		// A rollout does not move once it exists, but it can be removed; a
		// path that has gone falls through to another walk.
		if _, err := os.Stat(prev.path); err == nil {
			return prev.path, true
		}
	} else if had && prev.path == "" && m.now().Sub(prev.pathAt) < rolloutRetry {
		return "", false
	}
	found := CodexPath(home, id)
	prev.path, prev.pathAt = found, m.now()
	m.put(id, prev)
	return found, found != ""
}

// LastActivity answers when this session's own record last grew.
//
// It is the optional port `internal/app.Inventory` looks for on its identity
// source. Every kind of nothing is a named answer, never a very old time:
// ordering a row by a time nobody could read would hide it at the bottom of
// the list, which is the one thing this must not do.
func (h *Host) LastActivity(ctx context.Context, s session.Session) session.Activity {
	if s.Assistant == session.AssistantAntigravity {
		path := h.RecordPath(s)
		if path == "" {
			reason := session.ActivityUnreadable
			if s.Binding == session.BindingNoRecord {
				reason = session.ActivityNoRecord
			}
			return session.Activity{Reason: reason, Detail: "the session has no verified native record identity"}
		}
		st, err := os.Stat(path)
		if os.IsNotExist(err) {
			return session.Activity{Reason: session.ActivityNoRecord, Detail: "the session has not written its native record yet"}
		}
		if err != nil || !antigravityNativePath(path) {
			return session.Activity{Reason: session.ActivityUnreadable, Detail: "the native record could not be read"}
		}
		identity := antigravityChangeIdentity(st)
		key := "antigravity:" + s.ConversationID
		if h.movements != nil && identity != "" {
			if prev, ok := h.movements.get(key); ok && prev.read && prev.identity == identity && prev.size == st.Size() && prev.mod.Equal(st.ModTime()) {
				return session.Activity{At: prev.at, Evidence: session.EvidenceTranscript, ProviderBlock: prev.block}
			}
		}
		info, err := ReadAntigravityInfo(path)
		if err != nil || info.LastActivity.IsZero() {
			return session.Activity{Reason: session.ActivityUnreadable, Detail: "the native record could not supply an activity timestamp"}
		}
		var block session.ProviderBlock
		if info.SignInRequired {
			block = session.ProviderBlockSignInRequired
		}
		if h.movements != nil && identity != "" {
			h.movements.put(key, movementReading{size: st.Size(), mod: st.ModTime(), identity: identity, at: info.LastActivity, read: true, block: block})
		}
		return session.Activity{At: info.LastActivity, Evidence: session.EvidenceTranscript, ProviderBlock: block}
	}
	path, why := h.recordPath(s)
	if path == "" {
		return why
	}
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return session.Activity{
				Reason: session.ActivityNoRecord,
				Detail: "the session has written no conversation record yet",
			}
		}
		return session.Activity{
			Reason: session.ActivityUnreadable,
			Detail: "this machine could not read the session's conversation record",
		}
	}

	key := s.ConversationID
	prev, had := h.movements.get(key)
	if had && prev.read && prev.size == st.Size() && prev.mod.Equal(st.ModTime()) {
		return session.Activity{At: prev.at, ReplyAt: prev.replyAt, Evidence: session.EvidenceTranscript, ProviderBlock: prev.block, PromptCompletedAt: prev.completed}
	}

	data, _, _ := tailData(path, activityTail)
	at, ok := lastTurnAt(data)
	prev.block, prev.completed = "", time.Time{}
	switch s.Assistant {
	case session.AssistantCodex:
		prev.block, prev.completed = codexTurnStatus(data)
	case session.AssistantClaude:
		prev.block = claudeTurnStatus(data)
	}
	prev.replyAt, prev.replyEnd = h.readReplyAt(path, s.Assistant, prev)
	prev.size, prev.mod, prev.at, prev.read = st.Size(), st.ModTime(), at, ok
	h.movements.put(key, prev)
	if !ok {
		// The record is there and was read, and no turn in the part of it
		// this reading looks at carries a time it understands. That is this
		// machine failing to read — never the session being quiet — so it is
		// said as one rather than falling back to the file's own clock, which
		// is the reading this whole file exists to stop trusting.
		return session.Activity{
			Reason: session.ActivityUnreadable,
			Detail: "no turn this reading could read carried a time of its own",
		}
	}
	return session.Activity{At: at, ReplyAt: prev.replyAt, Evidence: session.EvidenceTranscript, ProviderBlock: prev.block, PromptCompletedAt: prev.completed}
}

// readReplyAt answers the record's newest reply time and where the rows it
// parsed end. A record that only grew since the last reading is parsed from
// that reading's last complete row, and keeps the last reply time when what
// was appended holds none: on a long tool-only stretch a Claude reading used to
// decode the whole 512 KB tail on every pass the record moved. A record that
// shrank, was replaced, grew past the tail, or was never read is parsed from
// the tail's start. A row half written last time begins at the old end and is
// read whole now.
func (h *Host) readReplyAt(path string, assistant session.Assistant, prev movementReading) (time.Time, int64) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return time.Time{}, 0
	}
	size := st.Size()
	from := max(size-activityTail, 0)
	incremental := prev.read && prev.replyEnd > 0 && prev.replyEnd <= size && size-prev.replyEnd <= activityTail && prev.size <= size
	if incremental {
		// The old end must still be a row boundary; a record rewritten in
		// place is parsed from the tail's start instead.
		var before [1]byte
		if _, err := f.ReadAt(before[:], prev.replyEnd-1); err == nil && before[0] == '\n' {
			from = prev.replyEnd
		} else {
			incremental = false
		}
	}
	buf := make([]byte, size-from)
	n, err := f.ReadAt(buf, from)
	if err != nil && err != io.EOF {
		return time.Time{}, 0
	}
	buf = buf[:n]
	end := from + int64(bytes.LastIndexByte(buf, '\n')+1)
	if incremental && end == from {
		// Nothing complete was appended: the old answer and end stand.
		return prev.replyAt, prev.replyEnd
	}
	at := lastReplyAt(buf[:end-from], assistant)
	if at.IsZero() && incremental {
		at = prev.replyAt
	}
	return at, end
}

// lastReplyAt is the time of the newest entry in the end of a record that a
// person reading the conversation waits for (session.Activity.ReplyAt). It
// parses the same rows a transcript read parses, newest first, and stops at
// the first one; tool calls are stepped over. A half-written last row does not
// decode and is stepped over too.
func lastReplyAt(data []byte, assistant session.Assistant) time.Time {
	for end := len(data); end > 0; {
		start := bytes.LastIndexByte(data[:end], '\n') + 1
		line := data[start:end]
		end = start - 1
		if len(line) == 0 {
			continue
		}
		var entries []Entry
		switch assistant {
		case session.AssistantCodex:
			if !codexInterestingLine(line) {
				continue
			}
			entries = codexEntries(line)
		case session.AssistantClaude:
			entries = claudeEntries(line, false)
		default:
			return time.Time{}
		}
		for i := len(entries) - 1; i >= 0; i-- {
			if e := entries[i]; e.At > 0 && replyKind(e.Kind) {
				return time.Unix(e.At, 0)
			}
		}
	}
	return time.Time{}
}

func replyKind(kind string) bool {
	switch kind {
	case KindUser, KindAssistant, KindAgent, KindPeer, KindMessage, KindNotice, KindError:
		return true
	}
	return false
}

// The newest native lifecycle event determines whether a final reply exists.
func codexTurnStatus(data []byte) (session.ProviderBlock, time.Time) {
	row, payload, _ := codexTurnBoundary(data)
	if failure, ok := payload.object("error"); ok {
		code, _ := failure.str("codex_error_info")
		message, _ := failure.str("message")
		if code == "server_overloaded" || message == "Selected model is at capacity. Please try a different model." {
			return session.ProviderBlockModelCapacity, time.Time{}
		}
		if codexSignInText(message) {
			return session.ProviderBlockSignInRequired, time.Time{}
		}
	}
	return "", codexCompletionTime(row, payload)
}

// codexTurnBoundary returns the latest lifecycle marker and the bytes before it.
func codexTurnBoundary(data []byte) (object, object, []byte) {
	end := bytes.LastIndexByte(data, '\n')
	for end >= 0 {
		start := bytes.LastIndexByte(data[:end], '\n') + 1
		line := data[start:end]
		end = start - 1
		if !bytes.Contains(line, []byte("task_complete")) && !bytes.Contains(line, []byte("task_started")) &&
			!bytes.Contains(line, []byte("turn_aborted")) {
			continue
		}
		row, ok := decodeObject(line)
		if !ok || row.clean("type") != "event_msg" {
			continue
		}
		payload, _ := row.object("payload")
		switch payload.clean("type") {
		case "task_started", "turn_aborted":
			return nil, nil, nil
		case "task_complete":
			return row, payload, data[:start]
		}
	}
	return nil, nil, nil
}

func codexCompletionTime(row, payload object) time.Time {
	if payload.clean("last_agent_message") == "" || len(payload["error"]) != 0 && string(payload["error"]) != "null" {
		return time.Time{}
	}
	at, _ := time.Parse(time.RFC3339Nano, row.clean("timestamp"))
	return at
}

// CodexPromptContext reads the final reply and the latest visible user message
// before the matching native completion. Tool output and hidden wrappers stay
// out of the model input.
func CodexPromptContext(path string, completed time.Time) (request, reply string) {
	data, _, err := tailData(path, activityTail)
	if err != nil || completed.IsZero() {
		return "", ""
	}
	row, payload, before := codexTurnBoundary(data)
	if !completed.Equal(codexCompletionTime(row, payload)) {
		return "", ""
	}
	turnID := payload.clean("turn_id")
	for end := bytes.LastIndexByte(before, '\n'); end >= 0; {
		start := bytes.LastIndexByte(before[:end], '\n') + 1
		line := before[start:end]
		end = start - 1
		if !bytes.Contains(line, []byte("item_completed")) && !bytes.Contains(line, []byte("task_complete")) &&
			!bytes.Contains(line, []byte("turn_aborted")) {
			continue
		}
		event, ok := decodeObject(line)
		if !ok || event.clean("type") != "event_msg" {
			continue
		}
		detail, _ := event.object("payload")
		kind := detail.clean("type")
		if kind == "task_complete" || kind == "turn_aborted" {
			break
		}
		if kind != "item_completed" || turnID != "" && turnID != detail.clean("turn_id") {
			continue
		}
		message, _ := detail.object("item")
		if message.clean("type") != "UserMessage" {
			continue
		}
		for _, entry := range codexItemEntries(message, event.time("timestamp")) {
			if entry.Kind == KindUser && entry.Text != "" {
				return entry.Text, payload.clean("last_agent_message")
			}
		}
	}
	return "", ""
}

// timestampKey is how both assistants write a record's own time.
var timestampKey = []byte(`"timestamp":"`)

// lastTurnAt is the newest timestamp in the end of a record.
//
// It is read backwards from the end rather than by parsing lines, because one
// line can be a whole tool result and the last one may be half written as this
// reads. An occurrence that does not parse is stepped over: a truncated value
// is not an answer, and the one before it is.
func lastTurnAt(data []byte) (time.Time, bool) {
	for end := len(data); end > 0; {
		at := bytes.LastIndex(data[:end], timestampKey)
		if at < 0 {
			return time.Time{}, false
		}
		end = at
		value := data[at+len(timestampKey):]
		if close := bytes.IndexByte(value, '"'); close >= 0 {
			value = value[:close]
		}
		// The fraction is required, as the Swift app's formatter requires it
		// (turns.go `object.time`), so a shape this does not understand is
		// refused rather than half read.
		if len(value) < 20 || value[19] != '.' {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, string(value))
		if err != nil {
			continue
		}
		return t, true
	}
	return time.Time{}, false
}

// recordPath is the file whose newest turn answers, or the kind of nothing
// that stands in its place.
func (h *Host) recordPath(s session.Session) (string, session.Activity) {
	switch s.Assistant {
	case session.AssistantClaude:
		path, ok := h.claudeTranscript(s)
		if !ok {
			return "", session.Activity{
				Reason: session.ActivityNoRecord,
				Detail: "this session has no conversation to read a record of yet",
			}
		}
		return path, session.Activity{}

	case session.AssistantCodex:
		if s.ConversationID == "" {
			return "", session.Activity{
				Reason: session.ActivityNoRecord,
				Detail: "this session has no conversation to read a record of yet",
			}
		}
		if path, ok := h.movements.rollout(h.Home, s.ConversationID); ok {
			return path, session.Activity{}
		}
		// Telling "the tree could not be read" from "this thread has no
		// rollout yet" is one stat of the directory, and they are different
		// facts: only the first is this machine's own to fix.
		if _, err := os.Stat(filepath.Join(h.Home, ".codex", "sessions")); err != nil {
			return "", session.Activity{
				Reason: session.ActivityUnreadable,
				Detail: "this machine could not read where Codex keeps its records",
			}
		}
		return "", session.Activity{
			Reason: session.ActivityNoRecord,
			Detail: "Codex writes a thread's rollout at its first message, and this one has none yet",
		}
	}
	return "", session.Activity{
		Reason: session.ActivityUnsupported,
		Detail: "nothing here reads an activity time for this assistant",
	}
}
