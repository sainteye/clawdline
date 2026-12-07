package transcript

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"regexp"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
)

// ---------- Claude ----------

func parseClaude(r io.ReaderAt, size int64, limit int, sidechains bool) ([]Entry, int64) {
	var newestFirst []Entry
	// While a turn is running, Claude records a queued cross-session message
	// and later its delivered peer turn, sometimes a whole busy turn apart. The
	// delivery wins for its (source, text); distinct delivery ids stay
	// distinct, because somebody can really send the same words twice.
	deliveredIDs := map[string]bool{}
	deliveredKeys := map[string]bool{}
	queuedKeys := map[string]bool{}

	unread := eachLineFromEnd(r, size, func(line []byte) bool {
		rowEntries := claudeEntries(line, sidechains)
		for i := len(rowEntries) - 1; i >= 0; i-- {
			e := rowEntries[i]
			if e.Kind == KindPeer {
				key := e.Source + "\x00" + e.Text
				if e.peerDelivery {
					if e.peerMessageID != "" {
						receipt := e.Source + "\x00" + e.peerMessageID
						if deliveredIDs[receipt] {
							continue
						}
						deliveredIDs[receipt] = true
					} else if deliveredKeys[key] {
						continue
					}
					deliveredKeys[key] = true
					kept := newestFirst[:0]
					for _, q := range newestFirst {
						drop := q.Kind == KindPeer && !q.peerDelivery &&
							q.Source+"\x00"+q.Text == key &&
							(q.At == 0 || e.At == 0 || q.At <= e.At)
						if !drop {
							kept = append(kept, q)
						}
					}
					newestFirst = kept
					delete(queuedKeys, key)
				} else {
					if deliveredKeys[key] || queuedKeys[key] {
						continue
					}
					queuedKeys[key] = true
				}
			}
			newestFirst = append(newestFirst, e)
		}
		return len(newestFirst) < limit
	})
	return oldestFirst(newestFirst, limit), unread
}

