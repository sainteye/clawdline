package transcript

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
)

// ---------- Codex ----------

func parseCodex(r io.ReaderAt, size int64, limit int) ([]Entry, int64) {
	var newestFirst []Entry
	unread := eachLineFromEnd(r, size, func(line []byte) bool {
		// Only these row shapes can yield anything, and each spells its marker
		// literally. Skipping the rest unparsed is most of what a rollout is.
		if !codexInterestingLine(line) {
			return true
		}
		rowEntries := codexEntries(line)
		for i := len(rowEntries) - 1; i >= 0; i-- {
			newestFirst = append(newestFirst, rowEntries[i])
		}
		return len(newestFirst) < limit
	})
	return oldestFirst(newestFirst, limit), unread
}

func codexInterestingLine(line []byte) bool {
	return bytes.Contains(line, []byte("item_completed")) ||
		bytes.Contains(line, []byte("task_complete")) ||
		bytes.Contains(line, []byte("turn_aborted")) ||
		(bytes.Contains(line, []byte("custom_tool_call_output")) && bytes.Contains(line, []byte("Rejected("))) ||
		bytes.Contains(line, []byte("tools.update_plan(")) ||
		bytes.Contains(line, []byte("request_user_input_async"))
}

// codexEntries is the Swift app's `Codex.entries(inRow:)`: finished
// `item_completed` records are the conversation, and one exec-wrapped
// `update_plan` call is admitted because Codex does not repeat the checklist
// as a finished item. Its input is read as inert literals and never run.
func codexEntries(line []byte) []Entry {
	row, ok := decodeObject(line)
	if !ok {
		return nil
	}
	payload, ok := row.object("payload")
	if !ok {
		return nil
	}
	at := row.time("timestamp")
	rowType, _ := row.str("type")
	payloadType, _ := payload.str("type")
	if rowType == "event_msg" && payloadType == "item_completed" {
		if item, ok := payload.object("item"); ok {
			return codexItemEntries(item, at)
		}
	}
	if rowType == "event_msg" && payloadType == "task_complete" {
		if failure, ok := payload.object("error"); ok {
			if message, ok := failure.str("message"); ok && strings.TrimSpace(message) != "" {
				return []Entry{{Kind: KindError, Text: strings.TrimSpace(message), At: at}}
			}
		}
		return nil
	}
	if rowType == "event_msg" && payloadType == "turn_aborted" {
		if reason, _ := payload.str("reason"); reason == "interrupted" {
			return []Entry{{Kind: KindError, Text: "Conversation interrupted", At: at}}
		}
		return nil
	}
	if rowType == "response_item" && payloadType == "custom_tool_call_output" {
		if reason := codexToolDenial(payload["output"]); reason != "" {
			return []Entry{{Kind: KindError, Text: reason, At: at}}
		}
		return nil
	}
	if rowType == "response_item" && payloadType == "function_call" {
		name, _ := payload.str("name")
		if name == "request_user_input_async" {
			if args, ok := payload.str("arguments"); ok {
				if question, ok := codexAsyncQuestion(args); ok {
					return []Entry{{Kind: KindTool, Text: question, Tool: name, At: at}}
				}
			}
		}
		return nil
	}
	if rowType != "response_item" || payloadType != "custom_tool_call" {
		return nil
	}
	name, _ := payload.str("name")
	input, ok := payload.str("input")
	if name != "exec" || !ok {
		return nil
	}
	steps := literalPlan(input)
	if len(steps) == 0 {
		return nil
	}
	return []Entry{{Kind: KindTool, Text: "Updated Plan", Tool: "plan", At: at, Plan: steps}}
}

// Codex does not write its terminal's "Request denied" line as an event.
// The rejected tool's output does contain the approval review's reason. Keep
// only that reason, not the tool wrapper or an arbitrary command's output.
func codexToolDenial(raw json.RawMessage) string {
	parts, ok := rawObjects(raw)
	if !ok {
		return ""
	}
	for _, part := range parts {
		message, ok := part.str("text")
		if !ok || !strings.Contains(message, "Script error:\nexec_command failed: CreateProcess") ||
			!strings.Contains(message, "Rejected(") {
			continue
		}
		start := strings.Index(message, "Reason: ")
		if start < 0 {
			continue
		}
		reason := message[start+len("Reason: "):]
		if end := strings.Index(reason, `\\n`); end >= 0 {
			reason = reason[:end]
		}
		return strings.TrimSpace(reason)
	}
	return ""
}

