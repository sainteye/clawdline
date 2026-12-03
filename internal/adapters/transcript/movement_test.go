package transcript

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/session"
)

func writeTranscript(t *testing.T, path string, stamps ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := ""
	for _, s := range stamps {
		body += `{"type":"assistant","timestamp":"` + s + `","message":{"role":"assistant"}}` + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func claudeHost(t *testing.T) (*Host, string) {
	t.Helper()
	home := t.TempDir()
	return &Host{Home: home, titles: NewTitles(), shells: NewShells(), movements: NewMovements()}, home
}

func claudeSession(cwd, id string) session.Session {
	return session.Session{ID: "t1", Assistant: session.AssistantClaude, CWD: cwd, ConversationID: id}
}

func TestCodexCapacityFailureNeedsAttentionUntilANewTurn(t *testing.T) {
	h, home := claudeHost(t)
	id := "c6000004-0000-4000-8000-000000000004"
	path := filepath.Join(home, ".codex", "sessions", "rollout-"+id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	failure := `{"timestamp":"2026-10-05T07:43:58.922Z","type":"event_msg","payload":{"type":"task_complete","last_agent_message":null,"error":{"message":"Selected model is at capacity. Please try a different model.","codex_error_info":"server_overloaded"}}}` + "\n"
	metadata := `{"timestamp":"2026-10-05T07:43:59.922Z","type":"event_msg","payload":{"type":"token_count","info":null}}` + "\n"
	row := session.Session{Assistant: session.AssistantCodex, ConversationID: id}
	for _, tc := range []struct {
		name, after string
		want        session.ProviderBlock
	}{
		{"failure", "", session.ProviderBlockModelCapacity},
		{"metadata does not clear", metadata, session.ProviderBlockModelCapacity},
		{"partial last record", metadata + `{"type":"event_msg","payload":`, session.ProviderBlockModelCapacity},
		{"typed code", `{"type":"event_msg","payload":{"type":"task_complete","error":{"codex_error_info":"server_overloaded","message":"Temporarily unavailable"}}}` + "\n", session.ProviderBlockModelCapacity},
		{"message fallback", `{"type":"event_msg","payload":{"type":"task_complete","error":{"message":"Selected model is at capacity. Please try a different model."}}}` + "\n", session.ProviderBlockModelCapacity},
		{"different failure", `{"type":"event_msg","payload":{"type":"task_complete","error":{"codex_error_info":"unauthorized","message":"Sign in again"}}}` + "\n", ""},
		{"next turn", `{"type":"event_msg","payload":{"type":"task_started"}}` + "\n", ""},
		{"success", `{"type":"event_msg","payload":{"type":"task_complete","error":null}}` + "\n", ""},
		{"interrupted", `{"type":"event_msg","payload":{"type":"turn_aborted","reason":"interrupted"}}` + "\n", ""},
		{"quoted error", `{"type":"event_msg","payload":{"type":"task_complete","error":null}}` + "\n" + `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"text":"Selected model is at capacity. Please try a different model."}]}}` + "\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(failure+tc.after), 0o600); err != nil {
				t.Fatal(err)
			}
			for range 2 { // The cached result must preserve the same failure.
				got := h.LastActivity(context.Background(), row)
				if got.ProviderBlock != tc.want {
					t.Fatalf("block = %q, want %q", got.ProviderBlock, tc.want)
				}
			}
		})
	}
}

// The reason this reads the record and not the file: something on this machine
// touches transcripts without appending a turn, and three sessions nobody had
// spoken to since the previous day all carried the same afternoon mtime.
func TestTheFilesClockIsNotTheAnswer(t *testing.T) {
	h, home := claudeHost(t)
	cwd := "/code/example"
	id := "c6000001-0000-4000-8000-000000000001"
	path := ClaudePath(home, cwd, id)
	writeTranscript(t, path, "2026-09-19T06:53:38.306Z")

	// Touched now, with nothing appended.
	now := time.Now()
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}

	got := h.LastActivity(context.Background(), claudeSession(cwd, id))
	if !got.Known() {
		t.Fatalf("a readable record answered %+v", got)
	}
	want := time.Date(2026, 9, 19, 6, 53, 38, 0, time.UTC)
	if got.At.Unix() != want.Unix() {
		t.Fatalf("the answer was %v, want the newest turn's own time %v", got.At.UTC(), want)
	}
	if got.Evidence != session.EvidenceTranscript {
		t.Fatalf("evidence was %q", got.Evidence)
	}
}

