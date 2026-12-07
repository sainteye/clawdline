package http

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/antigravitysession"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A finished Gemini or Grok worker whose private process has stopped is
// still the exact conversation its Host lists. Every one of them used to read
// session_identity_unbound and terminal_viewer_unknown, so neither the
// automatic close nor a Bot's message_work(close: true) could ever close it.
func TestADormantOwnedConversationIsAClosableIdentity(t *testing.T) {
	s := capacityServer(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "antigravity-acp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antigravity-acp", "settings.json"), []byte(`{"useG1Credits":false,"auth":{"type":"oauth-personal"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLW_HTTP_PEER", "yes")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	opts := antigravitysession.Options{Assistant: session.AssistantAntigravity, Executable: exe, AccountDir: dir, StateDir: state, Args: []string{"-test.run=^TestOwnedHTTPPeer$"}}
	first, err := antigravitysession.New(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := first.Open(context.Background(), ports.OpenRequest{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Shutdown(); err != nil {
		t.Fatal(err)
	}
	// A daemon restart restores the conversation from history without its
	// process, which is how the stuck workers were listed.
	h, err := antigravitysession.New(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := h.Shutdown(); err != nil {
			t.Error(err)
		}
	}()
	s.setOwnedFixtureHost(session.AssistantAntigravity, h)
	host := mountAntigravityFixture(s).Terminal().(interface {
		ports.TerminalHost
		SessionAttached(context.Context, session.Session) (bool, bool)
	})
	s.terminals = []ports.TerminalHost{host}
	s.inventory = app.Inventory{Terminals: s.terminals}
	var dormant session.Session
	inv := s.inventory.Read(context.Background())
	for _, r := range inv.Sessions {
		if r.ID == opened.ID {
			dormant = r
		}
	}
	if dormant.ID == "" || dormant.PID != 0 || dormant.ConversationID == "" {
		t.Fatalf("stopped owned row = %+v, want a listed conversation without a process", dormant)
	}

	c := s.sessionRow(rowInput{item: dormant, live: liveOf(dormant), inv: inv, now: time.Now()}).SessionRow.Closeability
	for _, r := range c.Reasons {
		if r.Code == "session_identity_unbound" {
			t.Fatalf("dormant owned conversation reads unbound: %+v", c.Reasons)
		}
	}
	if !executionPinned(dormant) {
		t.Fatal("a dormant owned conversation cannot pin a close")
	}

	if attached, known := host.SessionAttached(context.Background(), dormant); attached || !known {
		t.Fatalf("SessionAttached = %v %v, want a known absence of terminal clients", attached, known)
	}
	if code := s.workAutoCloseViewer(context.Background(), dormant); code != "" {
		t.Fatalf("viewer = %q, want no viewer", code)
	}
	s.viewWorkSession(dormant.ID, time.Now())
	if code := s.workAutoCloseViewer(context.Background(), dormant); code != "console_viewer_present_or_unknown" {
		t.Fatalf("viewer with an open transcript = %q", code)
	}

	// The Host's identity is what proves it: another conversation under the
	// same ID, or an owned row without one, stays unknown.
	stranger := dormant
	stranger.ConversationID = "someone-else"
	if attached, known := host.SessionAttached(context.Background(), stranger); attached || known {
		t.Fatalf("a conversation the Host does not list = %v %v", attached, known)
	}
	unnamed := dormant
	unnamed.ConversationID = ""
	if executionPinned(unnamed) {
		t.Fatal("an owned row without a conversation pinned a close")
	}
	c = s.sessionRow(rowInput{item: unnamed, live: liveOf(unnamed), inv: inv, now: time.Now()}).SessionRow.Closeability
	unbound := false
	for _, r := range c.Reasons {
		unbound = unbound || r.Code == "session_identity_unbound"
	}
	if !unbound {
		t.Fatalf("an owned row without a conversation is bound: %+v", c.Reasons)
	}
}