func oldestFirst(newestFirst []Entry, limit int) []Entry {
	out := make([]Entry, 0, len(newestFirst))
	for i := len(newestFirst) - 1; i >= 0; i-- {
		out = append(out, newestFirst[i])
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// claudeEntries is the entries one Claude row yields, in the order they were
// written: the Swift app's `Transcript.entries(inRow:)`. Anything it does not
// recognise yields nothing rather than a guess.
func claudeEntries(line []byte, sidechains bool) []Entry {
	row, ok := decodeObject(line)
	if !ok {
		return nil
	}
	typ, _ := row.str("type")
	if typ != "user" && typ != "assistant" && typ != "queue-operation" && typ != "system" {
		return nil
	}
	// Sidechains are subagents talking among themselves.
	if v, ok := row.boolean("isSidechain"); ok && v && !sidechains {
		return nil
	}
	at := row.time("timestamp")

	// A delivered peer message is meta on purpose, so it is recognised by its
	// structured origin before meta rows are dropped.
	if peer, ok := claudePeerOriginEntry(row, at); ok {
		return peer
	}
	if v, ok := row.boolean("isMeta"); ok && v {
		return nil
	}

	// A slash command submitted from the page is a system row; every other
	// system row is bookkeeping.
	if typ == "system" {
		return claudeSystemEntry(row, at)
	}

	// Input typed during a turn is queued rather than written as a user row,
	// and is still something somebody said.
	if typ == "queue-operation" {
		return claudeQueueOperationEntry(row, at)
	}

	blocks, ok := claudeMessageBlocks(row)
	if !ok {
		return nil
	}
	if typ == "user" {
		if special, ok := claudeUserSpecialEntry(blocks, at); ok {
			return special
		}
	}
	return claudeBlockEntries(row, typ, blocks, at)
}

func claudePeerOriginEntry(row object, at int64) ([]Entry, bool) {
	origin, ok := row.object("origin")
	if !ok {
		return nil, false
	}
	if kind, _ := origin.str("kind"); kind != "peer" {
		return nil, false
	}
	body, ok := origin.str("body")
	if !ok {
		return nil, false
	}
	text := strings.TrimSpace(body)
	if text == "" {
		return nil, true
	}
	return []Entry{{
		Kind: KindPeer, Text: text, At: at,
		Source:        origin.clean("name"),
		SourceMode:    origin.clean("fromMode"),
		peerMessageID: origin.clean("msg_id"),
		peerDelivery:  true,
	}}, true
}

func claudeSystemEntry(row object, at int64) []Entry {
	raw, ok := row.str("content")
	if !ok || !strings.Contains(raw, "<command-name>") || !strings.Contains(raw, "</command-name>") ||
		(strings.Contains(raw, "<command-args>") && !strings.Contains(raw, "</command-args>")) {
		return nil
	}
	typed, ok := slashCommand(raw)
	if !ok {
		return nil
	}
	return []Entry{{Kind: KindUser, Text: typed, At: at}}
}

func claudeQueueOperationEntry(row object, at int64) []Entry {
	op, _ := row.str("operation")
	raw, ok := row.str("content")
	if op != "enqueue" || !ok {
		return nil
	}
	raw = unpasted(raw)
	if e, ok := SessionMessage(raw, at); ok {
		return []Entry{e}
	}
	if e, ok := crossSessionMessage(raw, at); ok {
		return []Entry{e}
	}
	if e, ok := agentMessage(raw, at); ok {
		return []Entry{e}
	}
	if e, ok := NoticeEntry(raw, at); ok {
		return []Entry{e}
	}
	text := strings.TrimSpace(withoutMachineBlocks(raw))
	text, images := canonicalImageContent(text, 0, true)
	if text == "" {
		return nil
	}
	return []Entry{{Kind: KindUser, Text: text, At: at, ImageCount: images}}
}

func claudeMessageBlocks(row object) ([]object, bool) {
	message, ok := row.object("message")
	if !ok {
		return nil, false
	}
	if list, ok := message.objects("content"); ok {
		return list, true
	}
	if text, ok := message.str("content"); ok {
		return []object{textBlock(text)}, true
	}
	return nil, true
}

func claudeUserSpecialEntry(blocks []object, at int64) ([]Entry, bool) {
	// The envelope owns the whole turn, so it is only recognised when it is
	// the turn's one text block.
	if len(blocks) == 1 {
		if kind, _ := blocks[0].str("type"); kind == "text" {
			if raw, ok := blocks[0].str("text"); ok {
				raw = unpasted(raw)
				if e, ok := SessionMessage(raw, at); ok {
					return []Entry{e}, true
				}
				if e, ok := agentMessage(raw, at); ok {
					return []Entry{e}, true
				}
				if e, ok := NoticeEntry(raw, at); ok {
					return []Entry{e}, true
				}
			}
		}
	}
	// Pasted images: the blocks own the count, and the `[Image #N]` markers in
	// the prose are presentation, not authored text.
	images := 0
	for _, b := range blocks {
		if kind, _ := b.str("type"); kind == "image" {
			images++
		}
	}
	if images > 0 {
		parts := []string{}
		for _, b := range blocks {
			if kind, _ := b.str("type"); kind != "text" {
				continue
			}
			raw, _ := b.str("text")
			if t := strings.TrimSpace(withoutMachineBlocks(raw)); t != "" {
				parts = append(parts, t)
			}
		}
		text, count := canonicalImageContent(strings.Join(parts, "\n"), images, false)
		return []Entry{{Kind: KindUser, Text: text, At: at, ImageCount: count}}, true
	}
	// Images handed over as drop-cache paths instead.
	parts := []string{}
	for _, b := range blocks {
		if kind, _ := b.str("type"); kind != "text" {
			continue
		}
		raw, _ := b.str("text")
		if t := withoutMachineBlocks(raw); t != "" {
			parts = append(parts, t)
		}
	}
	if text, count := canonicalImageContent(strings.Join(parts, "\n"), 0, false); count > 0 {
		return []Entry{{Kind: KindUser, Text: text, At: at, ImageCount: count}}, true
	}
	return nil, false
}

func claudeBlockEntries(row object, typ string, blocks []object, at int64) []Entry {
	var out []Entry
	// One budget of pictures for the whole turn, which arrives here a block at
	// a time (`Transcript.assistantEntry`'s `limit`).
	pictures := artifacts.ProductionPolicy.MaxImagesPerMessage
	prose := func(raw string) {
		if e, ok := assistantEntry(raw, at, pictures); ok {
			pictures -= len(e.ArtifactIDs)
			out = append(out, e)
		}
	}
	for _, b := range blocks {
		kind, _ := b.str("type")
		switch kind {
		case "text":
			raw, _ := b.str("text")
			if typ != "user" {
				prose(raw)
				continue
			}
			out = append(out, claudeUserTextEntries(raw, at)...)
		case "tool_use":
			out = append(out, claudeToolUseEntry(b, at))
		case "tool_result":
			if e, ok := claudeToolResultEntry(row, b, at); ok {
				out = append(out, e)
			}
		case "thinking":
			// Claude Code writes its short prose between tool calls as a
			// `thinking` block. Its signature says whether it is narration or
			// reasoning; reasoning is never shown.
			if typ == "user" {
				continue
			}
			raw, _ := b.str("thinking")
			if strings.TrimSpace(raw) == "" || thinkingKind(b) == "thinking" {
				continue
			}
			prose(raw)
		}
	}
	return out
}

func claudeUserTextEntries(raw string, at int64) []Entry {
	// A slash or `!` command goes back in as the line that was typed, and what
	// it printed is filed as that call's result.
	var out []Entry
	text := strings.TrimSpace(withoutMachineBlocks(raw))
	for _, command := range []func(string) (string, bool){slashCommand, bashCommand} {
		if typed, ok := command(raw); ok {
			if text == "" {
				text = typed
			} else {
				text = typed + "\n" + text
			}
		}
	}
	if text != "" {
		out = append(out, Entry{Kind: KindUser, Text: text, At: at})
	}
	if printed, ok := commandOutput(raw); ok {
		out = append(out, Entry{Kind: KindToolResult, Text: printed, At: at})
	}
	if printed, ok := bashOutput(raw); ok {
		out = append(out, Entry{Kind: KindToolResult, Text: printed, At: at})
	}
	return out
}

func claudeToolUseEntry(b object, at int64) Entry {
	name, ok := b.str("name")
	if !ok {
		name = "tool"
	}
	input, _ := b.object("input")
	if name == "Write" {
		path, _ := input.str("file_path")
		content, hasContent := input.str("content")
		if path != "" && hasContent {
			return Entry{Kind: KindTool, Text: path, Tool: name, At: at,
				FileChanges: []FileChange{{Path: path, Kind: "write", Content: &content}}}
		}
	}
	text := ""
	asked := false
	if name == AskTool {
		text, asked = askPayload(input)
	}
	if !asked {
		text = summarise(input)
	}
	return Entry{Kind: KindTool, Text: text, Tool: name, At: at}
}

func claudeToolResultEntry(row, b object, at int64) (Entry, bool) {
	// A successful file creation is repeated as a receipt after the `Write`
	// that already carries the whole file.
	if result, ok := row.object("toolUseResult"); ok {
		rt, _ := result.str("type")
		path, _ := result.str("filePath")
		_, hasContent := result.str("content")
		if rt == "create" && path != "" && hasContent {
			return Entry{}, false
		}
	}
	text := firstLineOfContent(b["content"])
	if text == "" {
		return Entry{}, false
	}
	return Entry{Kind: KindToolResult, Text: text, At: at}, true
}

func textBlock(text string) object {
	raw, _ := json.Marshal(text)
	return object{"type": json.RawMessage(`"text"`), "text": raw}
}

// thinkingKind reads the kind token out of the first 64 base64 characters of
// a thinking block's signature: "narration", "thinking", or "" when there is
// none to read.
func thinkingKind(b object) string {
	sig, ok := b.str("signature")
	if !ok {
		return ""
	}
	if len(sig) > 64 {
		sig = sig[:64]
	}
	sig = sig[:len(sig)-len(sig)%4]
	decoded, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return ""
	}
	if bytes.Contains(decoded, append([]byte{0x42, 0x09}, "narration"...)) {
		return "narration"
	}
	if bytes.Contains(decoded, append([]byte{0x42, 0x08}, "thinking"...)) {
		return "thinking"
	}
	return ""
}

// summarise is one line describing what a tool was asked to do. The fields
// are tried in the order a person reads them, so a Bash call shows its
// command rather than its description.
func summarise(input object) string {
	for _, key := range []string{"command", "file_path", "path", "pattern", "url", "query", "prompt", "description"} {
		if v, ok := input.str(key); ok && v != "" {
			return firstLineOf(v)
		}
	}
	return ""
}

// askPayload is an AskTool call's questions, marked, in the short keys the
// console reads: q (question), h (header), m (several answers), o (options,
// each l and d). False when the call is not recognisably a question.
func askPayload(input object) (string, bool) {
	asked, ok := input.objects("questions")
	if !ok {
		return "", false
	}
	type option struct {
		D string `json:"d,omitempty"`
		L string `json:"l"`
	}
	type question struct {
		H string   `json:"h,omitempty"`
		M bool     `json:"m,omitempty"`
		O []option `json:"o"`
		Q string   `json:"q"`
	}
	items := []question{}
	for _, q := range asked {
		row := question{Q: q.clean("question"), H: q.clean("header"), O: []option{}}
		if m, ok := q.boolean("multiSelect"); ok && m {
			row.M = true
		}
		options, _ := q.objects("options")
		for _, o := range options {
			label := o.clean("label")
			if label == "" {
				continue
			}
			row.O = append(row.O, option{L: label, D: o.clean("description")})
		}
		if row.Q == "" && len(row.O) == 0 {
			continue
		}
		items = append(items, row)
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

// firstLineOfContent is the first line of a tool result, whose content is a
// string on some rows and a list of text blocks on others.
func firstLineOfContent(raw json.RawMessage) string {
	var text string
	if s, ok := rawString(raw); ok {
		text = s
	} else if list, ok := rawObjects(raw); ok {
		parts := []string{}
		for _, b := range list {
			if t, ok := b.str("text"); ok {
				parts = append(parts, t)
			}
		}
		text = strings.Join(parts, " ")
	}
	return firstLineOf(text)
}

// firstLineOf is the first line of something a tool printed, without the
// escape sequences it printed for a terminal.
func firstLineOf(text string) string {
	text = strings.TrimSpace(plain(text))
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		return text[:i]
	}
	return text
}

var machineTags = []string{"task-notification", "system-reminder", "local-command-stdout",
	"local-command-stderr", "command-name", "command-message", "command-args",
	"bash-input", "bash-stdout", "bash-stderr"}

var agentMessageEnvelope = regexp.MustCompile(`(?s)^\s*<agent-message\s+from="([^"<>\r\n]+)">\r?\n?(.*)\r?\n?</agent-message>\s*$`)

// agentMessage recognises the provider's background-agent envelope. Unlike
// machineTags, its contents are work somebody asked an agent to return, so the
// entry keeps them and carries the envelope's from id as its speaker.
//
// The hand-back harness protects the report by putting every report line one
// indentation level below its own top-level prose. That framing is the
// boundary: the harness's wording and number of lines are deliberately not
// matched. If the boundary cannot be proved, the entire inner message is kept.
func agentMessage(text string, at int64) (Entry, bool) {
	match := agentMessageEnvelope.FindStringSubmatch(text)
	if len(match) != 3 {
		return Entry{}, false
	}
	source := strings.TrimSpace(match[1])
	inner := strings.Trim(match[2], "\r\n")
	if source == "" || strings.TrimSpace(inner) == "" {
		return Entry{}, false
	}
	if report, ok := indentedHandBack(inner); ok {
		inner = report
	}
	return Entry{Kind: KindAgent, Text: inner, At: at, Source: source}, true
}

// indentedHandBack returns the final, wholly-indented block after the
// top-level hand-back marker. A blank line must separate it from the harness.
// Anything less exact is not a licence to delete bytes.
func indentedHandBack(text string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	marker := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line != "[Subagent hand-back]" {
			return "", false
		}
		marker = i
		break
	}
	if marker < 0 {
		return "", false
	}
	for start := marker + 2; start < len(lines); start++ {
		if strings.TrimSpace(lines[start-1]) != "" || !hasLeadingSpace(lines[start]) {
			continue
		}
		if report, ok := dedentWholeBlock(lines[start:]); ok {
			return report, true
		}
	}
	return "", false
}

func hasLeadingSpace(line string) bool {
	return len(line) > 0 && (line[0] == ' ' || line[0] == '\t')
}

func dedentWholeBlock(lines []string) (string, bool) {
	prefix := ""
	seen := false
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !hasLeadingSpace(line) {
			return "", false
		}
		space := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if !seen {
			prefix, seen = space, true
			continue
		}
		for !strings.HasPrefix(space, prefix) {
			prefix = prefix[:len(prefix)-1]
			if prefix == "" {
				return "", false
			}
		}
	}
	if !seen || prefix == "" {
		return "", false
	}
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			lines[i] = ""
			continue
		}
		lines[i] = strings.TrimPrefix(line, prefix)
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n"), true
}

