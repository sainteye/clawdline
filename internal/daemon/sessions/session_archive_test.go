package sessions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sessionstore"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

func archivedFixtureList(t *testing.T, s *restoreFixture) contract.ArchivedSessions {
	t.Helper()
	rec := s.call(httptest.NewRequest(http.MethodGet, archivedPath, nil), s.reader)
	var got contract.ArchivedSessions
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
	}
	return got
}

// The list is newest first and carries the persona only while this build
// has it.
func TestTheArchivedListIsNewestFirst(t *testing.T) {
	s := restoreServer(t, bootAfter)
	ctx := context.Background()
	for i, id := range []string{"older", "newest", "middle"} {
		at := map[string]int64{"older": 100, "newest": 300, "middle": 200}[id]
		row := ledger.ArchiveRow{ConversationID: id, Assistant: "claude", CWD: "/nowhere/p" + string(rune('a'+i)),
			Place: "place", Title: "t " + id, Persona: "wizard", ArchivedAt: time.Unix(at, 0)}
		if _, err := sessionstore.New(s.store.DB()).ArchiveSession(ctx, row, 500); err != nil {
			t.Fatal(err)
		}
	}
	list := archivedFixtureList(t, s)
	var order []string
	for _, r := range list.Sessions {
		order = append(order, r.ConversationID)
		if r.Persona != "" {
			t.Fatalf("a persona this build does not have was listed: %+v", r)
		}
	}
	if strings.Join(order, ",") != "newest,middle,older" || list.Sessions[0].ArchivedAt != 300 {
		t.Fatalf("list = %+v", list)
	}
}

// A restore goes through the shared resume path: a row whose directory is no
// longer a place is answered place_unavailable and stays; a name with no row
// is not_archived; a retry is the first answer; an oversized list is refused
// whole.
func TestRestoringArchivedAnswersEachRowThroughTheSharedPath(t *testing.T) {
	s := restoreServer(t, bootAfter)
	ctx := context.Background()
	row := ledger.ArchiveRow{ConversationID: "0f1e2d3c-0000-4000-8000-000000000001", Assistant: "claude",
		CWD: "/nowhere/gone", Place: "place-gone", ArchivedAt: time.Unix(100, 0)}
	if _, err := sessionstore.New(s.store.DB()).ArchiveSession(ctx, row, 500); err != nil {
		t.Fatal(err)
	}
	body := `{"conversations":["` + row.ConversationID + `","never"]}`
	first := s.call(restorePost(archivedRestorePath, "r1", body), s.sender)
	again := s.call(restorePost(archivedRestorePath, "r1", body), s.sender)
	var got contract.RestoreArchivedAnswer
	if err := json.Unmarshal(first.Body.Bytes(), &got); err != nil || first.Code != http.StatusOK {
		t.Fatalf("%d %v %s", first.Code, err, first.Body)
	}
	if len(got.Results) != 2 || got.Results[0].Code != contract.RestoreArchivedCodePlaceUnavailable ||
		got.Results[1].Code != contract.RestoreArchivedCodeNotArchived || got.Results[0].OK {
		t.Fatalf("results = %+v", got.Results)
	}
	if again.Body.String() != first.Body.String() {
		t.Fatalf("the retry was not the first answer: %s", again.Body)
	}
	if list := archivedFixtureList(t, s); len(list.Sessions) != 1 {
		t.Fatalf("a row that did not open was removed: %+v", list)
	}
	if rec := s.call(restorePost(archivedRestorePath, "", body), s.sender); rec.Code != http.StatusBadRequest {
		t.Fatalf("with no key: %d", rec.Code)
	}
	if rec := s.call(restorePost(archivedRestorePath, "r2", body), s.reader); rec.Code != http.StatusForbidden {
		t.Fatalf("a caller with read capability: %d", rec.Code)
	}
	names := make([]string, 21)
	for i := range names {
		names[i] = `"c` + string(rune('a'+i)) + `"`
	}
	big := `{"conversations":[` + strings.Join(names, ",") + `]}`
	if rec := s.call(restorePost(archivedRestorePath, "r3", big), s.sender); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "archive_batch_too_large") {
		t.Fatalf("21 names: %d %s", rec.Code, rec.Body)
	}
}

func TestForgetArchivedRemovesOnlyTheArchiveRow(t *testing.T) {
	s := restoreServer(t, bootAfter)
	row := ledger.ArchiveRow{ConversationID: "conv-quiet", Assistant: "claude", CWD: "/nowhere/quiet", ArchivedAt: time.Now()}
	if _, err := sessionstore.New(s.store.DB()).ArchiveSession(context.Background(), row, 500); err != nil {
		t.Fatal(err)
	}
	request := restorePost(archivedForgetPath, "forget-once", `{"conversation":"conv-quiet"}`)
	first := s.call(request, s.sender)
	if first.Code != http.StatusOK || len(archivedFixtureList(t, s).Sessions) != 0 {
		t.Fatalf("forget: %d %s; archive=%+v", first.Code, first.Body, archivedFixtureList(t, s))
	}
	again := s.call(restorePost(archivedForgetPath, "forget-once", `{"conversation":"conv-quiet"}`), s.sender)
	if again.Code != http.StatusOK || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("retry: %d %s", again.Code, again.Body)
	}
	if got := s.call(restorePost(archivedForgetPath, "viewer", `{"conversation":"conv-quiet"}`), s.reader); got.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d %s", got.Code, got.Body)
	}
	if got := s.call(restorePost(archivedForgetPath, "bad", `{}`), s.sender); got.Code != http.StatusBadRequest {
		t.Fatalf("missing conversation: %d %s", got.Code, got.Body)
	}
}
