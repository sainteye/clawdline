package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/logs"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/subagents"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func capacityServer(t *testing.T) *Server {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "next")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// What `clawdline serve` builds that the register measures: the log moved
	// into the directory and the inventory's caches.
	w, err := logs.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close(); daemonLogs.Delete(dir) })
	SetDaemonLog(dir, w)
	srv := &Server{cfg: config.Config{Dir: dir}, store: st, agents: subagents.New(t.TempDir()),
		desktopCapabilities: testDesktopCapabilities,
		doctor:              testDoctorPort(dir),
		treeBytes:           testTreeBytes,
		codegraphFactory:    testCodeGraphFactory(dir),
		opsDocsFactory:      testOpsDocsFactory(),
		projectAssistants:   projectAssistantServer{acpPort: testBotACPAdapter{}},
		inventory:           app.Inventory{Identity: transcript.NewHost()},
		screenBus:           newScreenBus(),
		pictures:            pictures{store: artifacts.NewStore(dir), drops: artifacts.NewDrops(dir)}}
	stop, err := srv.StartAntigravityLaunchStore(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	srv.broker = newBroker(srv)
	if err := srv.broker.EnableTaskResources(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.CloseTaskResources() })
	if _, err := srv.broker.Resources.Measure(context.Background()); err != nil {
		t.Fatal(err)
	}
	return srv
}

// The register guard's other half (limits §4.1): every registered row has a
// measurement wired. Daemon-owned usage is readable on a fresh directory;
// native-host receipt and call-local browser occupancy stay explicitly unknown
// until the owning surface can report them.
func RunEveryRegisteredRowIsMeasured(t *testing.T, mount MountBrowser) {
	s := capacityServer(t)
	mount(s, s.cfg)
	measures := s.capacityMeasures()
	browserReadBounds := map[string]bool{
		"console.quota_read_wait_milliseconds":        true,
		"console.schedule_read_wait_milliseconds":     true,
		"console.schedule_retry_first_milliseconds":   true,
		"console.schedule_retry_ceiling_milliseconds": true,
		"console.reads_out_per_target":                true,
		"console.held_read_lost_milliseconds":         true,
		"console.local_bot_read_timeout":              true,
		"console.local_fleet_stream_frames":           true,
		"console.local_fleet_stream_lease":            true,
		"console.fleet_retry_first_milliseconds":      true,
		"console.fleet_retry_ceiling_milliseconds":    true,
	}
	registered := capacity.Register()
	expected := len(registered)
	for _, e := range registered {
		m := measures[e.Name]
		// Cloud module rows are checked through the assembled daemon.
		if m == nil && capacity.AreaOf(e.Name) == "cloud" {
			expected--
			continue
		}
		if m == nil {
			t.Errorf("%s is registered and nothing measures it", e.Name)
			continue
		}
		r := m()
		if browserReadBounds[e.Name] || e.Name == "bots.archive_bytes" || e.Name == capacity.BrowserCloseReceipts || e.Name == capacity.BrowserCloseReceiptBytes || e.Name == capacity.BotsRosterClientRows || e.Name == capacity.BotsGroupPreviewAvatars || e.Name == capacity.BotsDispatchedStripRows ||
			strings.HasPrefix(e.Name, "console.view_plugin_") || strings.HasPrefix(e.Name, "console.transcript_quiet_") || e.Name == "console.transcript_slow_milliseconds" ||
			e.Name == "console.copilot_session_report_batch" || e.Name == "console.copilot_session_report_refs" || e.Name == "console.copilot_session_report_sessions" {
			if r.Known || r.Err == "" {
				t.Errorf("%s must explain its unavailable external-surface measurement: %+v", e.Name, r)
			}
			continue
		}
		if !r.Known {
			t.Errorf("%s could not be read on a fresh directory: %s", e.Name, r.Err)
		}
		if e.Name == capacity.StoreDB && (r.Used == 0 || !r.HasDiskFree) {
			t.Errorf("store.db on an open store: %+v", r)
		}
	}
	if len(measures) != expected {
		t.Errorf("%d measures for %d rows", len(measures), expected)
	}
}