// withoutMachineBlocks takes out what Claude Code injects into the user's side
// of the conversation — reminders, notifications, a command's expansion —
// which nobody typed. Unknown tags are left alone.
func withoutMachineBlocks(text string) string {
	for _, tag := range machineTags {
		text = removingTag(tag, text)
	}
	return withoutPasteMarks(text)
}

// pasteMark is how Claude Code marks text that arrived as a paste, both ends
// of it. The closing tag carries the opening tag's attributes rather than
// standing alone — `</pasted_content id="a6cc">` — which no HTML would, so it
// is matched as the two shapes Claude Code actually writes rather than as a
// tag in general.
var pasteMark = regexp.MustCompile(`</?pasted_content(?:\s[^>]*)?>`)

// pasteWhole is a turn that is one paste of one line and nothing else, with
// the closing mark repeating the opening one's attributes.
var pasteWhole = regexp.MustCompile(`^<pasted_content((?:\s[^>]*)?)>\n?([^\n]*)\n?</pasted_content((?:\s[^>]*)?)>$`)

// unpasted is an envelope as Clawdline typed it. The envelope is typed as a
// bracketed paste, and Claude Code's record — first seen on 2026-09-20, with
// 2.1.278, and nearly every envelope since — keeps the paste's marks around
// it, with blank lines before:
// `\n\n<pasted_content id="3684">\n<clawdline-notice>{…}</clawdline-notice>\n</pasted_content id="3684">\n`.
// An envelope must be the whole turn, so every one of them failed that test
// and the conversation showed the raw JSON as the person's words. Only a turn
// that is exactly one such paste is unwrapped; anything else is returned as
// it was, for the envelope's own test to refuse.
func unpasted(raw string) string {
	if !strings.Contains(raw, "pasted_content") {
		return raw
	}
	m := pasteWhole.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil || m[1] != m[3] {
		return raw
	}
	return m[2]
}

