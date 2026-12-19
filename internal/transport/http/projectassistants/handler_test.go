package projectassistants

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestParseRouteAndSafeBotID(t *testing.T) {
	if SafeBotID("") || SafeBotID("status") || SafeBotID("roster-events") || SafeBotID("..") || SafeBotID("a/b") || SafeBotID("a\nb") {
		t.Fatal("unsafe bot IDs must be rejected")
	}
	if !SafeBotID("default-lead") || !SafeBotID("bot_1") {
		t.Fatal("valid bot IDs should be accepted")
	}

	cases := []struct {
		method, path string
		want         Route
		wantErr      bool
	}{
		{http.MethodGet, "/v1/project-assistants", Route{Action: "list"}, false},
		{http.MethodPost, "/v1/project-assistants", Route{Action: "create"}, false},
		{http.MethodGet, "/v1/project-assistants/status", Route{Action: "status"}, false},
		{http.MethodGet, "/v1/project-assistants/b1", Route{Bot: "b1", Action: "get"}, false},
		{http.MethodPatch, "/v1/project-assistants/b1", Route{Bot: "b1", Action: "edit"}, false},
		{http.MethodGet, "/v1/project-assistants/b1/messages", Route{Bot: "b1", Action: "history"}, false},
		{http.MethodPost, "/v1/project-assistants/b1/messages", Route{Bot: "b1", Action: "send"}, false},
		{http.MethodGet, "/v1/project-assistants/b1/view", Route{Bot: "b1", Action: "view"}, false},
		{http.MethodGet, "/v1/project-assistants/b1/attachments/att1", Route{Bot: "b1", Action: "attachment", Offer: "att1"}, false},
		{http.MethodPost, "/v1/project-assistants/b1/permissions/p1/answer", Route{Bot: "b1", Action: "answer", Offer: "p1"}, false},
		{http.MethodPost, "/v1/project-assistants/b1/artifacts/art1/rename", Route{Bot: "b1", Action: "rename-artifact", Offer: "art1"}, false},
		{http.MethodPost, "/v1/project-assistants/b1/memory/dream-undo", Route{Bot: "b1", Action: "dream-undo"}, false},
		{http.MethodPost, "/v1/project-assistants/b1/rules/remove", Route{Bot: "b1", Action: "rule-remove"}, false},
		{http.MethodDelete, "/v1/project-assistants/b1", Route{}, true},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		got, err := ParseRoute(req, nil, nil, nil)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("%s %s: expected error, got %+v", tc.method, tc.path, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("%s %s: got (%+v, %v), want (%+v, nil)", tc.method, tc.path, got, err, tc.want)
		}
	}
}

func TestDecodeLimitAndWriteFailure(t *testing.T) {
	type sample struct {
		Name string `json:"name"`
	}

	// Valid strict object
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"alpha"}`))
	got, err := DecodeLimit[sample](rec, req, 1024)
	if err != nil || got.Name != "alpha" {
		t.Fatalf("expected valid decode, got (%+v, %v)", got, err)
	}

	// Duplicate keys rejected
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"a","name":"b"}`))
	if _, err := DecodeLimit[sample](rec, req, 1024); pa.Code(err) != pa.Invalid {
		t.Fatalf("duplicate JSON key must fail with Invalid, got %v", err)
	}

	// Body too large -> CapacityFull / BodyTooLargeField -> HTTP 413
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(bytes.Repeat([]byte("a"), 32)))
	_, err = DecodeLimit[sample](rec, req, 8)
	if pa.Code(err) != pa.CapacityFull {
		t.Fatalf("oversized body must return CapacityFull, got %v", err)
	}
	WriteFailure(rec, err, nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for body_too_large, got %d", rec.Code)
	}

	// Retry-After header preserved on capacity failure
	rec = httptest.NewRecorder()
	WriteFailure(rec, &pa.Failure{Code: pa.CapacityFull, Field: "rate", RetryAfterSeconds: 7}, nil)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "7" {
		t.Fatalf("expected 429 with Retry-After=7, got %d %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestEnvelopePublicationFenceAndBinaryOutputs(t *testing.T) {
	allowed := true
	env := NewEnvelope(EnvelopeOptions{
		MachineID: "m1",
		Status: func(context.Context) (pa.SourceStatus, error) {
			access := pa.Interactive
			if !allowed {
				access = pa.Hidden
			}
			return pa.SourceStatus{MachineID: "m1", State: pa.SourceOnline, Fresh: true, Readable: true, Access: access}, nil
		},
		Handle: func(w http.ResponseWriter, r *http.Request) (any, error) {
			switch r.URL.Path {
			case "/v1/project-assistants/b1/attachments/a1":
				return AttachmentBytes{MediaType: "image/png", Data: []byte("png")}, nil
			case "/v1/project-assistants/b1/view":
				return EncodedResponse{Body: []byte(`{"ok":true}`)}, nil
			default:
				return map[string]bool{"ok": true}, nil
			}
		},
	})

	// Standard JSON response passes publication fence
	rec := httptest.NewRecorder()
	env.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/project-assistants/b1", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200 no-store, got %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	var out map[string]bool
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out["ok"] {
		t.Fatalf("unexpected JSON body: %s (%v)", rec.Body.String(), err)
	}

	// Attachment bytes carry immutable cache header and nosniff
	rec = httptest.NewRecorder()
	env.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/project-assistants/b1/attachments/a1", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected attachment headers: %d %+v", rec.Code, rec.Header())
	}

	// Hidden source trips publication fence with 403 Disabled
	allowed = false
	rec = httptest.NewRecorder()
	env.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/project-assistants/b1/view", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when source hidden at publication fence, got %d", rec.Code)
	}
	var errResp contract.ProjectAssistantErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp.Error.Code != contract.ProjectAssistantErrorCode(pa.Disabled) {
		t.Fatalf("unexpected failure payload: %s (%v)", rec.Body.String(), err)
	}
}

func TestStatusRouteIncludesActiveTurnsCount(t *testing.T) {
	env := NewEnvelope(EnvelopeOptions{
		MachineID: "m1",
		Status: func(context.Context) (pa.SourceStatus, error) {
			return pa.SourceStatus{MachineID: "m1", State: pa.SourceOnline, Fresh: true, Readable: true, Access: pa.Interactive}, nil
		},
		WireSourceStatus: func(s pa.SourceStatus) (contract.ProjectAssistantSourceStatus, error) {
			return contract.ProjectAssistantSourceStatus{MachineID: s.MachineID, Access: contract.ProjectAssistantAccessInteractive, State: contract.ProjectAssistantSourceStateOnline}, nil
		},
		ActiveTurns: func(context.Context) (int, error) {
			return 2, nil
		},
		Handle: func(w http.ResponseWriter, r *http.Request) (any, error) {
			return map[string]bool{"ok": true}, nil
		},
	})
	rec := httptest.NewRecorder()
	env.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/project-assistants/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status route: %d %s", rec.Code, rec.Body.String())
	}
	var got contract.ProjectAssistantSourcesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode status: %v (%s)", err, rec.Body.String())
	}
	if got.ActiveTurns != 2 {
		t.Fatalf("active_turns = %d, want 2 (body=%s)", got.ActiveTurns, rec.Body.String())
	}
}
