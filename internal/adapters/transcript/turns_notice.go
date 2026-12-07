package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// ---------- Clawdline's own envelopes ----------

// SessionMessage decodes a message one session sent another through
// Clawdline: `<clawdline-message>{…}</clawdline-message>` on one line, with a
// closed key set. Version 2 adds image artifacts, which this daemon does not
// resolve yet; the message itself is still recognised.
func SessionMessage(raw string, at int64) (Entry, bool) {
	const opening, closing = "<clawdline-message>", "</clawdline-message>"
	obj, ok := envelope(raw, opening, closing)
	if !ok {
		return Entry{}, false
	}
	proto, _ := obj.str("protocol")
	kind, _ := obj.str("kind")
	version, hasVersion := obj.integer("version")
	body, hasBody := obj.str("body")
	source, hasSource := obj.object("source")
	if proto != "clawdline.message" || kind != "session_message" || !hasVersion || !hasBody || !hasSource ||
		!sameKeys(source, "id", "label", "assistant") {
		return Entry{}, false
	}
	id, _ := source.str("id")
	label, _ := source.str("label")
	assistant, _ := source.str("assistant")
	if id == "" || label == "" || !session.KnownAssistant(assistant) {
		return Entry{}, false
	}
	var refs []ImageRef
	switch version {
	case 1:
		if !sameKeys(obj, "protocol", "version", "kind", "source", "body") || body == "" {
			return Entry{}, false
		}
	case 2:
		policy := artifacts.ProductionPolicy
		list, ok := obj.objects("artifacts")
		if !sameKeys(obj, "protocol", "version", "kind", "source", "body", "artifacts") ||
			!ok || len(list) == 0 || len(list) > policy.MaxImagesPerMessage {
			return Entry{}, false
		}
		total := 0
		for _, item := range list {
			ref, ok := decodeImageRef(item)
			if !ok {
				return Entry{}, false
			}
			total += ref.ByteCount
			refs = append(refs, ref)
		}
		if total > policy.MaxTotalBytes {
			return Entry{}, false
		}
	default:
		return Entry{}, false
	}
	conversation, qualified := strings.CutPrefix(id, session.MessageConversationPrefix)
	if !qualified {
		conversation = ""
	}
	return Entry{Kind: KindMessage, Text: body, At: at, Source: label, SourceMode: "clawdline",
		SourceAssistant: assistant, SourceConversation: conversation, Artifacts: refs}, true
}

// ImageRef is one picture a version-2 session message described.
type ImageRef struct {
	ID        string
	MediaType string
	ByteCount int
	Width     int
	Height    int
	ExpiresAt int64
}

// decodeImageRef is `SessionImageArtifact.decode`: exactly the six keys, whole
// numbers that are not booleans, and a reference the store could have made.
func decodeImageRef(o object) (ImageRef, bool) {
	if !sameKeys(o, "id", "media_type", "byte_count", "width", "height", "expires_at") {
		return ImageRef{}, false
	}
	id, ok1 := o.str("id")
	mediaType, ok2 := o.str("media_type")
	bytes, ok3 := o.integer("byte_count")
	width, ok4 := o.integer("width")
	height, ok5 := o.integer("height")
	expires, ok6 := o.integer("expires_at")
	if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6) {
		return ImageRef{}, false
	}
	const most = int64(1) << 31
	if bytes > most || width > most || height > most {
		return ImageRef{}, false
	}
	a := artifacts.Artifact{ID: id, MediaType: mediaType, ByteCount: int(bytes),
		Width: int(width), Height: int(height), ExpiresAt: expires}
	if !a.Valid(artifacts.ProductionPolicy) {
		return ImageRef{}, false
	}
	return ImageRef{ID: a.ID, MediaType: a.MediaType, ByteCount: a.ByteCount,
		Width: a.Width, Height: a.Height, ExpiresAt: a.ExpiresAt}, true
}