// withoutPasteMarks takes off the paste marks and keeps what is inside them.
//
// **Unlike everything in `machineTags`, the content here is the person's.**
// Clawdline types a relayed message into the session as a bracketed paste
// (`internal/app/keys.go`: Send wraps its text in one), so every message sent
// from a phone comes back out of the record wearing a pair of these — and the
// reader is then shown the mark twice around each of their own sentences, on
// the screen with the least room for it. Deleting the block the way a system
// reminder is deleted would take the message with it; only the marks go.
func withoutPasteMarks(text string) string {
	// The opening tag alone is not the guard: a truncated record can carry
	// only the closing one, which does not contain the opening tag's bytes.
	if !strings.Contains(text, "pasted_content") {
		return text
	}
	return pasteMark.ReplaceAllString(text, "")
}

func removingTag(tag, text string) string {
	open, close := "<"+tag+">", "</"+tag+">"
	if !strings.Contains(text, open) {
		return text
	}
	var out strings.Builder
	rest := text
	for {
		start := strings.Index(rest, open)
		if start < 0 {
			break
		}
		out.WriteString(rest[:start])
		end := strings.Index(rest[start+len(open):], close)
		if end < 0 {
			// Opened and never closed: a truncated record, and everything
			// after the opening is the block.
			return out.String()
		}
		rest = rest[start+len(open)+end+len(close):]
	}
	out.WriteString(rest)
	return out.String()
}

