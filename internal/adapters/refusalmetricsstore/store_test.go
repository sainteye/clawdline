package refusalmetricsstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
)

func TestRecordQueryPersistAndFilter(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 30, 0, 0, time.UTC)
	rt := refusalmetrics.New(refusalmetrics.Options{
		Dir:       dir,
		Build:     "test-build",
		Now:       func() time.Time { return now },
		OpenStore: Open,
	})

	rt.Record(refusalmetrics.Event{
		At:     now.Add(-10 * time.Minute),
		Source: refusalmetrics.SourceHTTP,
		Status: 403,
		Code:   "forbidden",
		Target: "POST /v1/settings",
		Caller: "device_readonly",
		Rule:   "gate.write_readonly",
	})
	rt.Record(refusalmetrics.Event{
		At:     now.Add(-5 * time.Minute),
		Source: refusalmetrics.SourceHTTP,
		Status: 403,
		Code:   "forbidden",
		Target: "POST /v1/settings",
		Caller: "device_readonly",
		Rule:   "gate.write_readonly",
	})
	rt.Record(refusalmetrics.Event{
		At:      now.Add(-2 * time.Minute),
		Source:  refusalmetrics.SourceBotTool,
		Code:    "pa_invalid",
		Target:  "message_work",
		Caller:  "bot",
		Rule:    "task_id",
		Subject: "bot-atlas",
	})
	rt.Record(refusalmetrics.Event{
		At:     now.Add(-1 * time.Minute),
		Source: refusalmetrics.SourceCloud,
		Status: 403,
		Code:   "read_only_channel",
		Target: "cloud:send",
		Caller: "cloud",
		Rule:   "mac_preflight",
	})

	sum, err := rt.Query(context.Background(), refusalmetrics.Filter{Hours: 24})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if sum.Totals.Total != 4 || sum.Totals.PermissionDenied != 3 || sum.Totals.Error != 1 {
		t.Fatalf("unexpected totals: %+v", sum.Totals)
	}
	if sum.Totals.BySource[refusalmetrics.SourceHTTP] != 2 || sum.Totals.BySource[refusalmetrics.SourceBotTool] != 1 || sum.Totals.BySource[refusalmetrics.SourceCloud] != 1 {
		t.Fatalf("unexpected by_source: %+v", sum.Totals.BySource)
	}
	if len(sum.TopPermissions) != 2 || sum.TopPermissions[0].Count != 2 || sum.TopPermissions[0].Rule != "gate.write_readonly" {
		t.Fatalf("unexpected top_permissions: %+v", sum.TopPermissions)
	}
	if len(sum.TopErrors) != 1 || sum.TopErrors[0].Code != "pa_invalid" || sum.TopErrors[0].Target != "message_work" {
		t.Fatalf("unexpected top_errors: %+v", sum.TopErrors)
	}
	if len(sum.Recent) != 4 || sum.Recent[0].Code != "read_only_channel" {
		t.Fatalf("unexpected recent: %+v", sum.Recent)
	}

	botSum, err := rt.Query(context.Background(), refusalmetrics.Filter{Hours: 24, Source: refusalmetrics.SourceBotTool})
	if err != nil {
		t.Fatalf("bot Query failed: %v", err)
	}
	if botSum.Totals.Total != 1 || len(botSum.Recent) != 1 || botSum.Recent[0].Subject != "bot-atlas" {
		t.Fatalf("unexpected bot summary: %+v", botSum)
	}

	if err := rt.Close(context.Background()); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Reopen from disk and confirm durability across daemon restart.
	rt2 := refusalmetrics.New(refusalmetrics.Options{
		Dir:       dir,
		Build:     "test-build-2",
		Now:       func() time.Time { return now },
		OpenStore: Open,
	})
	defer rt2.Close(context.Background())

	reloaded, err := rt2.Query(context.Background(), refusalmetrics.Filter{Hours: 24})
	if err != nil {
		t.Fatalf("reloaded Query failed: %v", err)
	}
	if reloaded.Totals.Total != 4 || reloaded.Totals.PermissionDenied != 3 || reloaded.Totals.Error != 1 {
		t.Fatalf("unexpected reloaded totals: %+v", reloaded.Totals)
	}
}

