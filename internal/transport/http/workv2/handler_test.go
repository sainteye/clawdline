package workv2

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/work"
)

var (
	sampleID      = DeterministicGateID("sample-item")
	sampleImageID = DeterministicGateID("sample-image")
)

func TestHandlerRoutesDispatchAndMethodRefusals(t *testing.T) {
	var called string
	h := New(Routes{
		List:           func(w http.ResponseWriter, r *http.Request) { called = "list" },
		Create:         func(w http.ResponseWriter, r *http.Request) { called = "create" },
		ReferenceImage: func(w http.ResponseWriter, r *http.Request, id string) { called = "ref-image:" + id },
		Item:           func(w http.ResponseWriter, r *http.Request, id string) { called = "item:" + id },
		Edit:           func(w http.ResponseWriter, r *http.Request, id string, person bool) { called = "edit:" + id },
		GateExport:     func(w http.ResponseWriter, r *http.Request, id string) { called = "gate-export:" + id },
		GatePurge:      func(w http.ResponseWriter, r *http.Request, id string) { called = "gate-purge:" + id },
		GateDecision:   func(w http.ResponseWriter, r *http.Request, id string, person bool) { called = "gate-decision:" + id },
		AddImage:       func(w http.ResponseWriter, r *http.Request, id string) { called = "add-image:" + id },
		DeleteImage: func(w http.ResponseWriter, r *http.Request, itemID, imgID string) {
			called = "del-image:" + itemID + ":" + imgID
		},
		Seen:              func(w http.ResponseWriter, r *http.Request, id string) { called = "seen:" + id },
		PersonaSuggestion: func(w http.ResponseWriter, r *http.Request, id string) { called = "persona:" + id },
		PersonAction: func(w http.ResponseWriter, r *http.Request, id, action string) {
			called = "action:" + id + ":" + action
		},
		SessionTodos: func(w http.ResponseWriter, r *http.Request, parts []string) {
			called = "todos:" + strings.Join(parts, "/")
		},
		HumanInterventions: func(w http.ResponseWriter, r *http.Request, parts []string) {
			called = "interventions:" + strings.Join(parts, "/")
		},
		Agent: func(w http.ResponseWriter, r *http.Request, parts []string) {
			called = "agent:" + strings.Join(parts, "/")
		},
		Proposals: func(w http.ResponseWriter, r *http.Request) { called = "proposals" },
		ResolveProposal: func(w http.ResponseWriter, r *http.Request, id, decision string) {
			called = "resolve:" + id + ":" + decision
		},
		Reset: func(w http.ResponseWriter, r *http.Request) { called = "reset" },
	})

	cases := []struct {
		method, path string
		wantStatus   int
		wantCalled   string
	}{
		{http.MethodGet, "/v1/work/v2/items", http.StatusOK, "list"},
		{http.MethodPost, "/v1/work/v2/items", http.StatusOK, "create"},
		{http.MethodDelete, "/v1/work/v2/items", http.StatusMethodNotAllowed, ""},
		{http.MethodGet, "/v1/work/v2/images/" + sampleImageID, http.StatusOK, "ref-image:" + sampleImageID},
		{http.MethodGet, "/v1/work/v2/items/" + sampleID, http.StatusOK, "item:" + sampleID},
		{http.MethodPatch, "/v1/work/v2/items/" + sampleID, http.StatusOK, "edit:" + sampleID},
		{http.MethodDelete, "/v1/work/v2/items/" + sampleID, http.StatusMethodNotAllowed, ""},
		{http.MethodPost, "/v1/work/v2/items/" + sampleID + "/gate-export", http.StatusOK, "gate-export:" + sampleID},
		{http.MethodPost, "/v1/work/v2/items/" + sampleID + "/gate-purge", http.StatusOK, "gate-purge:" + sampleID},
		{http.MethodPost, "/v1/work/v2/items/" + sampleID + "/gate-decision", http.StatusOK, "gate-decision:" + sampleID},
		{http.MethodPost, "/v1/work/v2/items/" + sampleID + "/images", http.StatusOK, "add-image:" + sampleID},
		{http.MethodPost, "/v1/work/v2/items/" + sampleID + "/seen", http.StatusOK, "seen:" + sampleID},
		{http.MethodPost, "/v1/work/v2/items/" + sampleID + "/persona-suggestion", http.StatusOK, "persona:" + sampleID},
		{http.MethodPost, "/v1/work/v2/items/" + sampleID + "/archive", http.StatusOK, "action:" + sampleID + ":archive"},
		{http.MethodDelete, "/v1/work/v2/items/" + sampleID + "/images/" + sampleImageID, http.StatusOK, "del-image:" + sampleID + ":" + sampleImageID},
		{http.MethodGet, "/v1/work/v2/session-todos/s1", http.StatusOK, "todos:s1"},
		{http.MethodGet, "/v1/work/v2/human-interventions/s1", http.StatusOK, "interventions:s1"},
		{http.MethodPost, "/v1/work/v2/agent/items", http.StatusOK, "agent:items"},
		{http.MethodGet, "/v1/work/v2/proposals", http.StatusOK, "proposals"},
		{http.MethodPost, "/v1/work/v2/proposals/p1/accept", http.StatusOK, "resolve:p1:accept"},
		{http.MethodPost, "/v1/work/v2/reset", http.StatusOK, "reset"},
		{http.MethodGet, "/v1/work/v2/items/not-a-uuid", http.StatusNotImplemented, ""},
	}
	for _, tc := range cases {
		called = ""
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != tc.wantStatus {
			t.Fatalf("%s %s: status=%d want %d", tc.method, tc.path, rec.Code, tc.wantStatus)
		}
		if called != tc.wantCalled {
			t.Fatalf("%s %s: called=%q want %q", tc.method, tc.path, called, tc.wantCalled)
		}
	}

	// Nil route handlers must answer 501 not_implemented instead of panicking.
	empty := New(Routes{})
	rec := httptest.NewRecorder()
	empty.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/work/v2/items", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("nil List handler: status=%d want 501", rec.Code)
	}
}