// AssistantImageMarkers shares the existing fenced-code-aware image syntax
// with structured native readers. It neither reads files nor resolves IDs.
func AssistantImageMarkers(raw string) (string, []string) {
	return readImageMarkers(raw, artifacts.ProductionPolicy.MaxImagesPerMessage)
}

// assistantEntry is `Transcript.assistantEntry`: one assistant turn with the
// image markers it honoured lifted out of its prose. A turn that was nothing
// but a picture is not empty — the marker was the whole message.
func assistantEntry(raw string, at int64, limit int) (Entry, bool) {
	text, ids := readImageMarkers(raw, limit)
	text = strings.TrimSpace(text)
	if text == "" && len(ids) == 0 {
		return Entry{}, false
	}
	return Entry{Kind: KindAssistant, Text: text, At: at, ArtifactIDs: ids}, true
}

// readImageMarkers is `SessionImageMarker.read`.
//
// Recognition is all or nothing: the one spelling around one opaque id, and
// anything else — a malformed tag, one past the limit, one inside a fenced
// code block, which is a reply *about* the format — stays exactly where it was
// written, because a marker that vanished silently looks like one that worked.
func readImageMarkers(raw string, limit int) (string, []string) {
	opening, closing := artifacts.MarkerOpening, artifacts.MarkerClosing
	if limit <= 0 || !strings.Contains(raw, opening) {
		return raw, nil
	}
	fenced := fencedRanges(raw)
	var b strings.Builder
	var ids []string
	cursor := 0
	for {
		rel := strings.Index(raw[cursor:], opening)
		if rel < 0 {
			break
		}
		open := cursor + rel
		after := open + len(opening)
		id, end := "", -1
		if len(ids) < limit && !inRanges(fenced, open) {
			if c := strings.Index(raw[after:], closing); c >= 0 {
				if candidate := raw[after : after+c]; artifacts.IsID(candidate) {
					id, end = candidate, after+c+len(closing)
				}
			}
		}
		if end < 0 {
			// Not honoured. Scanning resumes just past the opening, so a real
			// marker later in the turn is still found.
			b.WriteString(raw[cursor:after])
			cursor = after
			continue
		}
		ids = append(ids, id)
		from, to := markerRemoval(raw, open, end)
		b.WriteString(raw[cursor:max(from, cursor)])
		cursor = to
	}
	b.WriteString(raw[cursor:])
	return b.String(), ids
}

// fencedRanges are the line-anchored ``` and ~~~ blocks of one turn; an
// unclosed fence runs to the end, because that is what a reader sees too.
func fencedRanges(raw string) [][2]int {
	var ranges [][2]int
	openedAt, openChar, openRun := -1, byte(0), 0
	lineStart := 0
	for {
		lineEnd := len(raw)
		if i := strings.IndexByte(raw[lineStart:], '\n'); i >= 0 {
			lineEnd = lineStart + i
		}
		if ch, run, ok := fenceRun(raw[lineStart:lineEnd]); ok {
			if openedAt >= 0 {
				if ch == openChar && run >= openRun {
					ranges = append(ranges, [2]int{openedAt, lineEnd})
					openedAt = -1
				}
			} else {
				openedAt, openChar, openRun = lineStart, ch, run
			}
		}
		if lineEnd == len(raw) {
			break
		}
		lineStart = lineEnd + 1
	}
	if openedAt >= 0 {
		ranges = append(ranges, [2]int{openedAt, len(raw)})
	}
	return ranges
}

func fenceRun(line string) (byte, int, bool) {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i == len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0, false
	}
	mark, run := line[i], 0
	for i < len(line) && line[i] == mark {
		run++
		i++
	}
	return mark, run, run >= 3
}

func inRanges(ranges [][2]int, at int) bool {
	for _, r := range ranges {
		if at >= r[0] && at < r[1] {
			return true
		}
	}
	return false
}

