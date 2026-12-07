package sessions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestKeyValidatesBeforeCallingTheSessionAndKeepsRemoteAcceptance(t *testing.T) {
	dir := t.TempDir()
	svc := New(Options{StateDir: dir})
	t.Cleanup(func() { _ = svc.Close() })
	var keys []string
	svc.BindRuntime(Runtime{
		Key: func(_ context.Context, id, key, _ string) (session.Session, error) {
			keys = append(keys, id+"/"+key)
			return session.Session{Backend: session.BackendClaudeRemote}, nil
		},
	})
	bad := httptest.NewRecorder()
	svc.Key(t.Context(), bad, "%4", []byte(`{"key":"1","expect":"invalid"}`))
	if bad.Code != http.StatusBadRequest || len(keys) != 0 {
		t.Fatalf("invalid fingerprint: %d %s, keys %q", bad.Code, bad.Body, keys)
	}
	ok := httptest.NewRecorder()
	svc.Key(t.Context(), ok, "%4", []byte(`{"key":"1"}`))
	var reply contract.ActionResult
	if err := json.Unmarshal(ok.Body.Bytes(), &reply); err != nil || ok.Code != http.StatusOK || !reply.OK || reply.Action != "accepted" {
		t.Fatalf("key reply: %d %s (%v)", ok.Code, ok.Body, err)
	}
	if len(keys) != 1 || keys[0] != "%4/1" {
		t.Fatalf("keys %q, want one call for %%4/1", keys)
	}
}
