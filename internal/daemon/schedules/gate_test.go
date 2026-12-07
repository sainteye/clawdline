package schedules

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/auth"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// gateFixture is the schedule routes behind the real gate, with every kind of
// caller's credential, and no store: the gate's verdict is what is measured.
type gateFixture struct {
	h                          http.Handler
	local, send, read, machine string
}

func newGateFixture(t *testing.T) *gateFixture {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "next")
	h, gate, err := httptransport.NewRouter(config.Config{Dir: dir, Port: 7757}, New(Options{StateDir: dir}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	f := &gateFixture{h: h}
	if f.local, err = gate.LocalToken(); err != nil {
		t.Fatal(err)
	}
	if _, f.send, err = gate.Authority().AddDevice("sender", auth.NewCaps(auth.Read, auth.Send), false); err != nil {
		t.Fatal(err)
	}
	if _, f.read, err = gate.Authority().AddDevice("reader", auth.NewCaps(auth.Read), false); err != nil {
		t.Fatal(err)
	}
	if f.machine, err = gate.MachineToken(); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestTheActorHeaderOnlyEverTakesAuthorityAway is why the gate may honour a
// header any caller can set. It closes the machine door and opens nothing: a
// caller holding only the orchestrator token loses every route behind it, and
// a caller holding an unpaired token gains nothing on the way. Admitted
// requests reach the route, which refuses an empty create for its missing key.
func TestTheActorHeaderOnlyEverTakesAuthorityAway(t *testing.T) {
	f := newGateFixture(t)
	for _, tc := range []struct {
		name     string
		headers  map[string]string
		admitted bool
	}{{
		name:     "the orchestrator token alone reaches an orchestrator route",
		headers:  map[string]string{machineHeader: f.machine, "Content-Type": "application/json"},
		admitted: true,
	}, {
		name: "and reaches nothing once it says it is a device",
		headers: map[string]string{machineHeader: f.machine,
			"X-Clawdline-Actor": "device", "Content-Type": "application/json"},
	}, {
		name: "an unpaired token is still refused with it",
		headers: map[string]string{"Authorization": "Bearer unpaired",
			machineHeader: f.machine, "X-Clawdline-Actor": "device", "Content-Type": "application/json"},
	}, {
		name: "a device that may send is let through, as it is without it",
		headers: map[string]string{"Authorization": "Bearer " + f.send,
			machineHeader: f.machine, "X-Clawdline-Actor": "device", "Content-Type": "application/json"},
		admitted: true,
	}} {
		rec := call{path: "/v1/orchestrator/schedules", body: `{}`, headers: tc.headers}.do(f.h)
		admitted := rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden
		if admitted != tc.admitted {
			t.Errorf("%s: %d %s, want admitted=%v", tc.name, rec.Code, rec.Body, tc.admitted)
		}
	}
}

// TestPairedDeviceCanBindAWebhook: both legacy device grants reach the binder.
func TestPairedDeviceCanBindAWebhook(t *testing.T) {
	f := newGateFixture(t)
	rec := call{path: "/v1/orchestrator/schedule-webhooks/bind", body: `{}`, headers: map[string]string{
		"Authorization": "Bearer " + f.read, "Content-Type": "application/json"}}.do(f.h)
	if rec.Code == http.StatusUnauthorized {
		t.Fatalf("a paired device was refused at the door: %d %s", rec.Code, rec.Body)
	}
	rec = call{path: "/v1/orchestrator/schedule-webhooks/bind", body: `{}`, headers: map[string]string{
		"Authorization": "Bearer " + f.send, "Content-Type": "application/json"}}.do(f.h)
	if rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
		t.Fatalf("a device that may send was refused: %d %s", rec.Code, rec.Body)
	}
}

// A route that exists, asked for a record that does not, is still 404: that
// is the answer a console must keep reading as "not found", never as "needs an
// update".
func TestAMissingRecordStaysNotFound(t *testing.T) {
	s := cloudStandIn(t)
	rec := call{method: http.MethodGet, path: "/v1/orchestrator/schedules/no-such-schedule",
		headers: map[string]string{machineHeader: s.machine}}.do(s.handler)
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "not_implemented") {
		t.Errorf("answered %d: %s", rec.Code, rec.Body)
	}
}