func TestWorkGateCapacityReadsPersistedCardinality(t *testing.T) {
	s := capacityServer(t)
	at := time.Unix(1_790_600_000, 0)
	items := []work.ItemV2{
		{ID: "10000000-0000-4000-8000-000000000001", ProjectID: "p", ProjectPath: "/p", Kind: work.KindFeature,
			Title: "one", Description: "one", Phase: work.PhaseVerifying, DeploymentPolicy: work.DeployAgentDecides,
			CreatedBy: "local", CreatedAt: at, UpdatedAt: at, Cycle: 1, Version: 1},
		{ID: "10000000-0000-4000-8000-000000000002", ProjectID: "p", ProjectPath: "/p", Kind: work.KindFeature,
			Title: "two", Description: "two", Phase: work.PhaseVerifying, DeploymentPolicy: work.DeployAgentDecides,
			CreatedBy: "local", CreatedAt: at, UpdatedAt: at, Cycle: 1, Version: 1},
	}
	if err := s.store.WriteWorkV2(context.Background(), func(tx *store.WorkV2Tx) error {
		for _, item := range items {
			if err := tx.CreateItem(item, "local", `{}`); err != nil {
				return err
			}
		}
		for n, item := range []work.ItemV2{items[0], items[0], items[1]} {
			roundID := "20000000-0000-4000-8000-00000000000" + string(rune('1'+n))
			attemptID := "30000000-0000-4000-8000-00000000000" + string(rune('1'+n))
			round := contract.WorkGateRound{ID: roundID, ItemID: item.ID, Cycle: 1,
				Acceptance:     contract.WorkGateAcceptance{Criteria: "prove it", Version: 1, Digest: strings.Repeat("a", 64)},
				Candidate:      contract.WorkGateCandidateReceipt{Commit: strings.Repeat("b", 40), Tree: strings.Repeat("c", 40)},
				CheckerPersona: "reality-checker", State: contract.WorkGateRoundStateComplete,
				Attempts: []contract.WorkGateAttempt{{ID: attemptID, RoundID: roundID, Attempt: 0,
					State: contract.WorkGateAttemptStateSucceeded, CreatedAt: at.Unix(), UpdatedAt: at.Unix()}},
				CreatedAt: at.Unix() + int64(n), UpdatedAt: at.Unix() + int64(n)}
			if err := tx.CreateWorkGateRound(round, strings.Repeat("d", 40)); err != nil {
				return err
			}
			if n == 0 {
				if err := tx.AddWorkGateAttempt(roundID, "30000000-0000-4000-8000-000000000099", "task-2", attemptID,
					contract.WorkGateAttemptStateSucceeded, at); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	measures := s.capacityMeasures()
	wants := map[string]int64{
		capacity.WorkGateRoundDetailsPerItem:  2,
		capacity.WorkGateRoundDetailsPerStore: 3,
		capacity.WorkGateTasksPerRound:        2,
	}
	for name, want := range wants {
		reading := measures[name]()
		if !reading.Known || reading.Used != want || strings.Contains(reading.Note, "not wired") {
			t.Errorf("%s reading = %+v; want used=%d and a live producer", name, reading, want)
		}
	}
}

func TestWorkGateTransientLimitsSayTheyRetainNoBuffer(t *testing.T) {
	measures := capacityServer(t).capacityMeasures()
	for _, name := range []string{
		capacity.WorkGateClaimsPerRound,
		capacity.WorkGateEvidenceStringsPerClaim,
		capacity.WorkGateEvidenceStringBytes,
		capacity.WorkGateResultBytes,
		capacity.WorkGateEvidenceArtifactsPerTask,
		capacity.WorkGateEvidenceArtifactBytes,
		capacity.WorkGateEvidenceTotalBytesPerTask,
		capacity.WorkGateRecentRoundsPerItemRead,
		capacity.WorkGateDueRowsPerPass,
		capacity.WorkGateRetryBackoffSeconds,
		capacity.WorkGateOwnerOfflineGraceSeconds,
	} {
		reading := measures[name]()
		if !reading.Known || reading.Used != 0 || !strings.Contains(reading.Note, "no retained buffer") ||
			strings.Contains(reading.Note, "not wired") {
			t.Errorf("%s reading = %+v", name, reading)
		}
	}
}

// fakeBeat installs a beat over rows the test chooses, measured by readings the
// test chooses, and runs one pass of it.
func fakeBeat(t *testing.T, s *Server, rows map[string]capacity.Reading, limits map[string]int64) *capacityBeat {
	t.Helper()
	var resolved []capacity.Resolved
	measures := map[string]func() capacity.Reading{}
	for _, e := range capacity.Register() {
		r, ok := rows[e.Name]
		if !ok {
			r = capacity.Reading{Known: true}
		}
		limit := e.Limit
		if l, ok := limits[e.Name]; ok {
			limit = l
		}
		resolved = append(resolved, capacity.Resolved{Entry: e, Limit: limit, Overridden: limit != e.Limit})
		measures[e.Name] = func() capacity.Reading { return r }
	}
	b := &capacityBeat{resolved: resolved, tracker: capacity.NewTracker(),
		measure: func() map[string]func() capacity.Reading { return measures },
		record:  s.store.Append, since: time.Now(), started: time.Now(), tick: time.Minute}
	capacityByServer.Store(s, b)
	t.Cleanup(func() { capacityByServer.Delete(s) })
	b.pass(context.Background())
	return b
}

func healthOf(t *testing.T, s *Server) contract.Health {
	t.Helper()
	rec := httptest.NewRecorder()
	s.health(rec, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
	var h contract.Health
	if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.Body.String(), "store.db") || strings.Contains(rec.Body.String(), "board.receipts") {
		t.Fatalf("the open route named a row: %s", rec.Body)
	}
	return h
}

func entry(t *testing.T, d contract.CapacityDiagnostics, name string) contract.CapacityEntry {
	t.Helper()
	for _, e := range d.Entries {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("no %s in %+v", name, d.Entries)
	return contract.CapacityEntry{}
}

func TestClosedDocumentLimitDoesNotKeepMachineHealthRed(t *testing.T) {
	s := capacityServer(t)
	ctx := context.Background()
	at := time.Unix(1_790_600_000, 0)
	item := work.ItemV2{ID: "10000000-0000-4000-8000-000000000081", ProjectID: "p", ProjectPath: "/p",
		Kind: work.KindEpic, Title: "Historical evidence", Description: "Keep the documents",
		Phase: work.PhaseImplementing, DeploymentPolicy: work.DeployAgentDecides,
		CreatedBy: "local", CreatedAt: at, UpdatedAt: at, Cycle: 1, Version: 1}
	if err := s.store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		if err := tx.CreateItem(item, "local", `{}`); err != nil {
			return err
		}
		for n := 0; n < store.WorkV2DocumentLimit; n++ {
			d := work.DocumentV2{ID: fmt.Sprintf("20000000-0000-4000-8000-%012d", n+1),
				WorkID: item.ID, Role: "other", Title: fmt.Sprintf("Evidence %d", n+1),
				Body: "Retained evidence", Position: int64(n + 1), Version: 1, CreatedAt: at, UpdatedAt: at}
			if err := tx.AddDocument(d); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		return tx.AddDocument(work.DocumentV2{ID: "20000000-0000-4000-8000-000000000099", WorkID: item.ID,
			Role: "other", Title: "One too many", Body: "must be refused", Position: 33,
			Version: 1, CreatedAt: at, UpdatedAt: at})
	}); !errors.Is(err, store.ErrWorkV2DocsFull) {
		t.Fatalf("new document at the limit = %v", err)
	}
	if err := s.store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		return tx.AddDocument(work.DocumentV2{ID: "20000000-0000-4000-8000-000000000100", WorkID: item.ID,
			Role: work.DocumentCompletionReport, Title: "Completion", Body: "retained separately", Position: 33,
			Version: 1, CreatedAt: at, UpdatedAt: at})
	}); err != nil {
		t.Fatalf("completion report at the ordinary document limit: %v", err)
	}
	measure := s.capacityMeasures()[capacity.WorkDocumentsPerItem]
	active := measure()
	if active.Used != store.WorkV2DocumentLimit || !strings.Contains(active.Note, item.ID) {
		t.Fatalf("active document reading = %+v", active)
	}
	fakeBeat(t, s, map[string]capacity.Reading{capacity.WorkDocumentsPerItem: active}, nil)
	if h := healthOf(t, s); h.OK || h.Reason != contract.HealthReasonCapacityExhausted {
		t.Fatalf("active item at limit did not alarm: %+v", h)
	}

	closed := item
	closed.Phase, closed.ClosedAt, closed.UpdatedAt, closed.Version = work.PhaseDone, at.Add(time.Second), at.Add(time.Second), 2
	if err := s.store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		return tx.PutItem(item, closed, "item.phase_changed", "local", `{}`)
	}); err != nil {
		t.Fatal(err)
	}
	reading := measure()
	if reading.Used != 0 || !strings.Contains(reading.Note, "Closed items retained") || !strings.Contains(reading.Note, item.ID) {
		t.Fatalf("closed document reading = %+v", reading)
	}
	fakeBeat(t, s, map[string]capacity.Reading{capacity.WorkDocumentsPerItem: reading}, nil)
	if h := healthOf(t, s); !h.OK {
		t.Fatalf("closed item kept machine health red: %+v", h)
	}
	if e := entry(t, func() contract.CapacityDiagnostics { d, _ := s.capacityDiagnostics(); return d }(), capacity.WorkDocumentsPerItem); !strings.Contains(e.Note, item.ID) {
		t.Fatalf("diagnostics lost the closed item: %+v", e)
	}
}

