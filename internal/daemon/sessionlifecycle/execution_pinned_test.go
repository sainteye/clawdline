package sessionlifecycle

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type executionFixture struct {
	*Service
	row     session.Session
	reading *app.InventoryReading
	asked   atomic.Int32
}

func pinnedFixture(t *testing.T) (*executionFixture, string) {
	t.Helper()
	st, _ := fixtureStore(t)
	f := &executionFixture{Service: New(), row: session.Session{
		ID: "%19", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		PID: os.Getpid(), State: session.StateIdle,
	}}
	if ownrecords.ProcessStart(f.row.PID).IsZero() {
		t.Skip("kernel process-start evidence unavailable")
	}
	f.reading = app.NewInventoryReading(func(context.Context) session.Inventory {
		f.asked.Add(1)
		return session.Inventory{Sessions: []session.Session{f.row}, Complete: true, Provenance: "tmux", Sources: map[string]bool{"tmux": true}}
	}, 0)
	f.BindRuntime(httptransport.SessionLifecycleRuntime{
		Store: st, FreshReading: f.reading.Fresh, RecentReading: f.reading.ScannedWithin,
		MachineID: func() string { return "machine-fixture" }, LiveOf: testLive,
	})
	initial := session.Inventory{Sessions: []session.Session{f.row}, Complete: true, Provenance: "tmux", Sources: map[string]bool{"tmux": true}}
	gen := f.ObserveExecutions(t.Context(), initial, initial.Sessions, []ownrecords.Live{testLive(f.row)})[f.row.ID]
	if gen == "" {
		t.Fatal("no generation from a verified process")
	}
	return f, gen
}

func pinned(method, path, generation string) *http.Request {
	r := localRequest(method, path, "")
	r.Header.Set("X-Clawdline-Target-Machine", "machine-fixture")
	r.Header.Set("X-Clawdline-Execution-Generation", generation)
	return r
}

func TestPinnedSessionAdmissionRequiresFreshProcessAndMatchingMachine(t *testing.T) {
	f, gen := pinnedFixture(t)
	if err := f.AdmitExecutionTarget(t.Context(), "machine-fixture", f.row.ID, gen); err != nil {
		t.Fatal(err)
	}
	if err := f.AdmitExecutionTarget(t.Context(), "different-machine", f.row.ID, gen); err == nil || err.Error() != "execution_machine_mismatch" {
		t.Fatalf("different machine: %v", err)
	}
	f.row.PID = 0
	if err := f.AdmitExecutionTarget(t.Context(), "machine-fixture", f.row.ID, gen); err == nil || err.Error() != "execution_source_unknown" {
		t.Fatalf("unverified source: %v", err)
	}
	r := pinned(http.MethodGet, "/v1/sessions/%2519/info", gen)
	w := httptest.NewRecorder()
	if f.AdmitPinnedSessionRequest(w, r) || w.Code != http.StatusServiceUnavailable || codeOf(t, w) != "execution_source_unknown" {
		t.Fatalf("unverified read: %d %s", w.Code, w.Body)
	}
}

func TestAPinnedReadReusesARecentScan(t *testing.T) {
	f, gen := pinnedFixture(t)
	f.reading.Fresh(t.Context())
	w := httptest.NewRecorder()
	if !f.AdmitPinnedTarget(w, pinned(http.MethodGet, "/v1/transcript?session=%2519", gen), f.row.ID) {
		t.Fatalf("recent pin: %d %s", w.Code, w.Body)
	}
	if reads := f.asked.Load(); reads != 1 {
		t.Fatalf("recent admission asked for %d scans", reads)
	}
}

func TestTwoPinChecksInOneReadAreOneScan(t *testing.T) {
	f, gen := pinnedFixture(t)
	r := pinned(http.MethodGet, "/v1/transcript?session=%2519", gen)
	w := httptest.NewRecorder()
	for range 2 {
		if !f.AdmitPinnedTarget(w, r, f.row.ID) {
			t.Fatalf("pin: %d %s", w.Code, w.Body)
		}
		// Clear the shared reading between checks. Only this request's
		// admission can now prevent a second scan.
		f.runtime.RecentReading = nil
	}
	if reads := f.asked.Load(); reads != 1 {
		t.Fatalf("one request asked for %d scans", reads)
	}
}

func TestAPinnedWriteAsksForOneFreshScanAndSharesItWithTheAction(t *testing.T) {
	f, gen := pinnedFixture(t)
	f.reading.Fresh(t.Context())
	r := pinned(http.MethodPost, "/v1/sessions/%2519/send", gen)
	w := httptest.NewRecorder()
	if !f.AdmitPinnedSessionRequest(w, r) {
		t.Fatalf("write pin: %d %s", w.Code, w.Body)
	}
	if _, err := (app.Actions{Reading: f.reading}).Find(r.Context(), f.row.ID); err != nil {
		t.Fatal(err)
	}
	if reads := f.asked.Load(); reads != 2 {
		t.Fatalf("held scan and write scanned %d times", reads)
	}
}

func TestARecentScanStillRefusesAChangedGeneration(t *testing.T) {
	f, _ := pinnedFixture(t)
	f.reading.Fresh(t.Context())
	for _, tc := range []struct {
		id, code string
		status   int
	}{
		{"%19", "execution_generation_changed", http.StatusConflict},
		{"%20", "execution_target_missing", http.StatusNotFound},
	} {
		w := httptest.NewRecorder()
		r := pinned(http.MethodGet, "/v1/transcript", "old-generation")
		if f.AdmitPinnedTarget(w, r, tc.id) || w.Code != tc.status || codeOf(t, w) != tc.code {
			t.Fatalf("%s: %d %s", tc.id, w.Code, w.Body)
		}
	}
}

func TestUnchangedExecutionScanUsesTheMemo(t *testing.T) {
	f, gen := pinnedFixture(t)
	inv := session.Inventory{Sessions: []session.Session{f.row}, Complete: true, Provenance: "tmux", Sources: map[string]bool{"tmux": true}}
	lives := []ownrecords.Live{testLive(f.row)}
	out := f.ObserveExecutions(t.Context(), inv, inv.Sessions, lives)
	if out[f.row.ID] != gen {
		t.Fatalf("same scan changed generation: %v", out)
	}
	out[f.row.ID] = "changed-by-caller"
	held, skipped := f.ExecutionMemoReading()
	if held != 1 || skipped != 1 {
		t.Fatalf("memo held %d, answered %d", held, skipped)
	}
	if next := f.ObserveExecutions(t.Context(), inv, inv.Sessions, lives); next[f.row.ID] != gen {
		t.Fatalf("caller's map mutated the stored generation: %v", next)
	}
}