func TestRetentionAndRecentPruning(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	rt := refusalmetrics.New(refusalmetrics.Options{
		Dir:       dir,
		Now:       func() time.Time { return now },
		OpenStore: Open,
		Limit: func(name string) int64 {
			if name == "recent_rows" {
				return 3
			}
			return 0
		},
	})
	defer rt.Close(context.Background())

	rt.Record(refusalmetrics.Event{At: now.Add(-35 * 24 * time.Hour), Source: refusalmetrics.SourceHTTP, Status: 500, Code: "ancient", Target: "GET /v1/old", Caller: "local"})
	for i := 0; i < 5; i++ {
		rt.Record(refusalmetrics.Event{At: now.Add(time.Duration(i-5) * time.Minute), Source: refusalmetrics.SourceHTTP, Status: 400, Code: "bad_request", Target: "POST /v1/test", Caller: "device"})
	}

	sum, err := rt.Query(context.Background(), refusalmetrics.Filter{Hours: 720, RecentLimit: 50})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if sum.Totals.Total != 5 {
		t.Fatalf("expected old event pruned and 5 retained, got %d", sum.Totals.Total)
	}
	if len(sum.Recent) != 3 {
		t.Fatalf("expected recent rows capped at 3, got %d", len(sum.Recent))
	}
}

func TestTimelineAndTotalsShareExactWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	rt := refusalmetrics.New(refusalmetrics.Options{Dir: dir, Now: func() time.Time { return now }, OpenStore: Open})
	defer rt.Close(context.Background())

	rt.Record(refusalmetrics.Event{At: now.Add(-60 * time.Minute), Source: refusalmetrics.SourceHTTP, Status: 403, Code: "forbidden", Target: "POST /v1/a", Caller: "device"})
	rt.Record(refusalmetrics.Event{At: now.Add(-45 * time.Minute), Source: refusalmetrics.SourceHTTP, Status: 500, Code: "internal", Target: "POST /v1/b", Caller: "device"})
	rt.Record(refusalmetrics.Event{At: now.Add(-15 * time.Minute), Source: refusalmetrics.SourceHTTP, Status: 403, Code: "forbidden", Target: "POST /v1/a", Caller: "device"})
	rt.Record(refusalmetrics.Event{At: now.Add(-10 * time.Minute), Source: refusalmetrics.SourceHTTP, Status: 403, Code: "forbidden", Target: "POST /v1/a", Caller: "device"})
	rt.Record(refusalmetrics.Event{At: now.Add(-5 * time.Minute), Source: refusalmetrics.SourceHTTP, Status: 500, Code: "internal", Target: "POST /v1/b", Caller: "device"})

	sum, err := rt.Query(context.Background(), refusalmetrics.Filter{Hours: 1})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(sum.Timeline) != 1 {
		t.Fatalf("expected 1 timeline point, got %d", len(sum.Timeline))
	}
	tlTotal := sum.Timeline[0].PermissionDenied + sum.Timeline[0].Error
	if sum.Totals.Total != 3 || tlTotal != sum.Totals.Total {
		t.Fatalf("expected totals=3 matching timeline=%d, got totals=%+v timeline=%+v", tlTotal, sum.Totals, sum.Timeline)
	}
	if len(sum.Recent) != 3 {
		t.Fatalf("expected 3 recent rows in the same window, got %d", len(sum.Recent))
	}
}

func TestBucketCapAndFullStoreRecovery(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	rt := refusalmetrics.New(refusalmetrics.Options{
		Dir:       dir,
		Now:       func() time.Time { return now },
		OpenStore: Open,
		Limit: func(name string) int64 {
			switch name {
			case "bucket_rows":
				return 10
			case "recent_rows":
				return 10
			case "store":
				return 64 * 1024
			default:
				return 0
			}
		},
	})
	defer rt.Close(context.Background())

	for i := 0; i < 40; i++ {
		rt.Record(refusalmetrics.Event{
			At:     now.Add(time.Duration(i-40) * time.Second),
			Source: refusalmetrics.SourceHTTP,
			Status: 403,
			Code:   "forbidden",
			Target: fmt.Sprintf("POST /v1/route/%03d", i),
			Caller: "device",
		})
		if i%8 == 7 {
			if _, err := rt.Query(context.Background(), refusalmetrics.Filter{Hours: 24}); err != nil {
				t.Fatalf("Query at batch %d failed: %v", i, err)
			}
		}
	}

	rt.Record(refusalmetrics.Event{
		At:     now,
		Source: refusalmetrics.SourceHTTP,
		Status: 500,
		Code:   "latest_event",
		Target: "POST /v1/latest",
		Caller: "local",
	})
	sum, err := rt.Query(context.Background(), refusalmetrics.Filter{Hours: 24, RecentLimit: 10})
	if err != nil {
		t.Fatalf("final Query failed: %v", err)
	}
	if sum.StorageState != "ok" {
		t.Fatalf("expected storage_state=ok after recovery, got %s (failures=%d)", sum.StorageState, sum.StoreFailures)
	}
	if len(sum.Recent) == 0 || sum.Recent[0].Code != "latest_event" {
		t.Fatalf("expected latest_event recorded after cap/full pruning, got %+v", sum.Recent)
	}
	if got, ok := rt.Usage("bucket_rows"); !ok || got > 10 {
		t.Fatalf("expected bucket_rows <= 10, got %d (ok=%v)", got, ok)
	}
}