// Codex's async question is recorded as a function call. The result only
// acknowledges that Codex queued it; the transcript card makes no claim that
// it was shown or answered.
func codexAsyncQuestion(args string) (string, bool) {
	input, ok := decodeObject([]byte(args))
	if !ok {
		return "", false
	}
	asked, ok := input.objects("questions")
	if !ok {
		return "", false
	}
	type option struct {
		L string `json:"l"`
	}
	type question struct {
		Q string   `json:"q"`
		O []option `json:"o"`
	}
	items := []question{}
	for _, q := range asked {
		item := question{Q: q.clean("title"), O: []option{}}
		options, _ := rawArray(q["options"])
		for _, raw := range options {
			if label, ok := rawString(raw); ok && strings.TrimSpace(label) != "" {
				item.O = append(item.O, option{L: strings.TrimSpace(label)})
			}
		}
		if item.Q != "" {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return "", false
	}
	encoded, ok := encodeJSON(items)
	if !ok {
		return "", false
	}
	return AskMarker + encoded, true
}

func codexItemEntries(item object, at int64) []Entry {
	entry := func(kind, text, tool string) (Entry, bool) {
		text = strings.TrimSpace(text)
		return Entry{Kind: kind, Text: text, Tool: tool, At: at}, text != ""
	}
	some := func(e Entry, ok bool) []Entry {
		if ok {
			return []Entry{e}
		}
		return nil
	}
	itemType, _ := item.str("type")
	switch itemType {
	case "UserMessage":
		if raw, ok := exactText(item["content"]); ok {
			if e, ok := SessionMessage(raw, at); ok {
				return []Entry{e}
			}
			if e, ok := NoticeEntry(raw, at); ok {
				return []Entry{e}
			}
		}
		localImages := 0
		if blocks, ok := rawObjects(item["content"]); ok {
			for _, block := range blocks {
				if kind, _ := block.str("type"); kind == "local_image" {
					localImages++
				}
			}
		}
		text, images := canonicalImageContent(codexText(item["content"]), localImages, false)
		if images > 0 {
			return []Entry{{Kind: KindUser, Text: text, At: at, ImageCount: images}}
		}
		return some(entry(KindUser, text, ""))

	case "AgentMessage":
		if e, ok := assistantEntry(codexText(item["content"]), at, artifacts.ProductionPolicy.MaxImagesPerMessage); ok {
			return []Entry{e}
		}
		return nil

	case "CommandExecution":
		if actions := parsedActions(item["parsed_cmd"]); len(actions) > 0 {
			e, ok := entry(KindTool, exploredTitle(actions), "shell")
			if !ok {
				return nil
			}
			e.Activity = &Activity{
				Kind: "explored", Status: normalizedStatus(item.strPtr("status")),
				DurationMs: durationMs(item["duration"]), Actions: actions,
			}
			return []Entry{e}
		}
		out := some(entry(KindTool, codexCommand(item["command"]), "shell"))
		return append(out, some(entry(KindToolResult, commandOutcome(item), ""))...)

	case "McpToolCall":
		names := []string{}
		for _, key := range []string{"server", "tool"} {
			if v, ok := item.str(key); ok {
				names = append(names, v)
			}
		}
		name := strings.Join(names, ".")
		if name == "" {
			name = "mcp"
		}
		result, _ := item.object("result")
		if title := mcpTitle(item["arguments"]); title != "" {
			e, ok := entry(KindTool, title, name)
			if !ok {
				return nil
			}
			status := normalizedStatus(item.strPtr("status"))
			if isError, ok := result.boolean("isError"); ok && isError {
				failed := "failed"
				status = &failed
			}
			activity := &Activity{Kind: "called", Title: &title, Status: status,
				DurationMs: durationMs(item["duration"]), Actions: []Action{}}
			activity.ToolResult = projectToolResult(result)
			if projected := activity.ToolResult; projected != nil {
				projected.ToolID, _ = item.str("id")
				if projected.Failed {
					failed := "failed"
					activity.Status = &failed
				}
			}
			if detail := mcpResultDetail(result); detail != "" {
				activity.Result = &detail
			}
			e.Activity = activity
			return []Entry{e}
		}
		out := some(entry(KindTool, mcpArguments(item["arguments"]), name))
		return append(out, some(entry(KindToolResult, codexFirstLine(codexText(result["content"])), ""))...)

	case "FileChange":
		changes, _ := item.object("changes")
		e, ok := entry(KindTool, changedFiles(changes), "edit")
		if !ok {
			return nil
		}
		e.FileChanges = fileChanges(changes)
		return []Entry{e}

	// Codex's plugins arrive under one name with the kind beside it; the
	// kind is the tool as far as a reader is concerned.
	case "Extension":
		kind, ok := item.str("kind")
		if !ok {
			kind = "extension"
		}
		what, ok := item.str("query")
		if !ok {
			what = kind
		}
		return some(entry(KindTool, what, kind))
	}
	// Reasoning is encrypted by the time it reaches a rollout, and nothing
	// to show beats a row that says so.
	return nil
}

// codexText is the text out of a content array. Codex spells the block type
// `text` on the way in and `Text` on the way out, so the presence of text is
// what is matched.
func codexText(raw json.RawMessage) string {
	if s, ok := rawString(raw); ok {
		return s
	}
	list, ok := rawObjects(raw)
	if !ok {
		return ""
	}
	parts := []string{}
	for _, b := range list {
		if t, ok := b.str("text"); ok && t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

// exactText is a user item's one textual body, so that a structured envelope
// is only recognised when it is the whole message.
func exactText(raw json.RawMessage) (string, bool) {
	if s, ok := rawString(raw); ok {
		return s, true
	}
	list, ok := rawObjects(raw)
	if !ok || len(list) != 1 {
		return "", false
	}
	return list[0].str("text")
}

// codexCommand is a command as somebody would read it: `/bin/zsh -lc "…"`
// unwrapped to the "…", and anything else joined as it is.
func codexCommand(raw json.RawMessage) string {
	var parts []string
	if json.Unmarshal(raw, &parts) != nil || !isArray(raw) {
		s, _ := rawString(raw)
		return s
	}
	if len(parts) == 3 && (parts[1] == "-lc" || parts[1] == "-c") {
		shell := ""
		for _, seg := range strings.Split(parts[0], "/") {
			if seg != "" {
				shell = seg
			}
		}
		switch shell {
		case "zsh", "bash", "sh", "fish":
			return parts[2]
		}
	}
	return strings.Join(parts, " ")
}

// commandOutcome is what a command did, in one line: its output, or the code
// it failed with.
func commandOutcome(item object) string {
	output, ok := item.str("aggregated_output")
	if !ok {
		if output, ok = item.str("stdout"); !ok {
			output, _ = item.str("stderr")
		}
	}
	if first := codexFirstLine(output); first != "" {
		return first
	}
	code, ok := item.integer("exit_code")
	if !ok || code == 0 {
		return ""
	}
	return "exit " + strconv.FormatInt(code, 10)
}

// codexFirstLine is the first line with anything on it. It stops there
// rather than splitting the whole of a large output.
func codexFirstLine(text string) string {
	for text != "" {
		end := strings.IndexByte(text, '\n')
		if end < 0 {
			return text
		}
		if end > 0 {
			return text[:end]
		}
		text = text[1:]
	}
	return ""
}

func mcpArguments(raw json.RawMessage) string {
	if s, ok := rawString(raw); ok {
		return codexFirstLine(s)
	}
	args, ok := rawObject(raw)
	if !ok {
		return ""
	}
	for _, key := range []string{"title", "query", "cmd", "command", "path", "code"} {
		if v, ok := args.str(key); ok && v != "" {
			return codexFirstLine(v)
		}
	}
	return ""
}

func mcpTitle(raw json.RawMessage) string {
	args, _ := rawObject(raw)
	title, _ := args.str("title")
	return codexFirstLine(title)
}

// mcpResultDetail is more than one line and still bounded: a result can be a
// whole page, and the transcript must not mirror it.
func mcpResultDetail(result object) string {
	if result == nil {
		return ""
	}
	value := strings.TrimSpace(codexText(result["content"]))
	if utf8.RuneCountInString(value) <= 4000 {
		return value
	}
	runes := []rune(value)
	return string(runes[:4000]) + "…"
}

func normalizedStatus(raw *string) *string {
	if raw == nil {
		return nil
	}
	var out string
	switch *raw {
	case "in_progress", "inProgress", "running":
		out = "inProgress"
	case "pending":
		out = "pending"
	case "completed", "success":
		out = "completed"
	case "failed", "error":
		out = "failed"
	default:
		return nil
	}
	return &out
}

func durationMs(raw json.RawMessage) *int64 {
	value, ok := rawObject(raw)
	if !ok {
		return nil
	}
	secs := value.truncated("secs")
	nanos := value.truncated("nanos")
	if secs < 0 || nanos < 0 || nanos >= 1_000_000_000 || secs > (1<<63-1)/1000 {
		return nil
	}
	ms := secs*1000 + nanos/1_000_000
	return &ms
}

// parsedActions keeps a command Codex already classified, when every part of
// it is a read or a search with something to show. Anything else falls back
// to an ordinary shell row rather than being guessed into this shape.
func parsedActions(raw json.RawMessage) []Action {
	list, ok := rawObjects(raw)
	if !ok || len(list) == 0 {
		return nil
	}
	out := make([]Action, 0, len(list))
	for _, v := range list {
		kind, _ := v.str("type")
		if kind != "read" && kind != "search" {
			return nil
		}
		a := Action{Kind: kind, Command: v.strPtr("cmd"), Name: v.strPtr("name"),
			Path: v.strPtr("path"), Query: v.strPtr("query")}
		visible := false
		for _, f := range []*string{a.Name, a.Path, a.Query, a.Command} {
			if f != nil && *f != "" {
				visible = true
			}
		}
		if !visible {
			return nil
		}
		out = append(out, a)
	}
	return out
}

func exploredTitle(actions []Action) string {
	first := func(values ...*string) string {
		for _, v := range values {
			if v != nil {
				return *v
			}
		}
		return ""
	}
	labels := []string{}
	for i, a := range actions {
		if i == 3 {
			break
		}
		if a.Kind == "search" {
			labels = append(labels, "Search "+first(a.Query, a.Path))
		} else {
			labels = append(labels, "Read "+first(a.Name, a.Path))
		}
	}
	title := strings.Join(labels, ", ")
	if len(actions) > 3 {
		title += " +" + strconv.Itoa(len(actions)-3)
	}
	return title
}

// changedFiles is the files a change touched, by name, with how many more
// there were when it is more than three.
func changedFiles(changes object) string {
	if len(changes) == 0 {
		return ""
	}
	names := []string{}
	for _, path := range sortedKeys(changes) {
		names = append(names, lastPathComponent(path))
	}
	if len(names) <= 3 {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:3], ", ") + " +" + strconv.Itoa(len(names)-3)
}

func lastPathComponent(path string) string {
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		if path == "" {
			return ""
		}
		return "/"
	}
	return filepath.Base(trimmed)
}

// fileChanges is the lossless half of the same item: updates carry a unified
// diff, additions and deletions the file's content. Sorted by path so a
// re-read of the same rollout reads the same.
func fileChanges(changes object) []FileChange {
	out := []FileChange{}
	for _, path := range sortedKeys(changes) {
		change, ok := rawObject(changes[path])
		if !ok {
			continue
		}
		kind, _ := change.str("type")
		if kind == "" {
			kind = "change"
		}
		out = append(out, FileChange{Path: path, Kind: kind,
			UnifiedDiff: change.strPtr("unified_diff"), Content: change.strPtr("content"),
			MovePath: change.strPtr("move_path")})
	}
	return out
}

func sortedKeys(o object) []string {
	keys := make([]string, 0, len(o))
	for k := range o {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var (
	planKey    = regexp.MustCompile(`\bplan\s*:\s*(\[|[A-Za-z_$][A-Za-z0-9_$]*)`)
	planMarker = "tools.update_plan("
)

// literalPlan extracts only a literal plan array from Codex's generated exec
// wrapper: `plan:[…]`, or `const p=[…]; …plan:p`. It accepts punctuation,
// identifiers and JSON strings, and nothing it would have to evaluate.
func literalPlan(source string) []PlanStep {
	call := strings.Index(source, planMarker)
	if len(source) > 100_000 || call < 0 {
		return nil
	}
	suffix := source[call+len(planMarker):]
	m := planKey.FindStringSubmatchIndex(suffix)
	if m == nil {
		return nil
	}
	token := suffix[m[2]:m[3]]
	var array string
	var ok bool
	if token == "[" {
		array, ok = bracketedArray(suffix, m[2])
	} else {
		prefix := source[:call]
		assignment := regexp.MustCompile(`(?:const|let|var)\s+` + regexp.QuoteMeta(token) + `\s*=\s*\[`)
		found := assignment.FindAllStringIndex(prefix, -1)
		if len(found) == 0 {
			return nil
		}
		array, ok = bracketedArray(prefix, found[len(found)-1][1]-1)
	}
	if !ok {
		return nil
	}
	p := planParser{b: []byte(array)}
	return p.parse()
}

// bracketedArray is the array opening at `open`, found without treating a
// bracket inside a JSON string as structure.
func bracketedArray(text string, open int) (string, bool) {
	depth := 0
	quoted, escaped := false, false
	for i := open; i < len(text); i++ {
		c := text[i]
		switch {
		case quoted:
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				quoted = false
			}
		case c == '"':
			quoted = true
		case c == '[':
			depth++
		case c == ']':
			depth--
			if depth == 0 {
				return text[open : i+1], true
			}
			if depth < 0 {
				return "", false
			}
		}
	}
	return "", false
}

type planParser struct {
	b []byte
	i int
}

func (p *planParser) parse() []PlanStep {
	if !p.take('[') {
		return nil
	}
	out := []PlanStep{}
	p.skipSpace()
	if p.take(']') {
		return out
	}
	for len(out) < 100 {
		step, ok := p.object()
		if !ok {
			return nil
		}
		out = append(out, step)
		p.skipSpace()
		if p.take(']') {
			if p.i == len(p.b) {
				return out
			}
			return nil
		}
		if !p.take(',') {
			return nil
		}
	}
	return nil
}

func (p *planParser) object() (PlanStep, bool) {
	if !p.take('{') {
		return PlanStep{}, false
	}
	var step, status *string
	for {
		key, ok := p.identifier()
		if !ok || !p.take(':') {
			return PlanStep{}, false
		}
		value, ok := p.str()
		if !ok {
			return PlanStep{}, false
		}
		switch {
		case key == "step" && step == nil:
			step = &value
		case key == "status" && status == nil:
			status = &value
		default:
			return PlanStep{}, false
		}
		p.skipSpace()
		if p.take('}') {
			break
		}
		if !p.take(',') {
			return PlanStep{}, false
		}
	}
	if step == nil {
		return PlanStep{}, false
	}
	text := strings.TrimSpace(*step)
	normal := normalizedStatus(status)
	if text == "" || normal == nil || *normal == "failed" {
		return PlanStep{}, false
	}
	return PlanStep{Step: text, Status: *normal}, true
}

func (p *planParser) identifier() (string, bool) {
	p.skipSpace()
	start := p.i
	for p.i < len(p.b) {
		c := p.b[p.i]
		letter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		digit := p.i > start && c >= '0' && c <= '9'
		if !letter && !digit {
			break
		}
		p.i++
	}
	return string(p.b[start:p.i]), p.i > start
}

func (p *planParser) str() (string, bool) {
	p.skipSpace()
	if p.i >= len(p.b) || p.b[p.i] != '"' {
		return "", false
	}
	start := p.i
	p.i++
	escaped := false
	for p.i < len(p.b) {
		c := p.b[p.i]
		p.i++
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '"' {
			var s string
			if json.Unmarshal(p.b[start:p.i], &s) != nil {
				return "", false
			}
			return s, true
		}
	}
	return "", false
}

func (p *planParser) take(c byte) bool {
	p.skipSpace()
	if p.i >= len(p.b) || p.b[p.i] != c {
		return false
	}
	p.i++
	return true
}

func (p *planParser) skipSpace() {
	for p.i < len(p.b) {
		switch p.b[p.i] {
		case '\t', '\n', '\r', ' ':
			p.i++
		default:
			return
		}
	}
}