// markerRemoval is what one honoured marker takes with it. Alone on its line
// it takes the line and its newline — and one blank line when it sat between
// two paragraphs, so a picture leaves one paragraph break rather than two. With
// words beside it, it takes only itself: those are the sentence somebody wrote.
func markerRemoval(raw string, start, end int) (int, int) {
	lineStart := start
	for lineStart > 0 {
		c := raw[lineStart-1]
		if c == ' ' || c == '\t' {
			lineStart--
			continue
		}
		if c == '\n' {
			break
		}
		return start, end
	}
	lineEnd := end
	for lineEnd < len(raw) {
		c := raw[lineEnd]
		if c == ' ' || c == '\t' {
			lineEnd++
			continue
		}
		if c != '\n' {
			return start, end
		}
		cut := lineEnd + 1
		if lineStart > 0 && raw[lineStart-1] == '\n' && cut < len(raw) && raw[cut] == '\n' {
			cut++
		}
		return lineStart, cut
	}
	return lineStart, lineEnd
}

// decodeNotice decodes Clawdline's own notice about a task, a wait or a
// handoff: `<clawdline-notice>{…}</clawdline-notice>`, with each kind's
// closed key set, as the Swift app's `ClawdlineMessage.decode` — plus
// `task_finished`'s `leftovers`, which the broker began writing after it, and
// version 3's completion notice and reminder (completionV3).
func decodeNotice(raw string) (*Notice, bool) {
	obj, ok := envelope(raw, "<clawdline-notice>", "</clawdline-notice>")
	if !ok {
		return nil, false
	}
	proto, _ := obj.str("protocol")
	version, hasVersion := obj.integer("version")
	kind, hasKind := obj.str("kind")
	body, _ := obj.str("body")
	if proto == "clawdline.coordination" {
		return coordinationNotice(obj, version, kind, body)
	}
	if proto != "clawdline.notice" || !hasVersion || version < 1 || version > 3 || !hasKind || body == "" {
		return nil, false
	}
	if version == 3 {
		return completionV3(obj, kind, body)
	}
	n := &Notice{Kind: kind, Body: body}
	taskAudience := func() bool {
		a, _ := obj.str("audience")
		n.Audience = a
		return a == "root" || a == "parent"
	}
	nonempty := func(key string) (string, bool) {
		v, ok := obj.str(key)
		return v, ok && v != ""
	}
	optional := func(key string, target *string, mustHaveText bool) bool {
		raw, present := obj[key]
		if !present {
			return true
		}
		v, ok := rawString(raw)
		if !ok || (mustHaveText && v == "") {
			return false
		}
		*target = v
		return true
	}

	switch kind {
	case "task_finished":
		if !decodeTaskFinishedNotice(obj, version, n, taskAudience, nonempty) {
			return nil, false
		}

	case "workspace_overlap":
		if !decodeWorkspaceOverlapNotice(obj, n, taskAudience) {
			return nil, false
		}

	case "file_wait_request":
		audience, _ := obj.str("audience")
		waitID, ok1 := nonempty("wait_id")
		repo, ok2 := nonempty("repository")
		paths, ok3 := nonemptyStrings(obj["paths"])
		waiter, ok4 := nonempty("waiter_session_id")
		reason, ok5 := nonempty("reason")
		release, ok6 := nonempty("release_condition")
		if version != 2 || audience != "owner" || !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6) ||
			!sameKeys(obj, "protocol", "version", "kind", "audience", "wait_id", "repository", "paths",
				"waiter_session_id", "reason", "release_condition", "body") {
			return nil, false
		}
		n.Audience, n.WaitID, n.Repository, n.Paths = audience, waitID, repo, paths
		n.WaiterSessionID, n.Reason, n.ReleaseCondition = waiter, reason, release

	case "file_wait_release":
		audience, _ := obj.str("audience")
		waitID, ok1 := nonempty("wait_id")
		repo, ok2 := nonempty("repository")
		paths, ok3 := nonemptyStrings(obj["paths"])
		if version != 2 || audience != "waiter" || !(ok1 && ok2 && ok3) ||
			!keysBetween(obj, []string{"protocol", "version", "kind", "audience", "wait_id", "repository", "paths", "body"},
				[]string{"commit", "note"}) ||
			!optional("commit", &n.Commit, true) || !optional("note", &n.Note, true) {
			return nil, false
		}
		n.Audience, n.WaitID, n.Repository, n.Paths = audience, waitID, repo, paths

	case "handoff_receipt":
		audience, _ := obj.str("audience")
		handoffID, ok1 := nonempty("handoff_id")
		assistant, _ := obj.str("assistant")
		projectDir, ok2 := nonempty("project_dir")
		state, _ := obj.str("state")
		if version != 2 || audience != "source" || !ok1 || !ok2 ||
			!session.KnownAssistant(assistant) ||
			(state != "picked_up" && state != "first_line_failed") ||
			!keysBetween(obj, []string{"protocol", "version", "kind", "audience", "handoff_id", "assistant",
				"project_dir", "state", "body"}, []string{"title"}) ||
			!optional("title", &n.Title, false) {
			return nil, false
		}
		n.Audience, n.HandoffID, n.Assistant, n.ProjectDir, n.State = audience, handoffID, assistant, projectDir, state

	default:
		return nil, false
	}
	return n, true
}