// slashCommand is the command a turn is, as the line somebody typed.
func slashCommand(text string) (string, bool) {
	name, ok := innerTag("command-name", text)
	name = strings.TrimSpace(name)
	if !ok || name == "" {
		return "", false
	}
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	args, ok := innerTag("command-args", text)
	args = strings.TrimSpace(args)
	if !ok || args == "" {
		return name, true
	}
	return name + " " + args, true
}

// bashCommand is a `!` line as somebody typed it. Claude Code records it
// without the `!` but with whatever space followed it, so `! ls` and `!ls`
// each come back as they were typed.
func bashCommand(text string) (string, bool) {
	body, ok := innerTag("bash-input", text)
	body = strings.TrimRight(body, " \t\r\n")
	if !ok || strings.TrimSpace(body) == "" {
		return "", false
	}
	return "!" + body, true
}

// commandOutput is what a slash command printed, without its colours.
func commandOutput(text string) (string, bool) {
	return printed(text, false, "local-command-stdout", "local-command-stderr")
}

// bashOutput is what a `!` command printed. Unlike a slash command's, it is
// recorded HTML-escaped (`-&gt;`), and the page shows a result as text.
func bashOutput(text string) (string, bool) {
	return printed(text, true, "bash-stdout", "bash-stderr")
}

