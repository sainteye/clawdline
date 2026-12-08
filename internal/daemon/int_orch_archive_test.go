package daemon

import ()

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func intOrchArchivePane(conversation string) *intOrchPane {
	return &intOrchPane{item: session.Session{ID: "%4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		State: session.StateIdle, CWD: "/nowhere/quiet-project", ConversationID: conversation, Label: "quiet work",
		TTY: "ttys004", PID: os.Getpid()}}
}

func intOrchArchivedResponse(t *testing.T, s *Server) *httptest.ResponseRecorder {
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

func intOrchArchivedNow(t *testing.T, s *Server) contract.ArchivedSessions {
	t.Helper()
	rec := intOrchArchivedResponse(t, s)
	var got contract.ArchivedSessions
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
	}
	return got
}

func TestAnArchiveRetriedUnderItsKeyClosesOnce(t *testing.T) {
	p := intOrchArchivePane("conv-quiet")
	s := intOrchPaneServer(t, p)
	first := intOrchSessionAction(t, s, "%4", "archive", "archive-1", `{}`)
	again := intOrchSessionAction(t, s, "%4", "archive", "archive-1", `{}`)
	if first.Code != 200 || again.Code != 200 {
		t.Fatalf("answers %d %s / %d %s", first.Code, first.Body, again.Code, again.Body)
	}
	if got := p.intOrchRecorded(); len(got) != 1 || got[0] != "close" {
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
	list := intOrchArchivedNow(t, s)
	if len(list.Sessions) != 1 || list.Sessions[0].ConversationID != "conv-quiet" || list.Sessions[0].Icon == nil {
		t.Fatalf("list = %+v", list)
	}
}

func TestAnArchiveNeedsAKeyASenderAndAConversation(t *testing.T) {
	p := intOrchArchivePane("conv-quiet")
	s := intOrchPaneServer(t, p)
	if rec := intOrchSessionAction(t, s, "%4", "archive", "", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("with no key: %d %s", rec.Code, rec.Body)
	}
	_, reader, err := daemonports.GateForConfig(s.cfg).Authority().AddDeviceWithPermission("viewer", true)
	if err != nil {
		t.Fatal(err)
	}
	rec := intOrchServe(s.Handler(), intOrchRequest(http.MethodPost, "/v1/sessions/%254/archive", `{}`, reader, "", "reader-archive"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a caller with read capability: %d %s", rec.Code, rec.Body)
	}
	nothing := intOrchArchivePane("")
	s = intOrchPaneServer(t, nothing)
	if rec := intOrchSessionAction(t, s, "%4", "archive", "k2", `{"force":true}`); rec.Code != http.StatusConflict ||
		intOrchRefusal(rec) != app.ArchiveNoConversation {
		t.Fatalf("no conversation: %d %s", rec.Code, rec.Body)
	}
	if len(nothing.intOrchRecorded()) != 0 || len(intOrchArchivedNow(t, s).Sessions) != 0 {
		t.Fatalf("closed %q, listed %+v", nothing.intOrchRecorded(), intOrchArchivedNow(t, s))
	}
}

func TestArchiveUsesTheSameCurrentCloseEvidenceAsClose(t *testing.T) {
	p := intOrchArchivePane("conv-quiet")
	s := intOrchPaneServer(t, p)
	stale := intOrchSessionAction(t, s, "%4", "archive", "archive-stale", `{"expected_closeability_version":"stale"}`)
	if stale.Code != http.StatusConflict || intOrchRefusal(stale) != "close_not_proven" || len(p.intOrchRecorded()) != 0 {
		t.Fatalf("stale archive: %d %s, terminal=%q", stale.Code, stale.Body, p.intOrchRecorded())
	}
	if _, err := workV2(s).CreateSessionTodos(context.Background(), app.NewSessionTodosV2{
		SessionID: "conv-quiet", Texts: []string{"finish the work"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	blocked := intOrchSessionAction(t, s, "%4", "archive", "archive-blocked", `{}`)
	if blocked.Code != http.StatusConflict || intOrchRefusal(blocked) != "close_blocked" || len(p.intOrchRecorded()) != 0 {
		t.Fatalf("blocked archive: %d %s, terminal=%q", blocked.Code, blocked.Body, p.intOrchRecorded())
	}
	current := intOrchSessionRow(t, s, p.item.ID).Closeability.Version
	if _, err := workV2(s).CreateSessionTodos(context.Background(), app.NewSessionTodosV2{
		SessionID: "conv-quiet", Texts: []string{"newly assigned work"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	changed := intOrchSessionAction(t, s, "%4", "archive", "archive-old-force",
		fmt.Sprintf(`{"force":true,"expected_closeability_version":%q}`, current))
	if changed.Code != http.StatusConflict || intOrchRefusal(changed) != "close_not_proven" || len(p.intOrchRecorded()) != 0 {
		t.Fatalf("new duty under an old forced decision: %d %s, terminal=%q", changed.Code, changed.Body, p.intOrchRecorded())
	}
}