func TestExistingForeignPageSizeIsRefusedWithoutModifyingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "refusal-metrics", "history.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	seed, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"PRAGMA page_size=512", "CREATE TABLE sentinel(v TEXT)", "INSERT INTO sentinel VALUES ('keep')"} {
		if _, err := seed.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir, refusalmetrics.HardLimits())
	if st != nil {
		_ = st.Close()
	}
	if !errors.Is(err, refusalmetrics.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("refusal modified foreign database file: %v", err)
	}
}

func TestSQLiteFullTriggersEmergencyPruneAndCommitsRetryOnce(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	limits := refusalmetrics.HardLimits()
	// Keep row limits high so normal prune does not evict before max_page_count
	// genuinely triggers SQLITE_FULL on a 40 KiB store ceiling (10 x 4 KiB pages).
	limits["store"] = 40 * 1024
	limits["bucket_rows"] = 50000
	limits["recent_rows"] = 2000

	raw, err := Open(dir, limits)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	st := raw.(*Store)
	defer st.Close()

	// Fill pages directly via writeBatch until the next write genuinely returns SQLITE_FULL.
	ctx := context.Background()
	pad := strings.Repeat("x", 180)
	seeded := 0
	var fullBatch []refusalmetrics.Event
	for i := 0; i < 400; i++ {
		e := refusalmetrics.Event{
			At:      now.Add(time.Duration(i-400) * time.Second),
			Source:  refusalmetrics.SourceHTTP,
			Kind:    refusalmetrics.KindPermissionDenied,
			Status:  403,
			Code:    "forbidden",
			Target:  fmt.Sprintf("POST /v1/fill/%04d/%s", i, pad),
			Caller:  "device",
			Rule:    "gate.fill",
			Subject: fmt.Sprintf("sub-%04d", i),
		}
		if err := writeBatch(ctx, st.db, []refusalmetrics.Event{e}); err != nil {
			if !isStorageFullErr(err) {
				t.Fatalf("expected SQLITE_FULL while filling store, got %v", err)
			}
			fullBatch = []refusalmetrics.Event{e}
			break
		}
		seeded++
	}
	if len(fullBatch) == 0 {
		t.Fatalf("failed to trigger SQLITE_FULL after %d inserts", seeded)
	}

	// Now hand the exact SQLITE_FULL-inducing event plus a distinct sentinel to
	// Flush so the initial writeBatch inside Flush genuinely hits SQLITE_FULL,
	// triggers emergency pruning, and retries committing the batch exactly once.
	sentinel := refusalmetrics.Event{
		At:     now,
		Source: refusalmetrics.SourceHTTP,
		Kind:   refusalmetrics.KindError,
		Status: 500,
		Code:   "after_full_recovery",
		Target: "POST /v1/recovered",
		Caller: "local",
		Rule:   "recovery",
	}
	counts, err := st.Flush(ctx, append(fullBatch, sentinel), now.UnixMilli())
	if err != nil {
		t.Fatalf("Flush recovery failed: %v", err)
	}
	if !counts.HasBucketRows || !counts.HasRecentRows || !counts.HasStoreBytes || counts.BucketRows >= int64(seeded) {
		t.Fatalf("expected emergency prune to shrink buckets below %d, got %+v", seeded, counts)
	}

	res, err := st.Query(ctx, refusalmetrics.Filter{Hours: 24, RecentLimit: 20}, refusalmetrics.HourFloorMS(now.UnixMilli())-23*3600*1000, refusalmetrics.HourFloorMS(now.UnixMilli()), 50)
	if err != nil {
		t.Fatalf("Query after recovery: %v", err)
	}
	seenRecent := 0
	for _, r := range res.Recent {
		if r.Code == "after_full_recovery" {
			seenRecent++
		}
	}
	seenBucket := int64(0)
	for _, g := range res.TopErrors {
		if g.Code == "after_full_recovery" {
			seenBucket += g.Count
		}
	}
	if seenRecent != 1 || seenBucket != 1 {
		t.Fatalf("retry batch must commit exactly once: recent=%d bucket=%d", seenRecent, seenBucket)
	}
}