func printed(text string, escaped bool, tags ...string) (string, bool) {
	parts := []string{}
	for _, tag := range tags {
		body, ok := innerTag(tag, text)
		if !ok {
			continue
		}
		p := strings.TrimSpace(plain(body))
		if escaped {
			p = html.UnescapeString(p)
		}
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "\n"), len(parts) > 0
}

func innerTag(tag, text string) (string, bool) {
	open, close := "<"+tag+">", "</"+tag+">"
	start := strings.Index(text, open)
	if start < 0 {
		return "", false
	}
	body := text[start+len(open):]
	if end := strings.Index(body, close); end >= 0 {
		return body[:end], true
	}
	return body, true
}

// crossSessionMessage is Claude Code's queued form of a message another
// session sent. Only the one observed envelope, occupying the whole string,
// is recognised; somebody quoting the format stays ordinary prose.
func crossSessionMessage(raw string, at int64) (Entry, bool) {
	const tag = "cross-session-message"
	text := strings.TrimSpace(raw)
	if !strings.HasPrefix(text, "<"+tag) {
		return Entry{}, false
	}
	openEnd := strings.IndexByte(text, '>')
	after := len(tag) + 1
	if openEnd < 0 || after > openEnd {
		return Entry{}, false
	}
	if c := text[after]; c != ' ' && c != '\t' && c != '>' {
		return Entry{}, false
	}
	close := "</" + tag + ">"
	closeStart := strings.LastIndex(text, close)
	if !strings.HasSuffix(text, close) || closeStart <= openEnd {
		return Entry{}, false
	}
	header := text[:openEnd+1]
	body := strings.TrimSpace(text[openEnd+1 : closeStart])
	if body == "" {
		return Entry{}, false
	}
	return Entry{Kind: KindPeer, Text: body, At: at,
		Source: tagAttribute("from-name", header), SourceMode: tagAttribute("from-mode", header)}, true
}

func tagAttribute(name, tag string) string {
	prefix := " " + name + `="`
	start := strings.Index(tag, prefix)
	if start < 0 {
		return ""
	}
	value := tag[start+len(prefix):]
	end := strings.IndexByte(value, '"')
	if end < 0 {
		return ""
	}
	// In the Swift app's order, one entity after another, so `&amp;lt;`
	// comes out as `&lt;` there and here alike.
	v := value[:end]
	for _, pair := range [][2]string{{"&quot;", `"`}, {"&apos;", "'"}, {"&lt;", "<"}, {"&gt;", ">"}, {"&amp;", "&"}} {
		v = strings.ReplaceAll(v, pair[0], pair[1])
	}
	return v
}
