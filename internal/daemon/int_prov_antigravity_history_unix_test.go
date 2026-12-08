//go:build darwin || linux

package daemon

import ()

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestGeminiHistoryAndResumeUseExistingProjectRoutesAfterRestart(t *testing.T) {
	s := intProvNew(t, config.Config{})

	host := intProvMountAntigravityFixture(s).Terminal()
	intProvConfigureInventory(s, app.Inventory{Terminals: []ports.TerminalHost{host}})

	httptransport.SetCloudLine(s.cfg.Dir, intProvCloudLine{machine: "mac_a"})
	t.Cleanup(func() { httptransport.SetCloudLine(s.cfg.Dir, nil) })
	profile := t.TempDir()
	if err := os.MkdirAll(filepath.Join(profile, "antigravity-acp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "antigravity-acp", "settings.json"), []byte(`{"auth":{"type":"oauth-personal"},"useG1Credits":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLW_HTTP_PEER", "yes")
	cfg, _ := json.Marshal(map[string]any{"executable": exe, "accountDir": profile, "args": []string{"-test.run=^TestOwnedHTTPPeer$"}})
	if err := os.WriteFile(filepath.Join(s.cfg.Dir, "antigravity-acp-pilot.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(t.TempDir(), "places.json")
	paths, _ := json.Marshal([]string{profile})
	if err := os.WriteFile(fixture, paths, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(projects.FixtureEnv, fixture)
	places := listProjectPlaces(s, nil, 40)
	if len(places) != 1 {
		t.Fatal("isolated project missing")
	}
	stop, err := intProvStartAntigravityFixture(s, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if stop != nil {
			stop()
		}
	})
	rec := httptest.NewRecorder()
	intProvPlaceRequest(t, s, rec, httptest.NewRequest(http.MethodPost, "/v1/places/fixture/start/antigravity", nil), places[0].ID, "start/antigravity", "", "")
	var started contract.PlaceStarted
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &started) != nil || !started.OK {
		t.Fatalf("start=%d %s", rec.Code, rec.Body.String())
	}
	initial := s.Inventory().Read(context.Background())
	items := initial.Assistants()
	lives := make([]ownrecords.Live, len(items))
	for i, item := range items {
		lives[i] = daemonports.SessionLive(item)
	}
	generation := observeExecutions(s, context.Background(), initial, items, lives)[started.ID]
	if generation == "" {
		t.Fatal("new owned conversation has no paired-device target")
	}
	ctx := app.WithOperationCheck(context.Background(), func() error { return s.AdmitExecutionTarget(context.Background(), "mac_a", started.ID, generation) })
	if _, err := actions(s).Send(ctx, started.ID, "persist this synthetic turn"); err != nil {
		t.Fatal(err)
	}
	var original session.Session
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		inv := s.Inventory().Read(context.Background())
		if len(inv.Sessions) == 1 && inv.Sessions[0].State == session.StateIdle {
			original = inv.Sessions[0]
			if page := intProvTranscriptPage(t, s, started.ID, 20); len(page.Entries) == 2 {
				break
			}
		}
		time.Sleep(time.Millisecond)
	}
	if original.ID == "" {
		t.Fatal("turn did not finish")
	}
	stop()
	stop, err = intProvStartAntigravityFixture(s, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	inv := s.Inventory().Read(context.Background())
	if len(inv.Sessions) != 1 || inv.Sessions[0].ID != started.ID || inv.Sessions[0].ConversationID != original.ConversationID {
		t.Fatalf("restored inventory=%+v", inv)
	}
	pairedRead := httptest.NewRecorder()
	intProvServe(t, s, pairedRead, intProvPinned(http.MethodGet, "/v1/transcript?session="+started.ID, generation))
	if pairedRead.Code != 200 {
		t.Fatalf("paired-device history before native resume=%d %s", pairedRead.Code, pairedRead.Body.String())
	}
	page := intProvTranscriptPage(t, s, started.ID, 1)
	if len(page.Entries) != 1 || page.Entries[0].Role != "assistant" || page.NextBefore <= 0 {
		t.Fatalf("newest=%+v", page)
	}
	older := intProvTranscriptPageBefore(t, s, started.ID, 1, page.NextBefore, page.Signature)
	if len(older.Entries) != 1 || older.Entries[0].Text != "persist this synthetic turn" || older.Entries[0].ID == "" || older.Entries[0].ID == page.Entries[0].ID {
		t.Fatalf("older=%+v", older)
	}
	stale := intProvTranscriptPageBefore(t, s, started.ID, 1, page.NextBefore, "acp2:other-generation:1")
	if !strings.Contains(stale.Note, "transcript_cursor_stale") {
		t.Fatalf("stale cursor not exposed=%+v", stale)
	}
	past := httptest.NewRecorder()
	intProvPlaceRequest(t, s, past, httptest.NewRequest(http.MethodGet, "/v1/places/fixture/sessions/antigravity", nil), places[0].ID, "sessions/antigravity", "", "")
	var history contract.PastSessionList
	if past.Code != 200 || json.Unmarshal(past.Body.Bytes(), &history) != nil || len(history.Sessions) != 1 || history.Sessions[0].ID != original.ConversationID {
		t.Fatalf("history=%d %s", past.Code, past.Body.String())
	}
	if history.NextCursor != "native:" {
		t.Fatal("older native history has no entry point")
	}
	nativePast := httptest.NewRecorder()
	intProvPlaceRequest(t, s, nativePast, httptest.NewRequest(http.MethodGet, "/v1/places/fixture/sessions/antigravity?cursor=native:", nil), places[0].ID, "sessions/antigravity", "", "")
	var nativeHistory contract.PastSessionList
	if nativePast.Code != 200 || json.Unmarshal(nativePast.Body.Bytes(), &nativeHistory) != nil || len(nativeHistory.Sessions) != 2 || nativeHistory.NextCursor != "native:older-native" {
		t.Fatalf("native history=%d %s", nativePast.Code, nativePast.Body.String())
	}
	res := httptest.NewRecorder()
	intProvPlaceRequest(t, s, res, httptest.NewRequest(http.MethodPost, "/v1/places/fixture/resume/antigravity/native", nil), places[0].ID, "resume/antigravity", original.ConversationID, "")
	var resumed contract.PlaceResumed
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &resumed) != nil || !resumed.OK || resumed.ID != started.ID || resumed.Session != original.ConversationID {
		t.Fatalf("resume=%d %s", res.Code, res.Body.String())
	}
	if _, err := actions(s).Send(ctx, started.ID, "continue this same conversation"); err != nil {
		t.Fatal(err)
	}
	stop()
	stop, err = intProvStartAntigravityFixture(s, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// A restart during that turn wakes the conversation once with the
	// continuation; let it settle before the next open, which shares the
	// host's single opening slot.
	intProvWaitGeminiSettled(t, s, started.ID)
	importedResponse := httptest.NewRecorder()
	intProvPlaceRequest(t, s, importedResponse, httptest.NewRequest(http.MethodPost, "/v1/places/fixture/resume/antigravity/previous", nil), places[0].ID, "resume/antigravity", "synthetic-old-native", "")
	var imported contract.PlaceResumed
	if importedResponse.Code != 200 || json.Unmarshal(importedResponse.Body.Bytes(), &imported) != nil || !imported.OK || imported.ID == started.ID {
		t.Fatalf("native import=%d %s", importedResponse.Code, importedResponse.Body.String())
	}
	for _, row := range s.Inventory().Read(context.Background()).Sessions {
		if row.ID == imported.ID {
			page := intProvTranscriptPage(t, s, row.ID, 20)
			if len(page.Entries) != 2 || page.Entries[0].Text != "previous synthetic input" || page.Entries[1].Text != "previous synthetic reply" {
				t.Fatalf("imported history=%+v", page)
			}
			return
		}
	}
	t.Fatal("imported native conversation did not enter the normal inventory")
}

// waitGeminiSettled waits until no Gemini turn is running for id: either the
// restart found the previous turn finished, or the continuation it sent has
// been answered.
func intProvWaitGeminiSettled(t *testing.T, s *Server, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h := ownedHost(s, session.AssistantAntigravity)
		settled := h != nil && !h.Continuing()
		for _, row := range s.Inventory().Read(context.Background()).Sessions {
			if row.ID == id && row.State == session.StateWorking {
				settled = false
			}
		}
		if settled {
			time.Sleep(20 * time.Millisecond)
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the Gemini conversation was still working after the restart")
}
