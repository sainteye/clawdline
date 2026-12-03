package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// recordPath is where an assistant keeps its own account of one session.
//
// Empty means there is nothing to read, which is different from a file that
// could not be read: a session whose conversation id was never recovered from
// its command line has no record to point at, and saying "unreadable" there
// would blame the disk for a missing identifier.
//
// The answer is transcript.Host.RecordPath's, the one rule every reader of a
// Session's record shares: a Claude record is under the directory the
// registry says the session was launched in, and only without that under the
// directory the scan found the process in.
func (s *Server) recordPath(item session.Session) string {
	if h, ok := s.inventory.Identity.(*transcript.Host); ok {
		return h.RecordPath(item)
	}
	// A daemon whose identity port is not the host has no registry, so the
	// same rule falls back to the scan's directory.
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return (&transcript.Host{Home: home}).RecordPath(item)
}

// unlocatedNote is what a person reads when the session has no record to read
// because nothing named the conversation.
//
// "could not be located" is true of all three of those and useful about none
// of them: a session nobody has typed into yet, a machine that could not read
// its own table of open files, and two conversations sharing one process are
// three different things to do next. The scan already worked out which
// (session.Binding) and said why in a sentence, so that sentence is what is
// passed on rather than re-derived here.
func unlocatedNote(item session.Session) string {
	if item.BindingDetail != "" {
		return "this session's own record could not be located: " + item.BindingDetail
	}
	return "this session's own record could not be located"
}

// recordNote is what a person reads when a session's record could not be
// read: what went wrong, and never where. The transcript page reaches paired
// devices over Cloud, and the operating system's own error names the file
// under the person's home directory, so an error the
// transcript readers did not type is not passed on in its own words.
func recordNote(err error) string {
	var unreadable *transcript.UnreadableError
	switch {
	case errors.As(err, &unreadable):
		return unreadable.Error()
	case errors.Is(err, transcript.ErrNoRecord):
		return transcript.ErrNoRecord.Error()
	case errors.Is(err, transcript.ErrNotFound):
		return transcript.ErrNotFound.Error()
	case errors.Is(err, transcript.ErrCursorStale):
		return transcript.ErrCursorStale.Error()
	}
	return "this session's record could not be read"
}

