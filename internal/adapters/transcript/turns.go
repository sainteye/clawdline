package transcript

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
)

// The kinds of entry a conversation is read into. They are the Swift app's
// `Transcript.Entry.Kind`, because the console that draws them is a copy of
// the one that reads that app's wire: a kind this reader invented would be a
// kind that page has no way to draw.
const (
	KindUser       = "user"
	KindAssistant  = "assistant"
	KindAgent      = "agent"   // a provider-native background agent reporting back
	KindPeer       = "peer"    // another Claude Code session addressing this one
	KindMessage    = "message" // another session addressing this one through Clawdline
	KindNotice     = "notice"  // a versioned Clawdline message, not a person's words
	KindError      = "error"   // a provider error that ended a turn without an answer
	KindTool       = "tool"    // a tool being called
	KindToolResult = "toolResult"
)

// ReadBudget is how much of a record's end one transcript read looks at: the
// Swift app's `Transcript.tail(of:bytes: 8 << 20)`. A history page starts
// at its cursor and looks at no more than this much earlier content.
const ReadBudget = 8 << 20

// AskTool is the tool Claude Code stops on when it wants a decision rather
// than a file, and AskMarker is what a question call's text starts with. A question
// is the one call whose arguments are the content, so it carries them — as
// JSON after a marker no transcript contains and no keyboard produces — and a
// renderer that has not been taught about it can tell data from a summary.
const (
	AskTool   = "AskUserQuestion"
	AskMarker = "\x01ask\x01"
)

// Entry is one thing in a conversation, in the Swift app's shape.
//
// Text is what a reader sees. On a tool call it is the one line describing
// what the tool was asked to do — a command, a path, a query — never the
// payload, except for AskTool, whose questions are the point.
type Entry struct {
	Kind string
	Text string
	// Before is the start of the JSONL row this entry came from. It is used
	// only by the paged reader to preserve whole rows at page boundaries.
	Before int64
	// RowOrdinal distinguishes identical entries from the same native JSONL row.
	RowOrdinal int
	// Tool names the tool on a call. A result carries none.
	Tool string
	// At is Unix seconds, or 0 when the record carried no timestamp.
	At         int64
	ImageCount int
	// Source identifies the background agent, peer or Clawdline session that
	// spoke. SourceMode belongs to peer and message entries; SourceAssistant
	// says which assistant sent a Clawdline message.
	Source             string
	SourceMode         string
	SourceAssistant    string
	SourceConversation string
	Notice             *Notice
	// ArtifactIDs are the pictures an assistant turn showed with
	// `<clawdline-image id="…">`, in order. Ids only: what each one is — a
	// picture, an expired one, an unknown one — is asked of the image stores
	// when the entry is served, because that answer changes while the
	// transcript does not.
	ArtifactIDs []string
	// Artifacts are the pictures a Clawdline session message carried, as its
	// envelope described them.
	Artifacts   []ImageRef
	FileChanges []FileChange
	Plan        []PlanStep
	Activity    *Activity

	// Claude records a message from another session twice: once when it is
	// queued and once when it is delivered. These two tell the copies apart,
	// and never leave this package.
	peerMessageID string
	peerDelivery  bool
}

// FileChange is one file a tool changed. Codex carries the exact patch and a
// Claude `Write` carries the whole new file; either is kept as it was
// recorded rather than being turned into prose.
type FileChange struct {
	Path        string
	Kind        string
	UnifiedDiff *string
	Content     *string
	MovePath    *string
}

// PlanStep is one checklist row. The status is Codex app-server's spelling
// (`inProgress`), not the rollout's (`in_progress`).
type PlanStep struct {
	Step   string
	Status string
}

// Activity is what a Codex tool item recorded about itself beyond its one
// line: `called` for an MCP call with a title, `explored` for a shell
// command Codex already classified as reads and searches.
type Activity struct {
	Kind   string
	Title  *string
	Status *string
	// DurationMs is nil when the record did not say how long it took.
	DurationMs *int64
	Result     *string
	ToolResult *ToolResult
	Actions    []Action
}

// Action is one read or search inside an explored command. A field is nil
// when the record did not carry it, which is different from carrying "".
type Action struct {
	Kind    string
	Command *string
	Name    *string
	Path    *string
	Query   *string
}

// Notice is a decoded Clawdline notice. Only the fields its kind carries are
// set; Body is the prose the entry shows.
type Notice struct {
	Kind               string
	RequestID          string
	RequesterSessionID string
	WakeCondition      string
	Audience           string
	Task               *NoticeTask
	State              string
	ResultPath         string
	Outstanding        int64
	Leftovers          int64
	ClaimsReleased     bool
	ChildMayStillWrite bool
	NoticeID           string
	AckPath            string
	Overlaps           []NoticeOverlap
	WaitID             string
	Repository         string
	Paths              []string
	WaiterSessionID    string
	Reason             string
	ReleaseCondition   string
	Commit             string
	Note               string
	HandoffID          string
	Assistant          string
	ProjectDir         string
	Title              string
	Body               string
}

type NoticeTask struct {
	ID    string
	Title string
}

type NoticeOverlap struct {
	Task NoticeTask
	Path string
}