// Full is not one behaviour. Evidence that is full turns the open health route
// red; a full idempotency ledger and a full request queue are seen in
// diagnostics and heard as notices, and health stays ok; a security audit at
// its segment size rotates and is not an alarm unless it cannot be written.
func TestOnlyExhaustedEvidenceTurnsHealthRed(t *testing.T) {
	cases := []struct {
		name    string
		rows    map[string]capacity.Reading
		limits  map[string]int64
		ok      bool
		reason  contract.HealthReason
		full    string
		evicted int64
	}{
		{name: "nothing full", ok: true},
		{
			name:   "store.db full",
			rows:   map[string]capacity.Reading{capacity.StoreDB: {Known: true, Used: 300 << 10}},
			limits: map[string]int64{capacity.StoreDB: 200 << 10},
			ok:     false, reason: contract.HealthReasonCapacityExhausted, full: capacity.StoreDB,
		},
		{
			name:   "board.receipts full and evicting",
			rows:   map[string]capacity.Reading{capacity.BoardReceipts: {Known: true, Used: 4, Counters: capacity.Counters{Evicted: 3}, DurableCounters: true}},
			limits: map[string]int64{capacity.BoardReceipts: 4},
			ok:     true, full: capacity.BoardReceipts, evicted: 3,
		},
		{
			name:   "cloud.relay_queue full",
			rows:   map[string]capacity.Reading{capacity.CloudRelayQueue: {Known: true, Used: 8, Counters: capacity.Counters{Dropped: 2}}},
			limits: map[string]int64{capacity.CloudRelayQueue: 8},
			ok:     true, full: capacity.CloudRelayQueue,
		},
		{
			name:   "audit.security at its segment size",
			rows:   map[string]capacity.Reading{capacity.AuditSecurity: {Known: true, Used: 5000}},
			limits: map[string]int64{capacity.AuditSecurity: 4096},
			ok:     true, full: capacity.AuditSecurity,
		},
		{
			name: "audit.security cannot be written",
			rows: map[string]capacity.Reading{capacity.AuditSecurity: {Known: true, Used: 10, Failing: true,
				Note: "the last audit line was not written: disk full"}},
			ok: false, reason: contract.HealthReasonCapacityExhausted,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := capacityServer(t)
			fakeBeat(t, s, c.rows, c.limits)
			h := healthOf(t, s)
			if h.OK != c.ok || h.Reason != c.reason {
				t.Fatalf("health %+v, want ok=%v reason=%q", h, c.ok, c.reason)
			}
			d, ok := s.capacityDiagnostics()
			if ok != c.ok {
				t.Fatalf("diagnostics says ok=%v, health %v", ok, h.OK)
			}
			if c.full != "" {
				e := entry(t, d, c.full)
				if e.State != contract.CapacityStateFull || e.Used == nil || *e.Used < e.Limit {
					t.Fatalf("%s: %+v", c.full, e)
				}
				if e.Exhausted == c.ok {
					t.Fatalf("%s exhausted=%v with health ok=%v", c.full, e.Exhausted, c.ok)
				}
				if e.Evicted != c.evicted {
					t.Fatalf("%s evicted %d", c.full, e.Evicted)
				}
				if e.Notices != 1 {
					t.Fatalf("%s: %d notices on becoming full", c.full, e.Notices)
				}
			}
		})
	}
}

