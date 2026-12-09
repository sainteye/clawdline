package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/logs"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/antigravity"
	"github.com/sainteye/clawdline/internal/daemon/observability"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// The register guard's other half (limits §4.1): every registered row has a
// measurement wired. Daemon-owned usage is readable on a fresh directory;
// native-host receipt and call-local browser occupancy stay explicitly unknown
// until the owning surface can report them.
func TestEveryRegisteredRowIsMeasured(t *testing.T) {
	s := intOrchCapacityServer(t)
	measures := intOrchCapacity(s).Measures()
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
	s := intOrchCapacityServer(t)
	at := time.Unix(1_790_600_000, 0)
	items := []work.ItemV2{
		{ID: "10000000-0000-4000-8000-000000000001", ProjectID: "p", ProjectPath: "/p", Kind: work.KindFeature,
			Title: "one", Description: "one", Phase: work.PhaseVerifying, DeploymentPolicy: work.DeployAgentDecides,
			CreatedBy: "local", CreatedAt: at, UpdatedAt: at, Cycle: 1, Version: 1},
		{ID: "10000000-0000-4000-8000-000000000002", ProjectID: "p", ProjectPath: "/p", Kind: work.KindFeature,
			Title: "two", Description: "two", Phase: work.PhaseVerifying, DeploymentPolicy: work.DeployAgentDecides,
			CreatedBy: "local", CreatedAt: at, UpdatedAt: at, Cycle: 1, Version: 1},
	}
	if err := s.store.Work.Items.WriteWorkV2(context.Background(), func(tx *store.WorkV2Tx) error {
		for _, item := range items {
			if err := tx.Items().CreateItem(item, "local", `{}`); err != nil {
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
			if err := tx.Gates().CreateWorkGateRound(round, strings.Repeat("d", 40)); err != nil {
				return err
			}
			if n == 0 {
				if err := tx.Gates().AddWorkGateAttempt(roundID, "30000000-0000-4000-8000-000000000099", "task-2", attemptID,
					contract.WorkGateAttemptStateSucceeded, at); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	measures := intOrchCapacity(s).Measures()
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
	measures := intOrchCapacity(intOrchCapacityServer(t)).Measures()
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

func intOrchStartCapacityFixture(t *testing.T, s *Server) {
	t.Helper()
	s.ext.orchestrator.LowDiskSources = nil
	s.StartCapacity(t.Context())
}

func intOrchWaitForCapacity(t *testing.T, s *Server, ready func(contract.CapacityDiagnostics) bool) contract.CapacityDiagnostics {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		d, _ := intOrchCapacity(s).CapacityDiagnostics()
		if d.Beat.Passes > 0 && ready(d) {
			return d
		}
	}
	t.Fatal("capacity did not publish the expected reading")
	return contract.CapacityDiagnostics{}
}

func intOrchHealthOf(t *testing.T, s *Server) contract.Health {
	t.Helper()
	rec := intOrchServe(s.Handler(), intOrchRequest(http.MethodGet, "/v1/health", "", "", "", ""))
	var h contract.Health
	if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.Body.String(), "store.db") || strings.Contains(rec.Body.String(), "board.receipts") {
		t.Fatalf("the open route named a row: %s", rec.Body)
	}
	return h
}

func intOrchCapacityEntry(t *testing.T, d contract.CapacityDiagnostics, name string) contract.CapacityEntry {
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
	s := intOrchCapacityServer(t)
	ctx := context.Background()
	at := time.Unix(1_790_600_000, 0)
	item := work.ItemV2{ID: "10000000-0000-4000-8000-000000000081", ProjectID: "p", ProjectPath: "/p",
		Kind: work.KindEpic, Title: "Historical evidence", Description: "Keep the documents",
		Phase: work.PhaseImplementing, DeploymentPolicy: work.DeployAgentDecides,
		CreatedBy: "local", CreatedAt: at, UpdatedAt: at, Cycle: 1, Version: 1}
	if err := s.store.Work.Items.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		if err := tx.Items().CreateItem(item, "local", `{}`); err != nil {
			return err
		}
		for n := 0; n < store.WorkV2DocumentLimit; n++ {
			d := work.DocumentV2{ID: fmt.Sprintf("20000000-0000-4000-8000-%012d", n+1),
				WorkID: item.ID, Role: "other", Title: fmt.Sprintf("Evidence %d", n+1),
				Body: "Retained evidence", Position: int64(n + 1), Version: 1, CreatedAt: at, UpdatedAt: at}
			if err := tx.Documents().AddDocument(d); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Work.Items.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		return tx.Documents().AddDocument(work.DocumentV2{ID: "20000000-0000-4000-8000-000000000099", WorkID: item.ID,
			Role: "other", Title: "One too many", Body: "must be refused", Position: 33,
			Version: 1, CreatedAt: at, UpdatedAt: at})
	}); !errors.Is(err, ledger.ErrWorkV2DocsFull) {
		t.Fatalf("new document at the limit = %v", err)
	}
	if err := s.store.Work.Items.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		return tx.Documents().AddDocument(work.DocumentV2{ID: "20000000-0000-4000-8000-000000000100", WorkID: item.ID,
			Role: work.DocumentCompletionReport, Title: "Completion", Body: "retained separately", Position: 33,
			Version: 1, CreatedAt: at, UpdatedAt: at})
	}); err != nil {
		t.Fatalf("completion report at the ordinary document limit: %v", err)
	}
	measure := intOrchCapacity(s).Measures()[capacity.WorkDocumentsPerItem]
	active := measure()
	if active.Used != store.WorkV2DocumentLimit || !strings.Contains(active.Note, item.ID) {
		t.Fatalf("active document reading = %+v", active)
	}
	t.Setenv("CLAWDLINE_NEXT_TICK", "10ms")
	intOrchStartCapacityFixture(t, s)
	measured := intOrchWaitForCapacity(t, s, func(d contract.CapacityDiagnostics) bool {
		row := intOrchCapacityEntry(t, d, capacity.WorkDocumentsPerItem)
		return row.Used != nil && *row.Used == active.Used
	})
	if h := intOrchHealthOf(t, s); h.OK || h.Reason != contract.HealthReasonCapacityExhausted {
		t.Fatalf("active item at limit did not alarm: %+v", h)
	}

	closed := item
	closed.Phase, closed.ClosedAt, closed.UpdatedAt, closed.Version = work.PhaseDone, at.Add(time.Second), at.Add(time.Second), 2
	if err := s.store.Work.Items.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		return tx.Items().PutItem(item, closed, "item.phase_changed", "local", `{}`)
	}); err != nil {
		t.Fatal(err)
	}
	reading := measure()
	if reading.Used != 0 || !strings.Contains(reading.Note, "Closed items retained") || !strings.Contains(reading.Note, item.ID) {
		t.Fatalf("closed document reading = %+v", reading)
	}
	intOrchWaitForCapacity(t, s, func(d contract.CapacityDiagnostics) bool {
		row := intOrchCapacityEntry(t, d, capacity.WorkDocumentsPerItem)
		return d.Beat.Passes > measured.Beat.Passes && row.Used != nil && *row.Used == reading.Used
	})
	if h := intOrchHealthOf(t, s); !h.OK {
		t.Fatalf("closed item kept machine health red: %+v", h)
	}
	if e := intOrchCapacityEntry(t, func() contract.CapacityDiagnostics { d, _ := intOrchCapacity(s).CapacityDiagnostics(); return d }(), capacity.WorkDocumentsPerItem); !strings.Contains(e.Note, item.ID) {
		t.Fatalf("diagnostics lost the closed item: %+v", e)
	}
}