// transcriptRoute returns the newest entries of one session, in the shape the
// Swift app's transcript route writes them.
func (s *Server) transcriptRoute(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("session")
	if id == "" {
		writeRefusal(w, http.StatusBadRequest, "bad_request", "name a session")
		return
	}
	if !s.admitPinnedTarget(w, r, id) {
		return
	}
	view := r.URL.Query().Get("view")
	compact, known, valid := transcriptView(view)
	if !valid && !strings.HasPrefix(view, "tool-v1:") && !strings.HasPrefix(view, "tool-v1z:") && !strings.HasPrefix(view, "entry-v1:") && !strings.HasPrefix(view, "entry-v1z:") {
		writeRefusal(w, 400, "invalid_transcript_view", "unknown transcript view")
		return
	}
	// The Swift app's bounds: 200 unless asked, never fewer than 1 or more
	// than 1,000.
	limit := 200
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
		limit = min(max(n, 1), 1000)
	}
	before := int64(0)
	if r.URL.Query().Has("before") {
		raw := r.URL.Query().Get("before")
		var err error
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 1 {
			writeRefusal(w, http.StatusBadRequest, "invalid_cursor", "before must be a positive byte cursor")
			return
		}
	}
	// after=nextAfter asks only for what was appended since the page's last
	// read. A reader that never saw nextAfter never sends it, so a page served
	// by an older daemon keeps reading the newest page whole.
	after := int64(-1)
	if r.URL.Query().Has("after") {
		raw := r.URL.Query().Get("after")
		var err error
		after, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || after < 0 || r.URL.Query().Has("before") {
			writeRefusal(w, http.StatusBadRequest, "invalid_cursor", "after must be a nonnegative byte cursor, and not beside before")
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	item, err := s.actions().FindForRead(ctx, id)
	if err != nil {
		writeActionRefusal(w, err)
		return
	}
	s.workClose.view(item.ID, time.Now())
	if strings.HasPrefix(view, "tool-v1:") || strings.HasPrefix(view, "tool-v1z:") {
		s.transcriptToolRead(w, r, id, item, view)
		return
	}
	if strings.HasPrefix(view, "entry-v1:") || strings.HasPrefix(view, "entry-v1z:") {
		s.transcriptEntryDetail(w, r, id, item, view)
		return
	}
	if item.Backend == session.BackendClaudeRemote && item.RemoteSessionID != "" && s.claudeRemote != nil {
		// Native quota errors can leave neither registry nor JSONL. The persisted
		// controller log remains the authoritative read for these headless workers.
		page, err := s.claudeRemote.Page(ctx, item, limit, before, after, r.URL.Query().Get("revision"))
		if err != nil {
			if errors.Is(err, transcript.ErrCursorStale) {
				writeRefusal(w, 409, "transcript_cursor_stale", "the transcript changed in a way this cursor cannot follow; read the newest page")
				return
			}
			writeRawRefusal(w, 502, "claude_remote_read_failed", err.Error())
			return
		}
		if !s.admitPinnedTarget(w, r, id) {
			return
		}
		writeJSON(w, page)
		return
	}
	delta := strings.HasPrefix(view, "delta-v1")
	if delta && (before != 0 || after >= 0) {
		writeRefusal(w, 400, "invalid_transcript_view", "incremental views require the newest full page")
		return
	}
	projection := compact
	lazy := (delta || strings.HasPrefix(view, "tools-v2")) && (item.Assistant == session.AssistantCodex || item.Assistant == session.AssistantClaude)
	var page contract.TranscriptPage
	if after >= 0 {
		var stale bool
		page, stale = s.transcriptPageAfterProjection(id, item, limit, after, projection, lazy, r.URL.Query().Get("revision"))
		if stale {
			writeRefusal(w, http.StatusConflict, "transcript_cursor_stale",
				"the transcript changed in a way this cursor cannot follow; read the newest page")
			return
		}
	} else {
		page = s.transcriptPageBeforeProjection(id, item, limit, before, projection, lazy, r.URL.Query().Get("revision"))
		if item.Assistant == session.AssistantAntigravity && page.Note == recordNote(transcript.ErrCursorStale) {
			writeRefusal(w, http.StatusConflict, "transcript_cursor_stale", "the transcript changed in a way this cursor cannot follow; read the newest page")
			return
		}
	}
	if !s.admitPinnedTarget(w, r, id) {
		return
	}
	s.attachLeftovers(r.Context(), page.Entries)
	if compact {
		page.Version = transcriptVersion(page, s.executionMachine()+"\x00"+id+"\x00"+toolResultScope(id, item))
		if known == page.Version {
			writeJSON(w, map[string]any{"unchanged": true, "version": known})
			return
		}
	}
	if (delta || strings.HasPrefix(view, "tools-v2")) && before == 0 && after < 0 && toolResultScope(id, item) != "" {
		held := ""
		if delta {
			held = known
		}
		writeJSON(w, s.transcriptDeltaAnswer(page, held, s.executionMachine()+"\x00"+toolResultScope(id, item), limit))
		return
	}
	writeJSON(w, page)
}

// transcriptPage is the newest `limit` entries of one session's own record.
func (s *Server) transcriptPage(id string, item session.Session, limit int) contract.TranscriptPage {
	return s.transcriptPageBefore(id, item, limit, 0)
}

func (s *Server) transcriptPageBefore(id string, item session.Session, limit int, before int64, revision ...string) contract.TranscriptPage {
	return s.transcriptPageBeforeView(id, item, limit, before, false, revision...)
}

func (s *Server) transcriptPageBeforeView(id string, item session.Session, limit int, before int64, compact bool, revision ...string) contract.TranscriptPage {
	return s.transcriptPageBeforeProjection(id, item, limit, before, compact, false, revision...)
}

func (s *Server) transcriptPageBeforeProjection(id string, item session.Session, limit int, before int64, compact, lazy bool, revision ...string) contract.TranscriptPage {
	page := contract.TranscriptPage{ID: id, Entries: []contract.TranscriptEntry{}}
	if item.Backend == session.BackendOwned && item.Binding == session.BindingProtocol {
		if h := s.ownedHost(item.Assistant); h != nil {
			held := ""
			if len(revision) > 0 {
				held = revision[0]
			}
			if snapshot, err := h.TranscriptPage(context.Background(), item, limit, before, held, lazy); err == nil {
				now := time.Now()
				// ACP retains the exact submitted input. Project both live and saved
				// user rows through the same decoder as Claude and Codex, without
				// changing the stored text, ordinal, or generation.
				for i, row := range snapshot.Entries {
					if row.Role != transcript.KindUser {
						continue
					}
					entry, ok := transcript.SessionMessage(row.Text, row.At)
					if !ok && row.ImageCount == 0 {
						entry, ok = transcript.NoticeEntry(row.Text, row.At)
					}
					if !ok {
						continue
					}
					projected := transcriptEntry(entry)
					projected.ID = row.ID
					projected.Artifacts = s.pictures.wireArtifacts(entry, now)
					snapshot.Entries[i] = projected
				}
				s.showOwnedPictures(context.Background(), h, item, snapshot.Entries, now)
				return snapshot
			} else {
				var typed *antigravitysession.Error
				if errors.Is(err, transcript.ErrCursorStale) || (errors.As(err, &typed) && typed.Code == "cursor_stale") {
					page.Note = recordNote(transcript.ErrCursorStale)
					return page
				}
			}
		}
		page.Evidence = contract.EvidenceNone
		page.Note = "antigravity_session_unavailable"
		return page
	}
	path := s.recordPath(item)
	if path == "" {
		if item.Binding == session.BindingNoRecord {
			// A new assistant has not written its first conversation yet.
			// This is an empty transcript even when the list row that says
			// no_record has not reached the browser.
			page.Evidence = contract.EvidenceTranscript
			return page
		}
		page.Evidence = contract.EvidenceNone
		page.Note = unlocatedNote(item)
		return page
	}
	page.Path = path

	var read transcript.Page
	var err error
	read, err = readTranscriptBefore(path, item.Assistant, limit, before, revision...)
	if errors.Is(err, transcript.ErrNoRecord) {
		// A session that has just started has not written its record yet.
		// That is a conversation with nothing in it, answered as the Swift
		// app answers it: no entries and an empty signature, read from where
		// the record will be. The console draws its empty state for it.
		page.Evidence = contract.EvidenceTranscript
		return page
	}
	if err != nil {
		page.Evidence = contract.EvidenceNone
		page.Note = recordNote(err)
		return page
	}
	page.Evidence = contract.EvidenceTranscript
	page.Signature = read.Signature
	entries := make([]contract.TranscriptEntry, 0, len(read.Entries))
	now := time.Now()
	scope := ""
	if compact {
		scope = toolResultScope(id, item)
	}
	for _, e := range read.Entries {
		row := transcriptEntry(e)
		if compact {
			row = compactToolEntry(row, e, scope)
		}
		if lazy {
			row = compactEntryDetails(row, e, s.entryDetailScope(id, item))
		}
		row.Artifacts = s.pictures.wireArtifacts(e, now)
		entries = append(entries, row)
	}
	s.showPictures(item, path, read.Entries, entries, now)
	kept, omitted := boundedTranscriptRows(entries, read.Entries)
	page.Entries = kept
	page.NextBefore = read.NextBefore
	page.NextAfter = read.NextAfter
	if omitted > 0 {
		page.NextBefore = read.Entries[omitted].Before
	}
	if omitted > 0 {
		page.Truncation = &contract.TranscriptTruncation{
			Reason:              "transcript_byte_budget",
			EntriesOmittedCount: int64(omitted),
			BudgetBytes:         transcriptBudget,
		}
	}
	if read.Unread > 0 {
		// The read window ran out before the page was full: there is more
		// conversation before the first entry, and the page must not look
		// as if it began there (limits N17). The Swift app's payload has no
		// such key; it is this daemon's own, and additive.
		page.Unread = &contract.TranscriptUnread{
			Reason:      "transcript_read_window",
			Bytes:       read.Unread,
			WindowBytes: transcript.ReadBudget,
		}
	}
	return page
}

// transcriptPageAfter is the rows appended at or after the byte cursor
// `after`, oldest first, for a page that already holds everything before it.
// It answers stale, and the route refuses the cursor, whenever merging these
// rows could show something a whole read would not: a cursor that no longer
// meets the record, more new rows than one page, rows the byte budget would
// cut, or a record that could not be read at all. NextBefore is left out: the
// page keeps the one its whole read gave it.
func (s *Server) transcriptPageAfter(id string, item session.Session, limit int, after int64, revision ...string) (contract.TranscriptPage, bool) {
	return s.transcriptPageAfterView(id, item, limit, after, false, revision...)
}

func (s *Server) transcriptPageAfterView(id string, item session.Session, limit int, after int64, compact bool, revision ...string) (contract.TranscriptPage, bool) {
	return s.transcriptPageAfterProjection(id, item, limit, after, compact, false, revision...)
}

func (s *Server) transcriptPageAfterProjection(id string, item session.Session, limit int, after int64, compact, lazy bool, revision ...string) (contract.TranscriptPage, bool) {
	page := contract.TranscriptPage{ID: id, Entries: []contract.TranscriptEntry{}}
	path := s.recordPath(item)
	if path == "" {
		return page, true
	}
	var read transcript.Page
	var err error
	switch item.Assistant {
	case session.AssistantCodex:
		read, err = transcript.ReadCodexAfter(path, limit, after)
	case session.AssistantAntigravity:
		read, err = transcript.ReadAntigravityAfter(path, limit, after, revision...)
	case session.AssistantClaude:
		read, err = transcript.ReadClaudeAfter(path, limit, after)
	default:
		return page, true
	}
	if err != nil {
		return page, true
	}
	page.Path = path
	page.Evidence = contract.EvidenceTranscript
	page.Signature = read.Signature
	entries := make([]contract.TranscriptEntry, 0, len(read.Entries))
	now := time.Now()
	scope := ""
	if compact {
		scope = toolResultScope(id, item)
	}
	for _, e := range read.Entries {
		row := transcriptEntry(e)
		if compact {
			row = compactToolEntry(row, e, scope)
		}
		if lazy {
			row = compactEntryDetails(row, e, s.entryDetailScope(id, item))
		}
		row.Artifacts = s.pictures.wireArtifacts(e, now)
		entries = append(entries, row)
	}
	s.showPictures(item, path, read.Entries, entries, now)
	kept, omitted := boundedTranscriptRows(entries, read.Entries)
	if omitted > 0 {
		return page, true
	}
	page.Entries = kept
	page.NextAfter = read.NextAfter
	return page, false
}

func readTranscriptBefore(path string, assistant session.Assistant, limit int, before int64, revision ...string) (transcript.Page, error) {
	switch assistant {
	case session.AssistantCodex:
		return transcript.ReadCodexBefore(path, limit, before)
	case session.AssistantAntigravity:
		return transcript.ReadAntigravityBefore(path, limit, before, revision...)
	case session.AssistantClaude:
		return transcript.ReadClaudeBefore(path, limit, before)
	}
	return transcript.Page{}, &transcript.UnreadableError{Cause: errors.New("unsupported assistant record")}
}

// transcriptBudget is what one transcript read may carry: the first-paint
// budget, which the Swift app applies to the same rows. `limit` counts rows,
// and one row can be a whole tool output.
const transcriptBudget = 150 * 1024

// boundedTranscript keeps the newest entries that fit and says how many older
// ones were left out. One entry larger than the whole budget is still sent,
// alone, because a page with nothing on it is not something a reader can act on.
//
// Each row is measured as the Swift app's serializer writes it — slashes
// escaped, an explicit `imageCount` on every user row — so both servers cut
// the same conversation at the same place.
func boundedTranscript(entries []contract.TranscriptEntry) ([]contract.TranscriptEntry, int) {
	used := 0
	first := len(entries)
	for first > 0 {
		size := legacyRowBytes(entries[first-1])
		if first < len(entries) && used+size > transcriptBudget {
			break
		}
		used += size
		first--
	}
	return entries[first:], first
}

// A JSONL row can produce several entries. Keep that row together so the
// byte cursor never passes over an entry omitted from this page.
func boundedTranscriptRows(entries []contract.TranscriptEntry, source []transcript.Entry) ([]contract.TranscriptEntry, int) {
	used := 0
	first := len(entries)
	for first > 0 {
		size := legacyRowBytes(entries[first-1])
		if first < len(entries) && used+size > transcriptBudget && source[first-1].Before != source[first].Before {
			break
		}
		used += size
		first--
	}
	return entries[first:], first
}

func legacyRowBytes(e contract.TranscriptEntry) int {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(e) != nil {
		return transcriptBudget
	}
	body := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	size := len(body) + bytes.Count(body, []byte("/"))
	if e.Role == "user" && e.ImageCount == 0 {
		size += len(`,"imageCount":0`)
	}
	if e.Activity != nil && e.Activity.DurationMs < 0 {
		size -= len(`,"durationMs":-1`)
	}
	if n := e.Notice; n != nil && n.Kind == "task_finished" {
		if n.Outstanding == 0 {
			size += len(`,"outstanding":0`)
		}
		if !n.ClaimsReleased {
			size += len(`,"claims_released":false`)
		}
		if !n.ChildMayStillWrite {
			size += len(`,"child_may_still_write":false`)
		}
	}
	return size
}

// transcriptEntry is one entry on the wire. A tool's result is filed under
// `tool` with no name, which is how the console tells it from the call.
func transcriptEntry(e transcript.Entry) contract.TranscriptEntry {
	role := e.Kind
	if role == transcript.KindToolResult {
		role = transcript.KindTool
	}
	out := contract.TranscriptEntry{
		Role:               role,
		Text:               e.Text,
		Tool:               e.Tool,
		At:                 e.At,
		ImageCount:         int64(e.ImageCount),
		Source:             e.Source,
		SourceMode:         e.SourceMode,
		SourceAssistant:    e.SourceAssistant,
		SourceConversation: e.SourceConversation,
	}
	if e.Kind == transcript.KindToolResult {
		out.Tool = ""
	}
	for _, c := range e.FileChanges {
		out.FileChanges = append(out.FileChanges, contract.TranscriptFileChange{
			Path: c.Path, Kind: c.Kind,
			UnifiedDiff: deref(c.UnifiedDiff), Content: deref(c.Content), MovePath: deref(c.MovePath),
		})
	}
	for _, p := range e.Plan {
		out.Plan = append(out.Plan, contract.TranscriptPlanStep{Step: p.Step, Status: p.Status})
	}
	if a := e.Activity; a != nil {
		activity := &contract.TranscriptActivity{
			Kind: a.Kind, Title: deref(a.Title), Status: deref(a.Status), Result: deref(a.Result),
			DurationMs: -1, Actions: []contract.TranscriptAction{},
		}
		if a.DurationMs != nil {
			activity.DurationMs = *a.DurationMs
		}
		for _, x := range a.Actions {
			activity.Actions = append(activity.Actions, contract.TranscriptAction{
				Kind: x.Kind, Command: deref(x.Command), Name: deref(x.Name),
				Path: deref(x.Path), Query: deref(x.Query),
			})
		}
		out.Activity = activity
	}
	if n := e.Notice; n != nil {
		notice := &contract.TranscriptNotice{
			Kind: n.Kind, Audience: n.Audience, State: n.State, ResultPath: n.ResultPath,
			RequestID: n.RequestID, RequesterSessionID: n.RequesterSessionID, WakeCondition: n.WakeCondition,
			Outstanding: n.Outstanding, Leftovers: n.Leftovers, ClaimsReleased: n.ClaimsReleased,
			ChildMayStillWrite: n.ChildMayStillWrite, NoticeID: n.NoticeID, AckPath: n.AckPath,
			WaitID: n.WaitID, Repository: n.Repository, Paths: n.Paths,
			WaiterSessionID: n.WaiterSessionID, Reason: n.Reason, ReleaseCondition: n.ReleaseCondition,
			Commit: n.Commit, Note: n.Note, HandoffID: n.HandoffID, Assistant: n.Assistant,
			ProjectDir: n.ProjectDir, Title: n.Title,
		}
		if n.Task != nil {
			notice.Task = &contract.TranscriptNoticeTask{ID: n.Task.ID, Title: n.Task.Title}
		}
		for _, o := range n.Overlaps {
			notice.Overlaps = append(notice.Overlaps, contract.TranscriptNoticeOverlap{
				Path: o.Path, Task: contract.TranscriptNoticeTask{ID: o.Task.ID, Title: o.Task.Title},
			})
		}
		out.Notice = notice
	}
	return out
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// catalogSessionModels is the model list of a session no live adapter of
// ours speaks for: the daemon's one model catalog (docs/model-catalog.md), so
// this panel offers what every other picker on the machine offers. The read
// answers at once from what the catalog holds; it never waits for the agent.
//
// A row's command is the catalog's launchable value; its id is what the
// session reports while running it, which the console matches the current
// model against. Codex and Gemini report the value itself. Claude Code takes
// an alias ("opus") but reports a version ("claude-opus-5-5"), so the alias
// is resolved through the installed Claude Code's own rows first, then the
// moving aliases this package knows; a value neither names is its own id.
// An agent without a catalog lists nothing rather than a guess.
func (s *Server) catalogSessionModels(home string, assistant session.Assistant) []contract.SessionModel {
	out := []contract.SessionModel{}
	catalog, err := s.modelCatalog().Read(string(assistant))
	if err != nil {
		return out
	}
	ids := map[string]string{}
	if assistant == session.AssistantClaude && len(catalog.Models) > 0 {
		for _, m := range transcript.ClaudeModels {
			ids[m.Command] = m.ID
		}
		for _, m := range transcript.Models(home, string(assistant)) {
			if m.ID != "" {
				ids[m.Command] = m.ID
			}
		}
	}
	for _, m := range catalog.Models {
		id := ids[m.Value]
		if id == "" {
			id = m.Value
		}
		out = append(out, contract.SessionModel{ID: id, Name: m.Name, Command: m.Value})
	}
	return out
}

// infoPath recognises GET /v1/sessions/{id}/info and returns the id, decoded.
func infoPath(r *http.Request) (string, bool) {
	return sessionVerbIs(r, "info", http.MethodGet)
}

// sessionInfoRoute answers the status line under an open session: which model
// it is on and what it has spent, in the shape the Swift app's `/info` route
// writes them.
//
// It follows /v1/sessions: whichever daemon answers the list answers this, so
// an id always means the same session to both reads.
func (s *Server) sessionInfoRoute(w http.ResponseWriter, r *http.Request, id string) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	item, err := s.actions().FindForRead(ctx, id)
	if err != nil {
		writeActionRefusal(w, err)
		return
	}
	home, _ := os.UserHomeDir()
	info := contract.SessionInfo{
		Session: contract.SessionInfoSession{
			ID:        item.ID,
			Title:     s.sessionDisplayLabel(ctx, item),
			Assistant: contract.Assistant(item.Assistant),
			SessionID: item.ConversationID,
			CWD:       item.CWD,
		},
		Models: []contract.SessionModel{},
	}
	info.Rotation = s.rotationInfo(ctx, item)
	s.fillWorkflowInfo(ctx, item, &info)
	s.fillCodegraphGuidance(ctx, item, &info)
	if item.Backend == session.BackendClaudeRemote {
		if controls, ok := s.claudeRemote.(ports.ClaudeRemoteControls); ok && r.URL.Query().Get("parts") == "remote-permission" {
			if menu, err := controls.InspectRemote(ctx, item); err == nil {
				info.RemotePermissionKnown = true
				if menu != nil {
					row := item
					row.State = session.StateWaiting
					row.Menu = menu
					raw, _ := json.Marshal(wireMenu(row))
					var wire contract.SessionMenu
					if json.Unmarshal(raw, &wire) == nil {
						info.RemotePermission = &wire
						info.RemotePermissionExpect = session.MenuFingerprint(*menu)
					}
				}
			}
		}
		if !s.admitPinnedTarget(w, r, id) {
			return
		}
		writeJSON(w, contract.SessionInfoReply{Info: info})
		return
	}
	if naming, err := s.namingAssistantFor(item); err == nil {
		info.Session.NamingAssistant = naming
	}
	if item.Backend == session.BackendOwned && item.Binding == session.BindingProtocol {
		if h := s.ownedHost(item.Assistant); h != nil {
			if facts, err := h.Facts(item); err == nil {
				info.Session.Model = facts.Model
				info.Session.Effort = facts.Effort
				info.Efforts = facts.Efforts
				info.Models = facts.Models
				info.Limits = facts.Limits
				info.Protocol = facts.Protocol
				if at := facts.Context; at != nil && at.Size > 0 {
					info.Context = &contract.SessionInfoContext{UsedPercent: min(100, max(0, float64(at.Used)*100/float64(at.Size))), UsedTokens: at.Used, WindowTokens: at.Size}
				}
			}
		}
	} else {
		info.Models = s.catalogSessionModels(home, item.Assistant)
		// Claude Code's status line writes one small file per session, and it
		// carries both the cost and the exact context window. It is read once
		// here: twice would be two answers about one moment.
		var status transcript.ClaudeStatusLine
		if item.Assistant == session.AssistantClaude {
			status = transcript.ReadClaudeStatusLine(home, item.ConversationID)
		}
		// No record, or one that cannot be read, leaves the model, the usage and
		// the context absent: a session whose record was not found has not spent
		// nothing, and it is not 0% full.
		if path := s.recordPath(item); path != "" {
			if facts, err := s.facts.Read(path, string(item.Assistant)); err == nil {
				if facts.RecordBytes != nil {
					info.Record = &contract.SessionRecord{Bytes: *facts.RecordBytes}
				}
				info.Session.Model = facts.Model
				info.Session.Effort = facts.Effort
				info.Usage = wireSessionUsage(facts.Usage, item, status)
				info.Context = wireSessionContext(facts, item.Assistant, status)
			}
		}
		if item.Assistant == session.AssistantClaude && status.Effort != "" {
			info.Session.Effort = status.Effort
		}
		// Before the first turn Codex may have no record naming its model yet.
		// Its startup card is direct evidence; machine defaults are not.
		if info.Session.Model == "" && item.Assistant == session.AssistantCodex && s.inventory.Screen != nil {
			if screen, ok := s.inventory.Screen.Capture(ctx, item); ok {
				info.Session.Model, info.Session.Effort = session.ReadStartupSettings(screen, item.Assistant)
			}
		}
		info.Limits = s.sessionLimits(item.Assistant, time.Now())
	}
	// Where this project can be opened, from the same maintained projection
	// the Links sheet reads (links.go), so the card, the sheet and the status
	// line cannot show one project three ways. The Swift app deferred these
	// out of `?parts=summary` because the walk cost it 350 ms on every
	// request; here the walk happens once per directory and a held reading is
	// handed back, so the summary carries them too — which is what puts the
	// chip under the conversation rather than only inside an opened card.
	if cwd := strings.TrimSpace(item.CWD); cwd != "" {
		reading, at := s.projectLinks(ctx, cwd)
		info.Links = wireLinks(reading.Links)
		info.Deploy = deployRows(info.Links)
		info.LinksObservedAt = seconds(at)
		info.Repository = contract.ProjectRepository(reading.Repo)
		info.RepositoryUnreadable = contract.ProjectGitFailure(reading.Unreadable)
		info.DeployQuiet = wireDeployQuiet(reading.DeployQuiet)
		info.DevStack = devStackSetup(cwd)
	}
	if !s.admitPinnedTarget(w, r, id) {
		return
	}
	if item.Assistant == session.AssistantGrok {
		info.Limits = s.grokSessionLimits(time.Now())
	} else if item.Assistant == session.AssistantAntigravity {
		info.Limits = s.geminiSessionLimits(time.Now())
	}
	writeJSON(w, contract.SessionInfoReply{Info: info})
}

// wireSessionUsage carries a spend across, with the cost the Swift app would
// show: Claude Code's own session total when its status line wrote one down,
// otherwise the tokens at list price. The usage has to be there for either,
// as it does there — a total nobody could count is not replaced by a cost.
func wireSessionUsage(u *transcript.Summary, item session.Session, status transcript.ClaudeStatusLine) *contract.SessionInfoUsage {
	if u == nil {
		return nil
	}
	out := &contract.SessionInfoUsage{
		Input:      u.Input,
		Output:     u.Output,
		CacheRead:  u.CacheRead,
		CacheWrite: u.CacheWrite,
		Total:      u.Total,
		Model:      u.Model,
	}
	cost, known := u.Cost, u.HasCost
	if item.Assistant == session.AssistantClaude && status.HasCost {
		cost, known = status.CostUsd, true
	}
	if known {
		out.CostUsd = cost
	}
	return out
}

// wireSessionContext carries the context reading across, and is where a
// guessed window stops.
//
// `usedPercent` always goes: a percentage a client draws as one number is read
// as an approximation. `windowTokens` goes only when the assistant itself said
// how much fits, because `162,277 / 1,000,000 tokens` in a tooltip is read as
// a measurement, and only one of those two survives being wrong. The Swift
// app's `SessionInfo.infoPayload` draws the same line in the same place.
//
// Codex carries both sides in its own rollout; Claude's window comes from its
// status line's cache, and when that is absent from this build's estimate for
// the model — which is exactly the case this gate exists for.
func wireSessionContext(facts transcript.Facts, assistant session.Assistant, status transcript.ClaudeStatusLine) *contract.SessionInfoContext {
	at := facts.Context
	if assistant == session.AssistantClaude {
		if found, ok := transcript.ClaudeContext(facts.Fill, status, facts.Model); ok {
			at = &found
		}
	}
	if at == nil {
		return nil
	}
	out := &contract.SessionInfoContext{UsedPercent: at.UsedPercent}
	if at.HasUsedTokens {
		out.UsedTokens = at.UsedTokens
	}
	if at.WindowIsExact {
		out.WindowTokens = at.WindowTokens
	}
	return out
}