// Every row on the wire answers the four questions, and a row that could not
// be read says null, not zero.
func TestTheWireCarriesTheFourCellsAndUnknownIsNull(t *testing.T) {
	s := capacityServer(t)
	fakeBeat(t, s, map[string]capacity.Reading{capacity.StoreDB: capacity.Unmeasured("stat: permission denied")}, nil)
	d, _ := s.capacityDiagnostics()
	if len(d.Entries) != len(capacity.Register()) || !d.Beat.Running || d.Beat.Passes != 1 || d.Beat.At == 0 {
		t.Fatalf("%+v", d)
	}
	body, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	for _, e := range wire.Entries {
		for _, cell := range []string{"limit", "unit", "at_limit", "told", "evicted_by", "state", "used", "ratio"} {
			if _, ok := e[cell]; !ok {
				t.Errorf("%v has no %s", e["name"], cell)
			}
		}
		if told, _ := e["told"].([]any); len(told) == 0 {
			t.Errorf("%v tells nobody", e["name"])
		}
		if e["name"] == capacity.StoreDB {
			if e["used"] != nil || e["ratio"] != nil || e["state"] != "unknown" || e["error"] == "" {
				t.Errorf("an unreadable store.db on the wire: %v", e)
			}
		} else if e["used"] == nil {
			t.Errorf("%v: a known reading without used", e["name"])
		}
	}
}

