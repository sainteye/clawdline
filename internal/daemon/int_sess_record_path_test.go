package daemon

import ()

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// movedClaudeSession is a Claude session whose process now sits in a
// different directory from the one it was launched in. Claude Code filed its
// record under the launch directory, which only the registry still names; the
// process table reports where the process is now.
func intSessMovedClaudeSession(t *testing.T) (*transcript.Host, session.Session, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	launched := filepath.Join(home, "launched")
	moved := filepath.Join(home, "launched", "moved")
	const pid = 4242
	const conv = "0c0ffee0-0000-4000-8000-00000000c0de"
	registry := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(registry, 0o755); err != nil {
		t.Fatal(err)
	}
	entry := `{"pid":4242,"sessionId":"` + conv + `","cwd":"` + launched + `"}`
	if err := os.WriteFile(filepath.Join(registry, strconv.Itoa(pid)+".json"), []byte(entry), 0o600); err != nil {
		t.Fatal(err)
	}
	record := transcript.ClaudePath(home, launched, conv)
	if err := os.MkdirAll(filepath.Dir(record), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","timestamp":"2026-10-18T00:00:00.000Z","message":{"role":"user","content":"hello"}}` + "\n"
	if err := os.WriteFile(record, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	host := transcript.NewHost()
	host.Home = home
	host.Refresh()
	item := session.Session{ID: "%42", PID: pid, Assistant: session.AssistantClaude, CWD: moved, ConversationID: conv}
	return host, item, record, transcript.ClaudePath(home, moved, conv)
}

// One Session has one record. A Session that changed directory after it was
// launched is read from the launch directory's record by every reader in this
// package: the conversation page, the session's facts, the start screen's
// "already open" set, and the host's own readers.
func TestIntSessOneSessionHasOneRecord(t *testing.T) {
	host, item, launchedRecord, movedRecord := intSessMovedClaudeSession(t)
	s := intSessRecordServer(t, host, item)
	if got := recordPath(s, item); got != launchedRecord {
		t.Fatalf("reader path = %q, want the registry's %q", got, launchedRecord)
	}
	if got := host.RecordPath(item); got != launchedRecord {
		t.Fatalf("host path = %q, want %q", got, launchedRecord)
	}
	if a := host.LastActivity(t.Context(), item); a.Reason != "" {
		t.Fatalf("host did not find the record: %+v", a)
	}
	page := intSessTranscriptPage(t, s, item.ID)
	if page.Note != "" || len(page.Entries) == 0 {
		t.Fatalf("the conversation page did not read the record: %+v", page)
	}
	intSessAssertLiveHistory(t, s, item, launchedRecord)

	if _, err := os.Stat(movedRecord); !os.IsNotExist(err) {
		t.Fatalf("the scanned directory should hold no record: %v", err)
	}
}

func TestIntSessRemoteControlUsesTheSameTranscriptAndLiveHistoryIdentity(t *testing.T) {
	host, item, record, _ := intSessMovedClaudeSession(t)
	item.ID, item.Backend = "claude-remote:4242:fixture", session.BackendClaudeRemote
	s := intSessRecordServer(t, host, item)
	row := intSessWire(t, intSessRow(t, s, item))
	if row["backend"] != "claude_remote" || row["sessionId"] != item.ConversationID {
		t.Fatalf("remote row lost its local identity: %+v", row)
	}
	page := intSessTranscriptPage(t, s, item.ID)
	if page.Note != "" || len(page.Entries) != 1 || page.Entries[0].Text != "hello" {
		t.Fatalf("remote history was not readable: %+v", page)
	}
	intSessAssertLiveHistory(t, s, item, record)
}

// Without a registry entry the scan's directory is the answer, as before;
// and a daemon whose identity port is not the host still finds records there.
func TestIntSessARecordFallsBackToTheScannedDirectory(t *testing.T) {
	_, item, _, movedRecord := intSessMovedClaudeSession(t)
	item.PID = 9999
	host := transcript.NewHost()
	host.Home = os.Getenv("HOME")
	host.Refresh()
	for name, s := range map[string]*Server{
		"host":    intSessRecordServer(t, host, item),
		"no host": intSessNewWithHome(t, filepath.Join(t.TempDir(), "state"), host.Home),
	} {
		if got := recordPath(s, item); got != movedRecord {
			t.Fatalf("%s: path = %q, want the scan's %q", name, got, movedRecord)
		}
	}
	none := item
	none.ConversationID = ""
	if got := recordPath(intSessNew(t), none); got != "" {
		t.Fatalf("a session with no conversation id has a record: %q", got)
	}
}

func intSessRecordServer(t *testing.T, host *transcript.Host, item session.Session) *Server {
	t.Helper()
	s := intSessNewWithHome(t, filepath.Join(t.TempDir(), "state"), host.Home)
	s.intSessConfigureInventory(app.Inventory{Identity: host, Process: intSessFixedInventory{inv: session.Inventory{Complete: true, Sessions: []session.Session{item}}}})
	return s
}

func intSessAssertLiveHistory(t *testing.T, s *Server, item session.Session, record string) {
	t.Helper()
	// The fixture's registry identifies the launch directory even though the process moved.
	project := filepath.Join(os.Getenv("HOME"), "launched")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}

	intSessBindSessions(s, func(rt *daemonports.SessionRuntime) {
		rt.Core.ListProjectPlaces = func([]string, int) []projects.Place {
			return []projects.Place{{ID: projects.PlaceID(project), Path: project}}
		}
	})
	req := intSessRequest(http.MethodGet, "/v1/places/"+projects.PlaceID(project)+"/sessions/claude", "", "")
	rec := httptest.NewRecorder()
	s.intSessReadRoute(rec, req)
	var reply contract.PastSessionList
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("history for %s: %d %s (%v)", record, rec.Code, rec.Body, err)
	}
	if len(reply.Sessions) != 1 || reply.Sessions[0].ID != item.ConversationID || !reply.Sessions[0].Live {
		t.Fatalf("history does not mark the conversation from %q live: %+v", record, reply.Sessions)
	}
}