// Page is one read of a record: its newest entries, oldest first, and the
// signature of the bytes they were read from.
type Page struct {
	Entries   []Entry
	Signature string
	// NextBefore is the exclusive end for the next older page; zero means the
	// beginning of the record was reached.
	NextBefore int64
	// NextAfter is the byte offset just past the last complete row at the
	// time of the read: the cursor ReadClaudeAfter and ReadCodexAfter take to
	// read only what is appended later.
	NextAfter int64
	// Unread is how many bytes before the read window were never looked at,
	// when the window ran out before `limit` entries were found: the
	// conversation goes back further than Entries shows. Zero when the read
	// reached the record's start, or found all it was asked for first. The
	// Swift app cuts the same window and does not say so (limits N17).
	Unread int64
}

// FirstUser returns the first words a person contributed to a conversation.
// Smart naming follows the same parsed entries as the visible transcript, so a
// Clawdline notice, peer message or provider bookkeeping row can never become
// the prompt merely because it appeared first in the file.
//
// The read reuses ReadBudget, but from the beginning of the record: naming a
// session must not turn a very large rollout into an unbounded disk read. A
// first user turn beyond that budget is ErrNotFound, which is distinct from a
// record that could not be opened.
func FirstUser(path, assistant string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", recordError(err)
	}
	defer f.Close()

	scan := bufio.NewScanner(io.LimitReader(f, ReadBudget+1))
	scan.Buffer(make([]byte, chunk), ReadBudget)
	for scan.Scan() {
		var entries []Entry
		if assistant == "codex" {
			entries = codexEntries(scan.Bytes())
		} else {
			entries = claudeEntries(scan.Bytes(), false)
		}
		for _, entry := range entries {
			if entry.Kind == KindUser && strings.TrimSpace(entry.Text) != "" {
				return strings.TrimSpace(entry.Text), nil
			}
		}
	}
	if err := scan.Err(); err != nil {
		return "", recordError(err)
	}
	return "", ErrNotFound
}

// ReadClaude returns the newest `limit` entries of a Claude conversation.
func ReadClaude(path string, limit int) (Page, error) {
	return readPage(path, func(r io.ReaderAt, size int64) ([]Entry, int64) {
		return parseClaude(r, size, limit, false)
	})
}

// ReadClaudeAgent reads a dedicated Claude subagent record. Sidechain rows
// are noise in the parent transcript and the substance of this one, so this
// entry point deliberately includes them.
func ReadClaudeAgent(path string, limit int) (Page, error) {
	return readPage(path, func(r io.ReaderAt, size int64) ([]Entry, int64) {
		return parseClaude(r, size, limit, true)
	})
}

// ReadCodex returns the newest `limit` entries of a Codex thread.
func ReadCodex(path string, limit int) (Page, error) {
	return readPage(path, func(r io.ReaderAt, size int64) ([]Entry, int64) {
		return parseCodex(r, size, limit)
	})
}

// readPage reads one stable snapshot: if the file moved while its tail was
// being read, it is read once more, so the entries and the signature describe
// the same bytes. A record that is not there is ErrNoRecord, and one that
// could not be opened is an UnreadableError.
func readPage(path string, parse func(io.ReaderAt, int64) ([]Entry, int64)) (Page, error) {
	var page Page
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.Open(path)
		if err != nil {
			return Page{}, recordError(err)
		}
		before, err := f.Stat()
		if err != nil {
			f.Close()
			return Page{}, recordError(err)
		}
		entries, unread := parse(f, before.Size())
		page = Page{
			Entries:   entries,
			Signature: signature(before),
			Unread:    unread,
		}
		f.Close()
		after, err := os.Stat(path)
		if err != nil || signature(after) == page.Signature {
			break
		}
	}
	return page, nil
}

func signature(info os.FileInfo) string {
	return fmt.Sprintf("%d-%d", info.Size(), info.ModTime().Unix())
}

// eachLineFromEnd hands every non-empty line of the last ReadBudget bytes to
// body, newest first, until body returns false.
//
// The window is read backwards a chunk at a time, so the cost follows how far
// back the answer is rather than how large the file is. The first line of a
// window that does not start at byte zero was almost certainly cut by the
// seek, and is dropped — as the Swift app drops it.
//
// It answers how many bytes it never handed over because the window ran out
// before body had what it wanted: everything before the window, and the line
// the seek cut. Zero when body said it was done, or the window reached the
// start of the record. That number is what the Swift app's reader throws away
// without a word (limits N17), and a page that shows it can say so.
func eachLineFromEnd(r io.ReaderAt, size int64, body func([]byte) bool) (unread int64) {
	floor := size - ReadBudget
	if floor < 0 {
		floor = 0
	}
	pos := size
	var carry []byte
	for pos > floor {
		step := int64(chunk)
		if pos-floor < step {
			step = pos - floor
		}
		pos -= step
		buf := make([]byte, step, step+int64(len(carry)))
		if _, err := r.ReadAt(buf, pos); err != nil && err != io.EOF {
			// Everything from here back is unread, and nothing says whether
			// the answer was in it.
			return pos + step
		}
		data := append(buf, carry...)
		// Everything after the first newline is whole; what comes before it
		// waits for the next chunk to bring its beginning.
		first := bytes.IndexByte(data, '\n')
		if first < 0 {
			carry = data
			continue
		}
		rest := data[first+1:]
		for len(rest) > 0 {
			cut := bytes.LastIndexByte(rest, '\n')
			line := rest[cut+1:]
			if len(line) > 0 && !body(line) {
				return 0
			}
			if cut < 0 {
				break
			}
			rest = rest[:cut]
		}
		carry = data[:first]
	}
	if floor == 0 {
		if len(carry) > 0 {
			body(carry)
		}
		return 0
	}
	return floor + int64(len(carry))
}
