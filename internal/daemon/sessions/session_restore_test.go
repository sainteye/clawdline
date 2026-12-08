package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// restoreServer is a Server over its own store, whose previous boot had two
// conversations open, and which is now in boot "boot-after".
func restoreServer(t *testing.T, boot func(context.Context) (string, error)) *restoreFixture {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	then := time.Now().Add(-time.Hour)
	rows := []ledger.RestoreRow{
		{ConversationID: "conv-a", Assistant: "claude", CWD: "/nowhere/a", Place: "place-a", Title: "first", Backend: "tmux"},
		{ConversationID: "conv-b", Assistant: "codex", CWD: "/nowhere/b", Place: "place-b", Backend: "iterm"},
	}
	if _, err := sessionstore.New(st.DB()).RecordBoot(context.Background(), ledger.BootReading{Boot: "boot-before", Rows: rows, At: then,
		KeepBoots: 2, KeepRows: 200}); err != nil {
		t.Fatal(err)
	}
	return newRestoreFixture(t, dir, st, boot)
}

func bootAfter(context.Context) (string, error) { return "boot-after", nil }

type restoreFixture struct {
	store   *store.Store
	handler http.Handler
	reader  string
	sender  string
}

func newRestoreFixture(t *testing.T, dir string, st *store.Store, boot daemonports.BootIDFunc) *restoreFixture {
	t.Helper()
	cfg := config.Config{Dir: dir}
	s := New(Options{StateDir: dir})
	h, gate := newSessionRouter(t, cfg, s, Runtime{
		Store:        st,
		Boot:         boot,
		FreshReading: func(context.Context) session.Inventory { return session.Inventory{Complete: true} },
		TryOpening:   func(context.Context) (func(), bool) { return func() {}, true },
		PrepareStarter: func(session.Inventory) func(string) app.Starter {
			return func(string) app.Starter {
				return app.Starter{Places: func(context.Context) []projects.Place { return nil }}
			}
		},
	})
	_, reader, err := gate.Authority().AddDeviceWithPermission("viewer", true)
	if err != nil {
		t.Fatal(err)
	}
	_, sender, err := gate.Authority().AddDevice("phone", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	return &restoreFixture{store: st, handler: h, reader: reader, sender: sender}
}

func (s *restoreFixture) call(req *http.Request, token string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, withBearer(req, token))
	return rec
}

func restorePost(path, key, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	return req
}

func TestRestorableIsReadByAnyPairedDevice(t *testing.T) {
	s := restoreServer(t, bootAfter)
	rec := s.call(httptest.NewRequest(http.MethodGet, restorablePath, nil), s.reader)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got contract.RestorableSessions
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Available || got.PreviousBootLastSeen == 0 || len(got.Sessions) != 2 {
		t.Fatalf("answer = %+v", got)
	}
	a := got.Sessions[0]
	if a.ConversationID != "conv-a" || a.Title != "first" || a.PlaceLabel != "a" || a.Place != "place-a" || a.LastSeen == 0 {
		t.Fatalf("first row = %+v (want conv-a first by id at an equal last_seen)", a)
	}
	if strings.Contains(rec.Body.String(), `"reason"`) {
		t.Fatalf("an available answer carried a reason: %s", rec.Body)
	}
}

func TestRestorableWithoutABootIdSaysSoAndOffersNothing(t *testing.T) {
	s := restoreServer(t, func(context.Context) (string, error) { return "", errors.New("unsupported") })
	rec := s.call(httptest.NewRequest(http.MethodGet, restorablePath, nil), s.reader)
	var got contract.RestorableSessions
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
	}
	if got.Available || got.Reason != contract.RestorableReasonBootUnknown || len(got.Sessions) != 0 {
		t.Fatalf("answer = %+v", got)
	}
}

