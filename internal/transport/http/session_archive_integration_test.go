package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func archivePane(conversation string) *pane {
	return &pane{s: session.Session{ID: "%4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		State: session.StateIdle, CWD: "/nowhere/quiet-project", ConversationID: conversation, Label: "quiet work",
		TTY: "ttys004", PID: os.Getpid()}}
}

func archiveServer(t *testing.T, p *pane) *Server {
	t.Helper()
	s := paneServer(t, p)
	bindFixtureProjects(s, &icon.Registry{})
	return s
}

func archivedResponse(t *testing.T, s *Server) *httptest.ResponseRecorder {
	t.Helper()
	local, _, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/sessions/archived", nil)
	req.Host = "127.0.0.1"
	req.Header.Set("Authorization", "Bearer "+local)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func archivedNow(t *testing.T, s *Server) contract.ArchivedSessions {
	t.Helper()
	rec := archivedResponse(t, s)
	var got contract.ArchivedSessions
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
	}
	return got
}

// An archive retried under its key closes once and is answered with the
// first answer: the close's shape and the row it recorded.
func RunAnArchiveRetriedUnderItsKeyClosesOnce(t *testing.T, mount MountSessions) {
	p := archivePane("conv-quiet")
	s := archiveServer(t, p)
	mount(t, s)
	first := act(t, s, "archive", "%4", "archive-1", `{}`)
	again := act(t, s, "archive", "%4", "archive-1", `{}`)
	if first.Code != 200 || again.Code != 200 {
		t.Fatalf("answers %d %s / %d %s", first.Code, first.Body, again.Code, again.Body)
	}
	if got := p.done(); len(got) != 1 || got[0] != "close" {
		t.Fatalf("terminal saw %q; the retry closed a second time", got)
	}
	if again.Header().Get("Idempotent-Replayed") != "true" || again.Body.String() != first.Body.String() {
		t.Fatalf("the retry was not the first answer: %q vs %q", again.Body, first.Body)
	}
	var answer contract.ArchiveAnswer
	if err := json.Unmarshal(first.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if !answer.OK || answer.ID != "%4" || answer.Action != "archived" || answer.Forced ||
		answer.Archived.ConversationID != "conv-quiet" || answer.Archived.CWD != "/nowhere/quiet-project" ||
		answer.Archived.PlaceLabel != "quiet-project" || answer.Archived.Title == "" || answer.Archived.ArchivedAt == 0 || answer.Archived.Icon == nil {
		t.Fatalf("answer = %+v", answer)
	}
	list := archivedNow(t, s)
	if len(list.Sessions) != 1 || list.Sessions[0].ConversationID != "conv-quiet" || list.Sessions[0].Icon == nil {
		t.Fatalf("list = %+v", list)
	}
}

// An archive names its key, needs a device that may send, and a session with
// no conversation is refused before anything is closed.
func RunAnArchiveNeedsAKeyASenderAndAConversation(t *testing.T, mount MountSessions) {
	p := archivePane("conv-quiet")
	s := archiveServer(t, p)
	mount(t, s)
	if rec := act(t, s, "archive", "%4", "", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("with no key: %d %s", rec.Code, rec.Body)
	}
	req := asDevice(httptest.NewRequest(http.MethodPost, "/v1/sessions/%254/archive", strings.NewReader(`{}`)), "viewer", false)
	rec := httptest.NewRecorder()
	s.sessionAction(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a caller with read capability: %d %s", rec.Code, rec.Body)
	}
	nothing := archivePane("")
	s = archiveServer(t, nothing)
	mount(t, s)
	if rec := act(t, s, "archive", "%4", "k2", `{"force":true}`); rec.Code != http.StatusConflict ||
		codeOf(t, rec) != app.ArchiveNoConversation {
		t.Fatalf("no conversation: %d %s", rec.Code, rec.Body)
	}
	if len(nothing.done()) != 0 || len(archivedNow(t, s).Sessions) != 0 {
		t.Fatalf("closed %q, listed %+v", nothing.done(), archivedNow(t, s))
	}
}

func RunArchiveUsesTheSameCurrentCloseEvidenceAsClose(t *testing.T, mount MountSessions) {
	p := archivePane("conv-quiet")
	s := archiveServer(t, p)
	mount(t, s)
	stale := act(t, s, "archive", "%4", "archive-stale", `{"expected_closeability_version":"stale"}`)
	if stale.Code != http.StatusConflict || codeOf(t, stale) != "close_not_proven" || len(p.done()) != 0 {
		t.Fatalf("stale archive: %d %s, terminal=%q", stale.Code, stale.Body, p.done())
	}
	if _, err := s.workV2().CreateSessionTodos(context.Background(), app.NewSessionTodosV2{
		SessionID: "conv-quiet", Texts: []string{"finish the work"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	blocked := act(t, s, "archive", "%4", "archive-blocked", `{}`)
	if blocked.Code != http.StatusConflict || codeOf(t, blocked) != "close_blocked" || len(p.done()) != 0 {
		t.Fatalf("blocked archive: %d %s, terminal=%q", blocked.Code, blocked.Body, p.done())
	}
	current := s.sessionsPayloadFrom(context.Background(), s.freshReading(context.Background())).Sessions[0].Closeability.Version
	if _, err := s.workV2().CreateSessionTodos(context.Background(), app.NewSessionTodosV2{
		SessionID: "conv-quiet", Texts: []string{"newly assigned work"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	changed := act(t, s, "archive", "%4", "archive-old-force",
		fmt.Sprintf(`{"force":true,"expected_closeability_version":%q}`, current))
	if changed.Code != http.StatusConflict || codeOf(t, changed) != "close_not_proven" || len(p.done()) != 0 {
		t.Fatalf("new duty under an old forced decision: %d %s, terminal=%q", changed.Code, changed.Body, p.done())
	}
}