// A turn that is appended does move the answer, and the newest one wins.
func TestANewTurnMovesTheAnswer(t *testing.T) {
	h, home := claudeHost(t)
	cwd := "/code/example"
	id := "c6000002-0000-4000-8000-000000000002"
	path := ClaudePath(home, cwd, id)
	writeTranscript(t, path, "2026-09-19T06:53:38.306Z")
	s := claudeSession(cwd, id)

	first := h.LastActivity(context.Background(), s)
	writeTranscript(t, path, "2026-09-19T06:53:38.306Z", "2026-09-20T11:00:00.100Z")
	second := h.LastActivity(context.Background(), s)

	if !second.At.After(first.At) {
		t.Fatalf("an appended turn did not move the answer: %v then %v", first.At, second.At)
	}
	if second.At.UTC().Format(time.RFC3339) != "2026-09-20T11:00:00Z" {
		t.Fatalf("the newest turn did not win: %v", second.At.UTC())
	}
}

// The record is opened only when it has changed: an unchanged file is one
// stat, which is what keeps a list redrawn every two seconds off the disk.
func TestAnUnchangedRecordIsNotOpened(t *testing.T) {
	h, home := claudeHost(t)
	cwd := "/code/example"
	id := "c6000003-0000-4000-8000-000000000003"
	path := ClaudePath(home, cwd, id)
	writeTranscript(t, path, "2026-09-19T06:53:38.306Z")
	s := claudeSession(cwd, id)

	first := h.LastActivity(context.Background(), s)
	// The file is replaced with one that has no readable turn in it at all,
	// at the same size and modification time. A reading that opened it would
	// change its answer; one that trusted the cache does not.
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	filler := make([]byte, st.Size())
	for i := range filler {
		filler[i] = 'x'
	}
	if err := os.WriteFile(path, filler, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}

	again := h.LastActivity(context.Background(), s)
	if !again.Known() || !again.At.Equal(first.At) {
		t.Fatalf("an unchanged record was opened again: %+v then %+v", first, again)
	}
}