// The beat is watched the way the broker's is: no finished pass in three
// ticks is ok:false on the open route, and before the beat was started every
// row is unknown rather than zero.
func TestAStoppedCapacityBeatTurnsHealthRed(t *testing.T) {
	s := capacityServer(t)
	b := fakeBeat(t, s, nil, nil)
	if h := healthOf(t, s); !h.OK {
		t.Fatalf("a beat that just passed: %+v", h)
	}
	b.mu.Lock()
	b.at = time.Now().Add(-3*b.tick - time.Second)
	b.mu.Unlock()
	if h := healthOf(t, s); h.OK || h.Reason != contract.HealthReasonCapacityBeatStalled {
		t.Fatalf("a beat quiet for three ticks: %+v", h)
	}

	idle := capacityServer(t)
	d, ok := idle.capacityDiagnostics()
	if !ok || d.Beat.Running || len(d.Entries) != len(capacity.Register()) {
		t.Fatalf("a daemon that never started the beat: %+v", d)
	}
	for _, e := range d.Entries {
		if e.State != contract.CapacityStateUnknown || e.Used != nil || e.Error == "" {
			t.Fatalf("before any pass: %+v", e)
		}
	}
	if h := healthOf(t, idle); !h.OK {
		t.Fatalf("a beat never started is absent, not stalled: %+v", h)
	}
}

// What a pass saw is in the store: the transition, the notice and the batch
// of evictions, one event each.
func TestAPassRecordsItsEvents(t *testing.T) {
	s := capacityServer(t)
	before, _, err := s.store.Counts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b := fakeBeat(t, s, map[string]capacity.Reading{capacity.StoreDB: {Known: true, Used: 10}}, map[string]int64{capacity.StoreDB: 10})
	after, _, _ := s.store.Counts(context.Background())
	// store.db first seen full: one state event and one notice.
	if after-before != 2 {
		t.Fatalf("%d events for a row first seen full", after-before)
	}
	b.pass(context.Background())
	again, _, _ := s.store.Counts(context.Background())
	if again != after {
		t.Fatalf("a pass that saw nothing new wrote %d events", again-after)
	}
}

func TestSessionPresentationOccupancyIsUnknownWithoutBrowserEvidence(t *testing.T) {
	s := capacityServer(t)
	measures := s.capacityMeasures()
	tracker := capacity.NewTracker()
	checked := 0
	for _, entry := range capacity.Register() {
		if entry.Name != "console.copilot_session_report_batch" && entry.Name != "console.copilot_session_report_refs" && entry.Name != "console.copilot_session_report_sessions" &&
			entry.Name != "console.transcript_quiet_failures" && entry.Name != "console.transcript_quiet_milliseconds" && entry.Name != "console.transcript_slow_milliseconds" {
			continue
		}
		reading := measures[entry.Name]()
		status, _ := tracker.Observe(capacity.Resolved{Entry: entry, Limit: entry.Limit}, reading, time.Now())
		if status.State != capacity.Unknown || status.Reading.Known || status.Reading.Err == "" {
			t.Fatalf("%s invented a browser reading: %+v", entry.Name, status)
		}
		if status.Exhausted {
			t.Fatalf("%s treated missing browser evidence as exhaustion", entry.Name)
		}
		checked++
	}
	if checked != 6 {
		t.Fatalf("checked %d presentation bounds", checked)
	}
}
