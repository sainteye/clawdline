package daemon

import ()

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/devices"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// bodyMux is the patterns the body bound tells apart, each answering how much
// of the body it was handed.

func intOrchPost(h http.Handler, path, machine string, body []byte, chunked bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7757"+path, bytes.NewReader(body))
	req.Header.Set("X-Clawdline-Orchestrator", machine)
	req.Header.Set("Content-Type", "application/json")
	if chunked {
		// No length: the body says how long it is only by ending.
		req.ContentLength = -1
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// limits N27: the broker's routes read a body with no bound at all. Past the
// route's bound a body is refused whole with 413 before the route runs,
// whether it declared its length or not; at the bound it reaches the route
// whole.
func TestABodyPastItsRouteBoundIsRefusedBeforeTheRoute(t *testing.T) {
	s := intOrchServer(t)
	_, machine := intOrchTokens(t, s)
	h := s.Handler()
	for _, c := range []struct {
		path  string
		limit int64
	}{
		{"/v1/orchestrator/messages", httptransport.CommandBodyLimit},
		{"/v1/orchestrator/tasks/x/progress", httptransport.CommandBodyLimit},
		{"/v1/auth/pair", capacity.AuthBodyBytes},
	} {
		for _, chunked := range []bool{false, true} {
			rec := intOrchPost(h, c.path, machine, make([]byte, c.limit+1), chunked)
			if rec.Code != http.StatusRequestEntityTooLarge || intOrchRefusal(rec) != "body_too_large" {
				t.Errorf("%s, %d bytes, chunked=%v: %d %s", c.path, c.limit+1, chunked, rec.Code, rec.Body.String())
			}
			rec = intOrchPost(h, c.path, machine, make([]byte, c.limit), chunked)
			if rec.Code == http.StatusRequestEntityTooLarge || intOrchRefusal(rec) == "body_too_large" {
				t.Errorf("%s, %d bytes, chunked=%v: %d %s", c.path, c.limit, chunked, rec.Code, rec.Body.String())
			}
		}
	}
	// A route with a larger bound of its own is not cut to the default.
	if rec := intOrchPost(h, "/v1/voice", machine, make([]byte, httptransport.CommandBodyLimit+1), false); rec.Code == http.StatusRequestEntityTooLarge {
		t.Errorf("voice at %d bytes: %d %s", httptransport.CommandBodyLimit+1, rec.Code, rec.Body.String())
	}
	// Unowned routes reach the fallback even with a body larger than the command bound.
	if rec := intOrchPost(h, "/v1/not-ours", machine, make([]byte, httptransport.CommandBodyLimit+1), true); rec.Code == http.StatusRequestEntityTooLarge {
		t.Errorf("the fallback: %d %s", rec.Code, rec.Body.String())
	}
}

// The audit is two records (D25). A scheduler's run goes to the store's
// journal and never into the security audit; a subscription goes to the
// security audit and not the journal; an event nobody classified stays in the
// security audit, where nothing is deleted.
func TestTheAuditIsSplitByEvent(t *testing.T) {
	s := intOrchServer(t)
	_ = s.Handler()
	ctx := context.Background()
	auditLines := func() string {
		data, err := os.ReadFile(filepath.Join(s.cfg.Dir, devices.AuditFile))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(data)
	}
	events := func() int {
		n, _, err := s.store.Counts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := events()
	Audit(s, "orchestrator.schedule.run", map[string]string{"schedule": "s1", "how": "timer"})
	if events() != before+1 || strings.Contains(auditLines(), "orchestrator.schedule.run") {
		t.Fatalf("a scheduler run: %d journal events, audit %q", events()-before, auditLines())
	}
	Audit(s, "push.subscribe", map[string]string{"id": "p1", "device": "d1"})
	if events() != before+1 || !strings.Contains(auditLines(), `"push.subscribe"`) {
		t.Fatalf("a subscription: %d journal events, audit %q", events()-before, auditLines())
	}
	Audit(s, "something.nobody.named", map[string]string{})
	if events() != before+1 || !strings.Contains(auditLines(), "something.nobody.named") {
		t.Fatalf("an unclassified event: %d journal events, audit %q", events()-before, auditLines())
	}
}

// A device list at its limit answers a typed refusal a page can act on, not
// "the device store could not be written".
func TestAFullDeviceListIsATypedRefusal(t *testing.T) {
	s := intOrchServer(t)
	gate := daemonports.GateForConfig(s.cfg)
	limit := int(httptransport.CapacityLimit(capacity.DevicesList))
	for i := 1; i < limit; i++ {
		if _, _, err := gate.Authority().AddDevice("fixture", auth.NewCaps(auth.Read), false); err != nil {
			t.Fatalf("adding device %d: %v", i, err)
		}
	}
	if _, _, err := gate.Authority().AddDevice("one too many", auth.NewCaps(auth.Read), false); !errors.Is(err, httptransport.ErrDeviceListFull) {
		t.Fatalf("device past the limit: %v", err)
	}
	notices, unwatch := gate.Authority().Watch()
	defer unwatch()
	h := s.Handler()
	start := intOrchServe(h, intOrchRequest(http.MethodPost, "/v1/auth/pair", `{"name":"one too many"}`, "", "", ""))
	var pairing contract.PairStarted
	if err := json.Unmarshal(start.Body.Bytes(), &pairing); err != nil || start.Code != http.StatusOK {
		t.Fatalf("pairing start HTTP %d: %s (%v)", start.Code, start.Body, err)
	}
	select {
	case notice := <-notices:
		if notice.ID != pairing.PairingID {
			t.Fatalf("pairing notice ID = %q, want %q", notice.ID, pairing.PairingID)
		}
		body, _ := json.Marshal(map[string]string{"pairing_id": notice.ID, "code": notice.Code})
		rec := intOrchServe(h, intOrchRequest(http.MethodPost, "/v1/auth/pair/confirm", string(body), "", "", ""))
		if rec.Code != http.StatusInsufficientStorage || intOrchRefusal(rec) != "device_list_full" {
			t.Fatalf("pairing at capacity HTTP %d: %s", rec.Code, rec.Body)
		}
	default:
		t.Fatal("pairing did not notify its local watcher")
	}
	if n := len(gate.Authority().Devices()); n != limit-1 {
		t.Fatalf("%d paired devices after the refusal, want %d", n, limit-1)
	}
}