func decodeTaskFinishedNotice(
	obj object,
	version int64,
	n *Notice,
	taskAudience func() bool,
	nonempty func(string) (string, bool),
) bool {
	legacy := []string{"protocol", "version", "kind", "audience", "task", "state", "result_path",
		"outstanding", "claims_released", "child_may_still_write", "body"}
	// Version 2 also names the notice to acknowledge, and — only when the
	// delivery said it left something undone — how many things it left.
	current := append(legacy, "notice_id", "ack_path")
	if _, has := obj["leftovers"]; has {
		current = append(current, "leftovers")
	}
	if id, ok := nonempty("notice_id"); version == 2 && ok && sameKeys(obj, current...) && isUUID(id) {
		path, ok := nonempty("ack_path")
		if !ok || !strings.HasPrefix(path, "/") {
			return false
		}
		n.NoticeID, n.AckPath = strings.ToLower(id), path
	} else if !sameKeys(obj, legacy...) {
		return false
	}
	task, ok := noticeTask(obj["task"])
	state, _ := obj.str("state")
	resultPath, _ := obj.str("result_path")
	outstanding, hasOutstanding := obj.integer("outstanding")
	released, hasReleased := obj.boolean("claims_released")
	mayWrite, hasMayWrite := obj.boolean("child_may_still_write")
	leftovers, hasLeftovers := obj.integer("leftovers")
	if _, present := obj["leftovers"]; present && (!hasLeftovers || leftovers < 0) {
		return false
	}
	if !taskAudience() || !ok || (version == 1 && n.NoticeID != "") || !knownTaskState(state) ||
		resultPath == "" || !hasOutstanding || outstanding < 0 || !hasReleased || !hasMayWrite {
		return false
	}
	n.Leftovers = leftovers
	n.Task, n.State, n.ResultPath = &task, state, resultPath
	n.Outstanding, n.ClaimsReleased, n.ChildMayStillWrite = outstanding, released, mayWrite
	return true
}

func decodeWorkspaceOverlapNotice(obj object, n *Notice, taskAudience func() bool) bool {
	task, ok := noticeTask(obj["task"])
	rows, isList := rawArray(obj["overlaps"])
	if !taskAudience() || !ok || !sameKeys(obj, "protocol", "version", "kind", "audience", "task", "overlaps", "body") ||
		!isList || len(rows) == 0 {
		return false
	}
	for _, raw := range rows {
		row, ok := rawObject(raw)
		if !ok || !sameKeys(row, "task", "path") {
			return false
		}
		other, ok := noticeTask(row["task"])
		path, _ := row.str("path")
		if !ok || path == "" {
			return false
		}
		n.Overlaps = append(n.Overlaps, NoticeOverlap{Task: other, Path: path})
	}
	n.Task = &task
	return true
}