func TestRestoreAndDismissNeedASenderAndAKey(t *testing.T) {
	s := restoreServer(t, bootAfter)
	for _, path := range []string{restorePath, dismissPath} {
		if rec := s.call(restorePost(path, "k", `{"conversations":[]}`), s.reader); rec.Code != http.StatusForbidden {
			t.Errorf("%s by a caller with read capability: %d %s", path, rec.Code, rec.Body)
		}
		if rec := s.call(restorePost(path, "", `{"conversations":[]}`), s.sender); rec.Code != http.StatusBadRequest ||
			!strings.Contains(rec.Body.String(), "Idempotency-Key") {
			t.Errorf("%s with no key: %d %s", path, rec.Code, rec.Body)
		}
		if rec := s.call(httptest.NewRequest(http.MethodGet, path, nil), s.sender); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s: %d", path, rec.Code)
		}
	}
	if rec := s.call(restorePost(restorePath, "k-bad", `{"conversation":["x"]}`), s.sender); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown field: %d %s", rec.Code, rec.Body)
	} else {
		var refusal map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil ||
			refusal["error"] != "bad_request" || refusal["detail"] != "unknown field conversation" {
			t.Fatalf("unknown field refusal changed: %v %s", err, rec.Body)
		}
		if _, hasKey := refusal["detail_key"]; hasKey {
			t.Fatalf("client-supplied field gained a fixed-copy key: %s", rec.Body)
		}
	}
}

func TestRestoreAnswersEachRowAndARetryIsTheFirstAnswer(t *testing.T) {
	s := restoreServer(t, bootAfter)
	rec := s.call(restorePost(restorePath, "k1", `{"conversations":["never-open"]}`), s.sender)
	var got contract.RestoreSessionsAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
	}
	if len(got.Results) != 1 || got.Results[0].OK || got.Results[0].Code != contract.RestoreCodeNotRestorable {
		t.Fatalf("results = %+v", got.Results)
	}
	// The same key for a different list is a different request.
	if rec := s.call(restorePost(restorePath, "k1", `{"conversations":["conv-a"]}`), s.sender); rec.Code != http.StatusConflict {
		t.Fatalf("a reused key for another body: %d %s", rec.Code, rec.Body)
	}
	names := make([]string, 21)
	for i := range names {
		names[i] = `"c` + string(rune('a'+i)) + `"`
	}
	many := `{"conversations":[` + strings.Join(names, ",") + `]}`
	if rec := s.call(restorePost(restorePath, "k-many", many), s.sender); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "restore_batch_too_large") {
		t.Fatalf("21 conversations: %d %s", rec.Code, rec.Body)
	}
}

func TestDismissAllIsReplayedUnderItsKey(t *testing.T) {
	s := restoreServer(t, bootAfter)
	dismiss := func(key, body string) contract.DismissRestorableAnswer {
		t.Helper()
		rec := s.call(restorePost(dismissPath, key, body), s.sender)
		var got contract.DismissRestorableAnswer
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
		}
		return got
	}
	if got := dismiss("d1", `{}`); got.Dismissed != 2 || !got.OK {
		t.Fatalf("dismiss all = %+v", got)
	}
	if got := dismiss("d1", `{}`); got.Dismissed != 2 {
		t.Fatalf("the retry was carried out again instead of answered: %+v", got)
	}
	if got := dismiss("d2", `{"conversations":["conv-a"]}`); got.Dismissed != 0 {
		t.Fatalf("a dismissed row was dismissed again: %+v", got)
	}
	rec := s.call(httptest.NewRequest(http.MethodGet, restorablePath, nil), s.reader)
	if !strings.Contains(rec.Body.String(), `"sessions":[]`) {
		t.Fatalf("dismissed rows are still offered: %s", rec.Body)
	}
}

// A restored session comes back as the persona it was recorded with while
// this build has it or, for a custom Squad role, while the machine still has
// it installed; otherwise as nobody.
func TestARestoredPersonaIsOneThisBuildHas(t *testing.T) {
	installed := func(id string) bool { return id == "team.reviewer" }
	for in, want := range map[string]string{"architect": "architect", "": "", "retired-persona": "",
		"team.reviewer": "team.reviewer", "team.removed": "", "clawdline.architect": ""} {
		if got := restorablePersona(in, installed); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}