// Every kind of nothing is named, and none of them is a time.
func TestEveryKindOfNothingIsNamed(t *testing.T) {
	h, home := claudeHost(t)
	cwd := "/code/example"

	cases := []struct {
		name string
		in   session.Session
		want session.ActivityReason
		set  func()
	}{
		{
			name: "no conversation yet",
			in:   claudeSession(cwd, ""),
			want: session.ActivityNoRecord,
		},
		{
			name: "the record is not there",
			in:   claudeSession(cwd, "c6000006-0000-4000-8000-000000000006"),
			want: session.ActivityNoRecord,
		},
		{
			name: "the record carries no turn this can read",
			in:   claudeSession(cwd, "c6000004-0000-4000-8000-000000000004"),
			want: session.ActivityUnreadable,
			set: func() {
				p := ClaudePath(home, cwd, "c6000004-0000-4000-8000-000000000004")
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("not a transcript\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "an assistant this cannot answer for",
			in:   session.Session{ID: "t", Assistant: session.Assistant("something-else")},
			want: session.ActivityUnsupported,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.set != nil {
				c.set()
			}
			got := h.LastActivity(context.Background(), c.in)
			if got.Known() {
				t.Fatalf("answered with a time: %+v", got)
			}
			if !got.At.IsZero() {
				t.Fatalf("carried a time anyway: %v", got.At)
			}
			if got.Unknown() != c.want {
				t.Fatalf("said %q, want %q", got.Unknown(), c.want)
			}
			if got.Detail == "" {
				t.Fatalf("said %q with no sentence a reader can act on", got.Unknown())
			}
		})
	}
}

// A half-written last line is stepped over rather than read as the answer.
func TestATruncatedLastRecordIsSteppedOver(t *testing.T) {
	h, home := claudeHost(t)
	cwd := "/code/example"
	id := "c6000005-0000-4000-8000-000000000005"
	path := ClaudePath(home, cwd, id)
	writeTranscript(t, path, "2026-09-19T06:53:38.306Z")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	// An append caught mid-flight: the key is there and its value is not.
	if _, err := f.WriteString(`{"type":"assistant","timestamp":"2026-09-2`); err != nil {
		t.Fatal(err)
	}
	f.Close()

	got := h.LastActivity(context.Background(), claudeSession(cwd, id))
	if !got.Known() {
		t.Fatalf("a truncated tail lost the whole answer: %+v", got)
	}
	if got.At.UTC().Format(time.RFC3339) != "2026-09-19T06:53:38Z" {
		t.Fatalf("read the truncated value: %v", got.At.UTC())
	}
}

// A working Codex turn appends tool rows on nearly every pass; only the row a
// reader is waiting for moves ReplyAt, so Cloud can coalesce the rest and
// still send the answer at once.
func TestOnlyAReplyMovesReplyAt(t *testing.T) {
	h, home := claudeHost(t)
	id := "c6000005-0000-4000-8000-000000000005"
	path := filepath.Join(home, ".codex", "sessions", "rollout-"+id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	item := func(stamp, body string) string {
		return `{"timestamp":"` + stamp + `","type":"event_msg","payload":{"type":"item_completed","item":` + body + `}}` + "\n"
	}
	user := item("2026-11-10T08:00:00.100Z", `{"type":"UserMessage","content":[{"type":"Text","text":"check it"}]}`)
	tool := item("2026-11-10T08:00:30.100Z", `{"type":"CommandExecution","command":"ls","parsed_cmd":[{"type":"list_files","cmd":"ls"}]}`)
	chatter := `{"timestamp":"2026-11-10T08:01:00.100Z","type":"event_msg","payload":{"type":"token_count","info":null}}` + "\n"
	reply := item("2026-11-10T08:02:00.100Z", `{"type":"AgentMessage","content":[{"type":"Text","text":"done"}]}`)
	row := session.Session{Assistant: session.AssistantCodex, ConversationID: id}
	for _, tc := range []struct {
		name, body string
		at, reply  string
	}{
		{"the person's message", user, "2026-11-10T08:00:00Z", "2026-11-10T08:00:00Z"},
		{"a tool row", user + tool, "2026-11-10T08:00:30Z", "2026-11-10T08:00:00Z"},
		{"metadata", user + tool + chatter, "2026-11-10T08:01:00Z", "2026-11-10T08:00:00Z"},
		{"the answer", user + tool + chatter + reply, "2026-11-10T08:02:00Z", "2026-11-10T08:02:00Z"},
		{"a half-written row after it", user + tool + chatter + reply + `{"timestamp":"2026-11-10T08:03:00.1`, "2026-11-10T08:02:00Z", "2026-11-10T08:02:00Z"},
	} {
		if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		for range 2 { // the cached answer carries the same reply time
			got := h.LastActivity(context.Background(), row)
			if got.At.UTC().Truncate(time.Second).Format(time.RFC3339) != tc.at || got.ReplyAt.UTC().Format(time.RFC3339) != tc.reply {
				t.Fatalf("%s: at=%v reply=%v, want at=%s reply=%s", tc.name, got.At, got.ReplyAt, tc.at, tc.reply)
			}
		}
	}
}

func claudeLine(stamp, body string) string {
	return `{"type":"assistant","timestamp":"` + stamp + `","message":{"role":"assistant","content":[` + body + `]}}` + "\n"
}

// A Claude reading parses only what was appended since the last one: a long
// tool-only stretch keeps the last reply time, a row half written on one pass
// is read whole on the next, and a record that shrank is read again.
func TestReplyAtFollowsOnlyWhatWasAppended(t *testing.T) {
	h, home := claudeHost(t)
	s := claudeSession("/w", "c7000001-0000-4000-8000-000000000001")
	path := ClaudePath(home, "/w", s.ConversationID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	reply := func(stamp string) string { return claudeLine(stamp, `{"type":"text","text":"done"}`) }
	tool := func(stamp string) string {
		return claudeLine(stamp, `{"type":"tool_use","id":"t","name":"Bash","input":{"command":"ls"}}`)
	}
	body := reply("2026-11-10T08:00:00.100Z")
	check := func(name, wantAt, wantReply string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		got := h.LastActivity(context.Background(), s)
		if wantAt != "" && got.At.UTC().Format(time.RFC3339) != wantAt || got.ReplyAt.UTC().Format(time.RFC3339) != wantReply {
			t.Fatalf("%s: at=%v reply=%v, want at=%s reply=%s", name, got.At.UTC(), got.ReplyAt.UTC(), wantAt, wantReply)
		}
	}
	check("the first reply", "2026-11-10T08:00:00Z", "2026-11-10T08:00:00Z")
	for i := 1; i <= 3; i++ {
		body += tool(fmt.Sprintf("2026-11-10T08:00:%02d.100Z", i*10))
		check(fmt.Sprintf("tool row %d", i), fmt.Sprintf("2026-11-10T08:00:%02dZ", i*10), "2026-11-10T08:00:00Z")
	}
	half := reply("2026-11-10T08:01:00.100Z")
	body += half[:len(half)/2]
	check("a reply half written", "", "2026-11-10T08:00:00Z")
	body += half[len(half)/2:]
	check("the reply finished", "2026-11-10T08:01:00Z", "2026-11-10T08:01:00Z")
	body = tool("2026-11-10T09:00:00.100Z")
	check("a record that shrank", "2026-11-10T09:00:00Z", "0001-01-01T00:00:00Z")
}

func TestCodexPromptContextUsesTheCurrentSuccessfulFinalReply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	request := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"Check the fixture."}]}}}` + "\n"
	commentary := `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","content":[{"type":"text","text":"I am checking it."}]}}}` + "\n"
	completion := `{"timestamp":"2026-10-05T07:43:58.922Z","type":"event_msg","payload":{"type":"task_complete","last_agent_message":"The fixture builds.","error":null}}` + "\n"
	nextTurn := `{"type":"event_msg","payload":{"type":"task_started"}}` + "\n"
	_, completed := codexTurnStatus([]byte(completion))
	if completed.IsZero() {
		t.Fatal("successful lifecycle event was missed")
	}
	for _, tc := range []struct {
		name, record string
		want         bool
	}{
		{"complete", request + commentary + completion, true},
		{"new turn started", request + commentary + completion + nextTurn, false},
		{"completion without its own user message", request + completion +
			strings.Replace(completion, "58.922Z", "59.922Z", 1), false},
		{"incomplete final line", request + commentary + strings.TrimRight(completion, "\n"), false},
		{"failed turn", request + strings.Replace(completion, `"error":null`, `"error":{"message":"failed"}`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(tc.record)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			_, at := codexTurnStatus(data)
			gotRequest, gotReply := CodexPromptContext(path, at)
			if tc.want && (gotRequest != "Check the fixture." || gotReply != "The fixture builds.") ||
				!tc.want && (gotRequest != "" || gotReply != "") {
				t.Fatalf("context: %q / %q", gotRequest, gotReply)
			}
			if tc.name == "new turn started" {
				if gotRequest, _ := CodexPromptContext(path, completed); gotRequest != "" {
					t.Fatal("old completion was still eligible")
				}
			}
		})
	}
}
