package observability

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/resourcefs"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
)

func waitForBreakdownKnown(t *testing.T, s *Service) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.storageBreakdown.mu.Lock()
		done := s.storageBreakdown.known && !s.storageBreakdown.running
		s.storageBreakdown.mu.Unlock()
		if done {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for storage breakdown background scan")
}

func TestMachineStorageBreakdownCachesAndLeaksNoPaths(t *testing.T) {
	cfg := config.Load()
	cfg.Dir = filepath.Join(t.TempDir(), "state-root-secret-dir")
	cfg.Port = 7761
	if err := os.MkdirAll(filepath.Join(cfg.Dir, "task-resources-v1", "shared-go"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, "task-resources-v1", "shared-go", "obj.bin"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.Dir, "tasks", "task-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, "tasks", "task-1", "brief.md"), make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.Dir, "worktrees", "wt-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, "worktrees", "wt-1", "a.txt"), make([]byte, 256), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.Dir, "reports"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, "reports", "r1.json"), make([]byte, 128), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, "service.log"), make([]byte, 300), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside-huge.bin")
	if err := os.WriteFile(outside, make([]byte, 1024*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(outside, filepath.Join(cfg.Dir, "chrome-profile"))

	s, h, token := breakdownService(t, cfg.Dir)
	t.Cleanup(func() { waitForBreakdownKnown(t, s) })

	// First call returns immediately and starts the background scan.
	first := ask2(t, h, token, http.MethodGet, "/v1/machine/storage/breakdown")
	if first.Code != http.StatusOK {
		t.Fatalf("first GET returned %d: %s", first.Code, first.Body)
	}
	waitForBreakdownKnown(t, s)

	// Cached second call must answer quickly without running another scan.
	start := time.Now()
	rec := ask2(t, h, token, http.MethodGet, "/v1/machine/storage/breakdown")
	elapsed := time.Since(start)
	if rec.Code != http.StatusOK {
		t.Fatalf("cached GET returned %d: %s", rec.Code, rec.Body)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("cached GET took %v, expected fast cache read", elapsed)
	}

	raw := rec.Body.String()
	for _, forbidden := range []string{
		cfg.Dir,
		"state-root-secret-dir",
		"task-resources-v1",
		"chrome-profile",
		"outside-huge.bin",
		"service.log",
		"clawdline.sqlite3",
	} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("storage breakdown response leaked path/token %q: %s", forbidden, raw)
		}
	}

	var got contract.MachineStorageBreakdown
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal breakdown: %v", err)
	}
	if !got.Known || got.Refreshing || got.MeasuredAt == 0 {
		t.Fatalf("expected settled known snapshot, got %+v", got)
	}
	if len(got.Buckets) != resourcesvc.StorageBreakdownCategoryCount() {
		t.Fatalf("expected %d buckets, got %d", resourcesvc.StorageBreakdownCategoryCount(), len(got.Buckets))
	}

	byCat := map[contract.MachineStorageCategory]contract.MachineStorageBucket{}
	for _, b := range got.Buckets {
		byCat[b.Category] = b
	}
	if byCat[contract.MachineStorageCategoryBuildCache].Bytes < 4096 {
		t.Errorf("build_cache bytes = %d, want >= 4096", byCat[contract.MachineStorageCategoryBuildCache].Bytes)
	}
	if byCat[contract.MachineStorageCategoryTasksAndScratch].ItemCount != 1 {
		t.Errorf("tasks_and_scratch item_count = %d, want 1", byCat[contract.MachineStorageCategoryTasksAndScratch].ItemCount)
	}
	if byCat[contract.MachineStorageCategoryWorktrees].ItemCount != 1 {
		t.Errorf("worktrees item_count = %d, want 1", byCat[contract.MachineStorageCategoryWorktrees].ItemCount)
	}
	if byCat[contract.MachineStorageCategoryReportsAndLogs].Bytes < 428 || byCat[contract.MachineStorageCategoryReportsAndLogs].ItemCount != 1 {
		t.Errorf("reports_and_logs = %+v, want bytes>=428 item_count=1", byCat[contract.MachineStorageCategoryReportsAndLogs])
	}
	if byCat[contract.MachineStorageCategoryBrowserProfile].Bytes != 0 {
		t.Errorf("symlinked chrome-profile should not be followed, got bytes=%d", byCat[contract.MachineStorageCategoryBrowserProfile].Bytes)
	}

	s.storageBreakdown.mu.Lock()
	scans := s.storageBreakdown.scanCount
	s.storageBreakdown.mu.Unlock()
	if scans != 1 {
		t.Fatalf("expected exactly 1 scan after cached read, got %d", scans)
	}
}