func TestSessionPresentationOccupancyIsUnknownWithoutBrowserEvidence(t *testing.T) {
	s := intOrchCapacityServer(t)
	measures := intOrchCapacity(s).Measures()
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

// Each capacity_measures_<area>.go measures only rows its register area
// declares, so a measure cannot drift away from the bound it reads, and no
// row is measured by two files, where the merge would keep only one.
func TestEveryMeasureIsInItsBoundsArea(t *testing.T) {
	s := intOrchCapacityServer(t)
	rt := intOrchCapacity(s)
	registered := map[string]bool{}
	for _, e := range capacity.Register() {
		registered[e.Name] = true
	}
	measuredIn := map[string]string{}
	for _, area := range capacity.Areas() {
		for name := range rt.MeasuresFor(area) {
			if !registered[name] {
				t.Errorf("capacity_measures_%s.go measures %s, which is not a registered row", area, name)
			}
			if got := capacity.AreaOf(name); got != area {
				t.Errorf("%s is measured in capacity_measures_%s.go; its bound is in area %q", name, area, got)
			}
			if other, dup := measuredIn[name]; dup {
				t.Errorf("%s is measured in both %s and %s", name, other, area)
			}
			measuredIn[name] = area
		}
	}
}

func TestFreshContinuationCapacityHasRequestOwnedReadings(t *testing.T) {
	s := intOrchCapacityServer(t)
	measures := intOrchCapacity(s).Measures()
	for _, name := range []string{capacity.BotsContinuationMessages, capacity.BotsContinuationQuoteBytes} {
		measure, ok := measures[name]
		if !ok {
			t.Fatal("registered continuation bound is absent from HTTP diagnostics", name)
		}
		r := measure()
		if !r.Known || r.Used != 0 || r.Note == "" || r.Err != "" {
			t.Fatal("request-owned excerpt invented retained occupancy", name, r)
		}
	}
}

func TestAntigravityConsentCapacityReading(t *testing.T) {
	s := intOrchCapacityServer(t)
	measure := intOrchCapacity(s).MeasuresFor("store")[capacity.StoreAntigravityProjectConsents]
	if r := measure(); !r.Known || r.Used != 0 {
		t.Fatal(r)
	}
	cmd := usagestore.AntigravityConsentCommand{ProjectRoot: filepath.Join(t.TempDir(), "project"), Action: usagestore.AntigravityConsentDisable, Actor: "person", Key: "request", OperationID: "revoke"}
	if _, err := usagestore.NewLibrary(s.store.DB()).ApplyAntigravityProjectConsent(context.Background(), cmd); err != nil {
		t.Fatal(err)
	}
	if r := measure(); !r.Known || r.Used != 1 {
		t.Fatal("disabled tombstone not measured", r)
	}
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	if r := measure(); r.Known || r.Err == "" {
		t.Fatal("unreadable store became diagnostic zero", r)
	}
	s.store = nil
	if r := measure(); r.Known || r.Err == "" {
		t.Fatal("missing store became diagnostic zero", r)
	}
}

type intOrchCapacityView interface {
	CapacityDiagnostics() (contract.CapacityDiagnostics, bool)
	Measures() map[string]func() capacity.Reading
	MeasuresFor(string) map[string]func() capacity.Reading
}

func intOrchCapacity(s *Server) intOrchCapacityView {
	return observabilityService(s).Capacity().(intOrchCapacityView)
}

func intOrchCapacityServer(t *testing.T) *Server {
	t.Helper()
	s := intOrchServer(t)
	writer, err := logs.Open(s.cfg.Dir)
	if err != nil {
		t.Fatal(err)
	}
	observability.SetDaemonLog(s.cfg.Dir, writer)
	t.Cleanup(func() {
		observability.SetDaemonLog(s.cfg.Dir, nil)
		_ = writer.Close()
	})
	ag := s.ext.antigravity.(*antigravity.Service)
	stop, err := ag.StartAntigravityLaunchStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	if _, err := s.broker.Ledger.Resources.Managed.Measure(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}