func TestReadBodyAtMostAndWriteError(t *testing.T) {
	h := New(Routes{
		FixedRefusalKey: func(detail string) string { return "key:" + detail },
	})

	type payload struct {
		Title           string `json:"title"`
		ExpectedVersion *int64 `json:"expected_version,omitempty"`
	}

	// Valid body
	var out payload
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/work/v2/items", strings.NewReader(`{"title":"ok","expected_version":2}`))
	if _, ok := h.ReadBodyAtMost(rec, req, &out, 1024, "too large"); !ok || out.Title != "ok" {
		t.Fatalf("expected valid decode, got ok=%v out=%+v", ok, out)
	}

	// Unknown field names the rejected field
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/work/v2/items", strings.NewReader(`{"title":"ok","bogus":1}`))
	if _, ok := h.ReadBodyAtMost(rec, req, &payload{}, 1024, "too large"); ok || rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "bogus") {
		t.Fatalf("expected 400 naming bogus field, got code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Negative expected_version refused
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/work/v2/items", strings.NewReader(`{"title":"ok","expected_version":-1}`))
	if _, ok := h.ReadBodyAtMost(rec, req, &payload{}, 1024, "too large"); ok || rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative expected_version, got code=%d", rec.Code)
	}

	// Oversized body returns 413
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/work/v2/items", bytes.NewReader(bytes.Repeat([]byte("a"), 32)))
	if _, ok := h.ReadBodyAtMost(rec, req, &payload{}, 8, "too large"); ok || rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized body, got code=%d", rec.Code)
	}

	// WriteError with Fields vs generic error
	rec = httptest.NewRecorder()
	h.WriteError(rec, &app.WorkError{Status: http.StatusConflict, Code: "conflict", Message: "changed", Fields: []string{"title"}})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"fields":["title"]`) {
		t.Fatalf("unexpected fielded error response: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.WriteError(rec, errors.New("db locked"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for generic store error, got %d", rec.Code)
	}

	// Wire helpers
	if id := DeterministicGateID("seed-1"); !IsWorkID(id) {
		t.Fatalf("DeterministicGateID must satisfy IsWorkID: %q", id)
	}
	via := ClaimedViaWire(&work.CreatedViaV2{Run: "r1", Session: "s1", At: 42, Assigned: true, Persona: "dev"})
	if via.SessionID != "s1" || !via.Assigned || via.Persona != "dev" {
		t.Fatalf("unexpected ClaimedViaWire: %+v", via)
	}
	var ans map[string]any
	if err := json.Unmarshal(EncodeAnswer(ItemWire{ID: sampleID}), &ans); err != nil || ans["ok"] != true {
		t.Fatalf("unexpected EncodeAnswer: %v %+v", err, ans)
	}
}