// coordinationNotice accepts the original body-only envelope and the typed
// fields now written for cards. Never infer fields by parsing the English body.
func coordinationNotice(obj object, version int64, kind, body string) (*Notice, bool) {
	id, _ := obj.str("request_id")
	if version != 1 || (kind != "pause" && kind != "wake") || strings.TrimSpace(body) == "" || !isUUID(id) {
		return nil, false
	}
	required := []string{"protocol", "version", "kind", "request_id", "body"}
	n := &Notice{Kind: kind, RequestID: id, Body: body}
	if sameKeys(obj, required...) {
		return n, true
	}
	requester, _ := obj.str("requester_session_id")
	reason, _ := obj.str("reason")
	wake, _ := obj.str("wake_condition")
	if !sameKeys(obj, append(required, "requester_session_id", "reason", "wake_condition")...) ||
		!isUUID(requester) || strings.TrimSpace(reason) == "" || strings.TrimSpace(wake) == "" {
		return nil, false
	}
	n.RequesterSessionID, n.Reason, n.WakeCondition = requester, reason, wake
	return n, true
}

// completionV3 decodes version 3, which only the completion notice has: the
// first notice of a finished or stalled task, and the reminder typed instead
// of it once it has reached its root. Version 3 dropped what the sentence or
// the command already says — the result path, the ACK route, an audience
// that was always "root", and the timeout flag said twice — so
// `claims_released` stands for both of version 2's flags, and `outstanding`
// and `leftovers` are present only when above zero.
func completionV3(obj object, kind, body string) (*Notice, bool) {
	n := &Notice{Kind: kind, Body: body}
	id, _ := obj.str("notice_id")
	if !isUUID(id) {
		return nil, false
	}
	n.NoticeID = strings.ToLower(id)
	switch kind {
	case "task_finished", "task_stalled":
		task, ok := noticeTask(obj["task"])
		state, _ := obj.str("state")
		if !ok || !knownTaskState(state) ||
			!keysBetween(obj, []string{"protocol", "version", "kind", "task", "state", "notice_id", "body"},
				[]string{"outstanding", "leftovers", "claims_released"}) {
			return nil, false
		}
		if _, present := obj["outstanding"]; present {
			v, ok := obj.integer("outstanding")
			if !ok || v < 0 {
				return nil, false
			}
			n.Outstanding = v
		}
		if _, present := obj["leftovers"]; present {
			v, ok := obj.integer("leftovers")
			if !ok || v < 0 {
				return nil, false
			}
			n.Leftovers = v
		}
		if _, present := obj["claims_released"]; present {
			v, ok := obj.boolean("claims_released")
			if !ok {
				return nil, false
			}
			n.ClaimsReleased, n.ChildMayStillWrite = v, v
		}
		n.Task, n.State = &task, state
	case "task_reminder":
		taskID, _ := obj.str("task_id")
		if taskID == "" || !sameKeys(obj, "protocol", "version", "kind", "task_id", "notice_id", "body") {
			return nil, false
		}
		n.Task = &NoticeTask{ID: taskID}
	default:
		return nil, false
	}
	return n, true
}

func knownTaskState(s string) bool {
	switch s {
	case "success", "failure", "timeout", "cancelled", "spawn_failed":
		return true
	}
	return false
}

var uuidShape = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

func isUUID(s string) bool { return uuidShape.MatchString(s) }

func noticeTask(raw json.RawMessage) (NoticeTask, bool) {
	obj, ok := rawObject(raw)
	if !ok || !sameKeys(obj, "id", "title") {
		return NoticeTask{}, false
	}
	id, _ := obj.str("id")
	title, _ := obj.str("title")
	return NoticeTask{ID: id, Title: title}, id != "" && title != ""
}