func TestMachineStorageBreakdownCoalescesManualRefresh(t *testing.T) {
	cfg := config.Load()
	cfg.Dir = filepath.Join(t.TempDir(), "next")
	cfg.Port = 7762
	s, h, token := breakdownService(t, cfg.Dir)
	t.Cleanup(func() { waitForBreakdownKnown(t, s) })

	_ = ask2(t, h, token, http.MethodGet, "/v1/machine/storage/breakdown")
	waitForBreakdownKnown(t, s)

	// Repeated ?refresh=1 calls within the debounce window must coalesce (no new scan).
	for i := 0; i < 3; i++ {
		rec := ask2(t, h, token, http.MethodGet, "/v1/machine/storage/breakdown?refresh=1")
		if rec.Code != http.StatusOK {
			t.Fatalf("refresh %d returned %d: %s", i, rec.Code, rec.Body)
		}
	}
	s.storageBreakdown.mu.Lock()
	scansBefore := s.storageBreakdown.scanCount
	s.storageBreakdown.measuredAt = time.Now().Add(-time.Duration(StorageBreakdownDebounceSecondsLimit+2) * time.Second)
	s.storageBreakdown.mu.Unlock()
	if scansBefore != 1 {
		t.Fatalf("debounced refresh started extra scan: scanCount=%d", scansBefore)
	}

	// Once outside debounce window, ?refresh=1 triggers a single new scan.
	rec := ask2(t, h, token, http.MethodGet, "/v1/machine/storage/breakdown?refresh=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("post-debounce refresh returned %d: %s", rec.Code, rec.Body)
	}
	waitForBreakdownKnown(t, s)
	s.storageBreakdown.mu.Lock()
	scansAfter := s.storageBreakdown.scanCount
	s.storageBreakdown.mu.Unlock()
	if scansAfter != 2 {
		t.Fatalf("expected scanCount=2 after debounce elapsed, got %d", scansAfter)
	}
}

func TestMachineStorageBreakdownRefusesNonGetAndUnauthorized(t *testing.T) {
	_, h, token := breakdownService(t, filepath.Join(t.TempDir(), "next"))

	post := ask2(t, h, token, http.MethodPost, "/v1/machine/storage/breakdown")
	if post.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST returned %d, want 405: %s", post.Code, post.Body)
	}

	unauth := ask2(t, h, "", http.MethodGet, "/v1/machine/storage/breakdown")
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET returned %d, want 401: %s", unauth.Code, unauth.Body)
	}
}

func TestMachineStorageBreakdownCountsDatabaseSidecarsAndMarksCanceledLowerBound(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "cloud"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cloud", "machine-peers-v1.sqlite-wal"), make([]byte, 8192), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "antigravity-sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antigravity-sessions", "conversations.sqlite"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}

	buckets, total, lower := brokerstate.ScanStorageBreakdown(context.Background(), dir, resourcefs.DevStorageSize)
	if lower {
		t.Fatalf("healthy scan unexpectedly reported lower=true")
	}
	if total < 8192+4096 {
		t.Fatalf("total = %d, want >= %d (peer WAL + antigravity-sessions DB)", total, 8192+4096)
	}
	var dbBytes int64
	for _, b := range buckets {
		if b.Category == contract.MachineStorageCategoryDatabasesAndBackups {
			dbBytes = b.Bytes
		}
	}
	if dbBytes < 8192+4096 {
		t.Fatalf("databases_and_backups bytes = %d, want >= %d", dbBytes, 8192+4096)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, canceledLower := brokerstate.ScanStorageBreakdown(canceled, dir, resourcefs.DevStorageSize)
	if !canceledLower {
		t.Fatalf("canceled scan must mark isLowerBound=true")
	}
}

func TestMachineStorageBreakdownHeadDoesNotStartScan(t *testing.T) {
	cfg := config.Load()
	cfg.Dir = filepath.Join(t.TempDir(), "next")
	cfg.Port = 7763
	s, h, token := breakdownService(t, cfg.Dir)
	rec := ask2(t, h, token, http.MethodHead, "/v1/machine/storage/breakdown")
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD returned %d: %s", rec.Code, rec.Body)
	}
	s.storageBreakdown.mu.Lock()
	scans := s.storageBreakdown.scanCount
	s.storageBreakdown.mu.Unlock()
	if scans != 0 {
		t.Fatalf("HEAD unexpectedly started %d background scan(s)", scans)
	}
}

// breakdownService is a Service on dir behind the real gate, with a paired
// reader's token.
func breakdownService(t *testing.T, dir string) (*Service, http.Handler, string) {
	t.Helper()
	f := newGateFixture(t)
	s := New(dir)
	return s, f.use(s), f.read
}

func ask2(t *testing.T, h http.Handler, token, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return call{method: method, path: path, headers: headers}.do(h)
}