func nonemptyStrings(raw json.RawMessage) ([]string, bool) {
	rows, ok := rawArray(raw)
	if !ok || len(rows) == 0 {
		return nil, false
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		s, ok := rawString(r)
		if !ok || s == "" {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// envelope is the JSON object between a one-line envelope's tags.
func envelope(raw, opening, closing string) (object, bool) {
	if strings.ContainsAny(raw, "\n\r") || !strings.HasPrefix(raw, opening) || !strings.HasSuffix(raw, closing) ||
		len(raw) <= len(opening)+len(closing) {
		return nil, false
	}
	return decodeObject([]byte(raw[len(opening) : len(raw)-len(closing)]))
}

func sameKeys(obj object, keys ...string) bool {
	if len(obj) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := obj[k]; !ok {
			return false
		}
	}
	return true
}

func keysBetween(obj object, required, allowed []string) bool {
	for _, k := range required {
		if _, ok := obj[k]; !ok {
			return false
		}
	}
	for k := range obj {
		known := false
		for _, a := range append(required, allowed...) {
			if k == a {
				known = true
				break
			}
		}
		if !known {
			return false
		}
	}
	return true
}

// ---------- Images ----------

var imageMarkers = regexp.MustCompile(`\[Image #\d+\]\s*`)

// dropPattern matches only paths Clawdline's own drop cache created. The
// directory is the left boundary, so a greedy match cannot eat authored text
// such as `Resources/web/app.js` before the path begins.
//
// Two caches: the Swift app's, and this daemon's own (artifacts.DropsDir), which
// holds what a picture sent from this daemon's page became when it was handed
// over as a path.
var dropPattern = func() *regexp.Regexp {
	dirs := regexp.QuoteMeta(dropDirectory()+string(filepath.Separator)) + "|" +
		regexp.QuoteMeta(artifacts.DropsDir(config.Dir())+string(filepath.Separator))
	file := `(?:` + dirs + `)clawdline-[A-Za-z0-9-]+\.(?:png|tiff|jpg|jpeg|heic|gif|webp)`
	return regexp.MustCompile(`(?:'` + file + `'|` + file + `)`)
}()

func dropDirectory() string {
	if dir := os.Getenv("CLAWDLINE_DROPS_DIR"); dir != "" {
		if strings.HasPrefix(dir, "~") {
			if home, err := os.UserHomeDir(); err == nil {
				dir = home + dir[1:]
			}
		}
		return strings.TrimRight(filepath.Clean(dir), "/")
	}
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "com.tsunamiworks.clawdline", "drops")
}

// CanonicalImageContent exposes canonicalImageContent for cross-package normalization.
func CanonicalImageContent(raw string, structured int, inferMarkers bool) (string, int) {
	return canonicalImageContent(raw, structured, inferMarkers)
}

// canonicalImageContent is a user turn's text and how many images it carried:
// structured image blocks, `[Image #N]` markers when they are to be counted,
// and paths into the drop cache. A turn that was nothing but pictures keeps a
// visible marker for each.
func canonicalImageContent(raw string, structured int, inferMarkers bool) (string, int) {
	value := raw
	markers := 0
	if structured > 0 || inferMarkers {
		if inferMarkers {
			markers = len(imageMarkers.FindAllStringIndex(value, -1))
		}
		value = imageMarkers.ReplaceAllString(value, "")
	}
	dropped := len(dropPattern.FindAllStringIndex(value, -1))
	value = strings.TrimSpace(dropPattern.ReplaceAllLiteralString(value, ""))
	count := structured + markers + dropped
	if value == "" && count > 0 {
		marks := make([]string, count)
		for i := range marks {
			marks[i] = "[Image #" + strconv.Itoa(i+1) + "]"
		}
		return strings.Join(marks, " "), count
	}
	return value, count
}
