package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store/ledger"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	domainledger "github.com/sainteye/clawdline/internal/domain/ledger"
)

func TestPruneBrokerNoticesDeletesOldAcknowledgedOnly(t *testing.T) {
	ctx := context.Background()
	st := openEventStore(t)
	now := time.Now().UTC()
	old := now.Add(-time.Duration(BrokerNoticeAckedRetentionSecondsLimit+3600) * time.Second)
	recent := now.Add(-24 * time.Hour)

	insert := func(id, taskID, state string, acked time.Time) {
		t.Helper()
		_, err := st.base.Writer().ExecContext(ctx,
			`INSERT INTO broker_notices(notice_id,task_id,state,attempts,created_at,acknowledged_at) VALUES(?,?,?,1,?,?)`,
			id, taskID, state, old.Unix(), ledger.UnixOrZeroTime(acked))
		if err != nil {
			t.Fatal(err)
		}
	}
	insert("n-old-ack", "t-1", "acknowledged", old)
	insert("n-new-ack", "t-2", "acknowledged", recent)
	insert("n-old-pending", "t-3", "pending", time.Time{})
	insert("n-old-delivered", "t-4", "delivered", time.Time{})
	insert("n-old-dead", "t-5", "dead_letter", time.Time{})

	n, err := st.PruneBrokerNotices(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 pruned broker notice, got %d", n)
	}
	if _, err := st.Tasks.Notices.BrokerNotice(ctx, "t-1"); err != domainledger.ErrNoNotice {
		t.Fatalf("old acknowledged notice should be gone: %v", err)
	}
	for _, keep := range []string{"t-2", "t-3", "t-4", "t-5"} {
		if _, err := st.Tasks.Notices.BrokerNotice(ctx, keep); err != nil {
			t.Fatalf("expected notice for %s to remain: %v", keep, err)
		}
	}
}

func TestCompactMissingUsageTranscriptsPreservesUsageDailyAndCoverage(t *testing.T) {
	ctx := context.Background()
	st := openEventStore(t)
	now := time.Now().UTC()
	oldRead := now.Add(-time.Duration(UsageTranscriptMissingCompactSecondsLimit+3600) * time.Second)
	recentRead := now.Add(-24 * time.Hour)
	today := now.Format("2006-01-02")

	bigState, err := json.Marshal(map[string]any{
		"daily_version":         1,
		"daily_project_version": 1,
		"daily_project":         "/repo/app",
		"daily_cutoff":          "2020-01-01",
		"calls":                 7,
		"wait_calls":            2,
		"peak_context":          42000,
		"daily": map[string]transcript.Tokens{
			today: {Input: 1200, CacheRead: 300, Output: 450},
		},
		"recent": []string{strings.Repeat("x", 8192)},
	})
	if err != nil {
		t.Fatal(err)
	}
	childState, err := json.Marshal(map[string]any{
		"daily_version": 1,
		"daily_project": "/repo/app",
		"daily_cutoff":  "2020-01-01",
		"daily": map[string]transcript.Tokens{
			today: {Input: 500, Output: 100},
		},
		"padding": strings.Repeat("y", 8192),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Seed parent (missing >30d), child (missing >30d), recent missing (<30d), and active row.
	rowsToSave := []domainledger.UsageRow{
		{
			Assistant: "claude", Conversation: "conv-parent", Path: "/tmp/parent.jsonl",
			TaskID: "task-1", State: bigState, Spent: json.RawMessage(`{"dollars":1.5}`),
			Measured: json.RawMessage(`{"turns":3}`), ReadAt: oldRead, Reason: domainledger.UsageTranscriptMissing,
		},
		{
			Assistant: "claude", Conversation: "conv-child", Path: "/tmp/child.jsonl",
			Parent: "conv-parent", State: childState, Spent: json.RawMessage(`{"dollars":0.4}`),
			Measured: json.RawMessage(`{"turns":1}`), ReadAt: oldRead, Reason: domainledger.UsageTranscriptMissing,
		},
		{
			Assistant: "claude", Conversation: "conv-recent-missing", Path: "/tmp/recent.jsonl",
			State: bigState, Spent: json.RawMessage(`{"dollars":0.2}`),
			Measured: json.RawMessage(`{"turns":1}`), ReadAt: recentRead, Reason: domainledger.UsageTranscriptMissing,
		},
		{
			Assistant: "claude", Conversation: "conv-active", Path: "/tmp/active.jsonl",
			State: bigState, Spent: json.RawMessage(`{"dollars":2.0}`),
			Measured: json.RawMessage(`{"turns":4}`), ReadAt: oldRead, Reason: "",
		},
	}
	for _, r := range rowsToSave {
		if err := usagestore.NewUsage(st.DB()).SaveUsageRow(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	dailyBefore, err := usagestore.NewUsage(st.DB()).UsageDaily(ctx, "2020-01-01", "2099-01-01")
	if err != nil {
		t.Fatal(err)
	}
	readBefore, totalBefore, evictedBefore, err := usagestore.NewUsage(st.DB()).UsageDailyCoverage(ctx)
	if err != nil {
		t.Fatal(err)
	}

	compacted, err := st.CompactMissingUsageTranscripts(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if compacted != 2 {
		t.Fatalf("expected 2 compacted missing transcript rows, got %d", compacted)
	}

	// Verify state shrunk, preserved overview fields & daily_project_version=1,
	// and second pass converges cleanly with 0 updates.
	var parentState, parentSpent string
	if err := st.base.Writer().QueryRowContext(ctx,
		`SELECT state, spent FROM usage_transcripts WHERE assistant='claude' AND conversation='conv-parent'`).Scan(&parentState, &parentSpent); err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		transcript.LedgerState
		Compacted bool `json:"compacted"`
	}
	if err := json.Unmarshal([]byte(parentState), &decoded); err != nil {
		t.Fatalf("unmarshal compacted state: %v", err)
	}
	if !decoded.Compacted || decoded.DailyProjectVersion != 1 || decoded.Calls != 7 || decoded.WaitCalls != 2 || decoded.PeakContext != 42000 || len(decoded.Recent) != 0 || len(decoded.Daily) != 0 {
		t.Fatalf("unexpected compacted LedgerState: %+v", decoded)
	}
	if parentSpent != `{"dollars":1.5}` {
		t.Fatalf("unexpected parent spent after compact: %q", parentSpent)
	}
	if second, err := st.CompactMissingUsageTranscripts(ctx, now); err != nil || second != 0 {
		t.Fatalf("second compact pass should converge to 0, got %d err=%v", second, err)
	}
	var recentState, activeState string
	if err := st.base.Writer().QueryRowContext(ctx,
		`SELECT state FROM usage_transcripts WHERE assistant='claude' AND conversation='conv-recent-missing'`).Scan(&recentState); err != nil {
		t.Fatal(err)
	}
	if err := st.base.Writer().QueryRowContext(ctx,
		`SELECT state FROM usage_transcripts WHERE assistant='claude' AND conversation='conv-active'`).Scan(&activeState); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(recentState, `"compacted":true`) || strings.Contains(activeState, `"compacted":true`) {
		t.Fatalf("recent missing or active transcript state should not have been compacted")
	}

	dailyAfter, err := usagestore.NewUsage(st.DB()).UsageDaily(ctx, "2020-01-01", "2099-01-01")
	if err != nil {
		t.Fatal(err)
	}
	readAfter, totalAfter, evictedAfter, err := usagestore.NewUsage(st.DB()).UsageDailyCoverage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dailyBefore, dailyAfter) {
		t.Fatalf("UsageDaily changed after compacting state:\nbefore=%+v\nafter=%+v", dailyBefore, dailyAfter)
	}
	if readBefore != readAfter || totalBefore != totalAfter || evictedBefore != evictedAfter {
		t.Fatalf("UsageDailyCoverage changed: before=(%d,%d,%d) after=(%d,%d,%d)",
			readBefore, totalBefore, evictedBefore, readAfter, totalAfter, evictedAfter)
	}
}

func TestPruneFailedWorkflowsPreservesBoundAndPending(t *testing.T) {
	ctx := context.Background()
	st := openEventStore(t)
	if _, err := st.Work.Workflow.WorkflowUsage(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := now.Add(-time.Duration(WorkflowFailedRetentionSecondsLimit+3600) * time.Second).Unix()
	recent := now.Add(-24 * time.Hour).Unix()

	for _, stmt := range []string{
		`INSERT INTO workflow_snapshots(id,document,created_at) VALUES('snap-old-failed','{}',` + jsonInt(old) + `)`,
		`INSERT INTO workflow_snapshots(id,document,created_at) VALUES('snap-recent-failed','{}',` + jsonInt(recent) + `)`,
		`INSERT INTO workflow_snapshots(id,document,created_at) VALUES('snap-old-bound','{}',` + jsonInt(old) + `)`,
		`INSERT INTO workflow_snapshots(id,document,created_at) VALUES('snap-old-pending','{}',` + jsonInt(old) + `)`,
		`INSERT INTO workflow_snapshots(id,document,created_at) VALUES('snap-conv','{}',` + jsonInt(old) + `)`,
		`INSERT INTO workflow_launches(id,snapshot_id,state,created_at) VALUES('l-old-failed','snap-old-failed','failed',` + jsonInt(old) + `)`,
		`INSERT INTO workflow_launches(id,snapshot_id,state,created_at) VALUES('l-recent-failed','snap-recent-failed','failed',` + jsonInt(recent) + `)`,
		`INSERT INTO workflow_launches(id,snapshot_id,state,created_at) VALUES('l-old-bound','snap-old-bound','bound',` + jsonInt(old) + `)`,
		`INSERT INTO workflow_launches(id,snapshot_id,state,created_at) VALUES('l-old-pending','snap-old-pending','pending',` + jsonInt(old) + `)`,
		`INSERT INTO workflow_conversations(conversation_id,snapshot_id) VALUES('conv-1','snap-conv')`,
	} {
		if _, err := st.base.Writer().ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	launches, snapshots, err := st.Work.Workflow.PruneFailedWorkflows(ctx, now, WorkflowFailedRetentionSecondsLimit, RetentionPruneBatchLimit)
	if err != nil {
		t.Fatal(err)
	}
	if launches != 1 || snapshots != 1 {
		t.Fatalf("expected 1 failed launch and 1 orphan snapshot pruned, got launches=%d snapshots=%d", launches, snapshots)
	}
	var remainingLaunches, remainingSnapshots, remainingConvs int
	if err := st.base.Writer().QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_launches`).Scan(&remainingLaunches); err != nil {
		t.Fatal(err)
	}
	if err := st.base.Writer().QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_snapshots`).Scan(&remainingSnapshots); err != nil {
		t.Fatal(err)
	}
	if err := st.base.Writer().QueryRowContext(ctx, `SELECT COUNT(*) FROM workflow_conversations`).Scan(&remainingConvs); err != nil {
		t.Fatal(err)
	}
	if remainingLaunches != 3 || remainingSnapshots != 4 || remainingConvs != 1 {
		t.Fatalf("unexpected remaining counts: launches=%d snapshots=%d convs=%d",
			remainingLaunches, remainingSnapshots, remainingConvs)
	}
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestOpenVacuumShrinksDatabaseAndSkipsWhenDiskLow(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Populate a couple MiB in broker_notices then delete to leave freelist pages.
	payload := strings.Repeat("A", 4096)
	now := time.Now().UTC()
	for i := 0; i < 400; i++ {
		if _, err := st.base.Writer().Exec(
			`INSERT INTO broker_notices(notice_id,task_id,state,attempts,created_at,error_message) VALUES(?,?,'acknowledged',1,?,?)`,
			"n-"+jsonInt(int64(i)), "t-"+jsonInt(int64(i)), now.Unix(), payload); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.base.Writer().Exec(`DELETE FROM broker_notices`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.base.Writer().Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(dir, "clawdline.sqlite3")
	beforeInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeSize := beforeInfo.Size()

	origThreshold := botProcessVacuumFree
	origDiskFree := openVacuumDiskFree
	t.Cleanup(func() {
		botProcessVacuumFree = origThreshold
		openVacuumDiskFree = origDiskFree
	})
	botProcessVacuumFree = 256 << 10

	// 1. Insufficient disk space (<= 2x DB): Open must succeed and skip VACUUM.
	openVacuumDiskFree = func(string) (int64, error) { return beforeSize, nil }
	stLow, err := Open(dir)
	if err != nil {
		t.Fatalf("Open under low disk space should succeed: %v", err)
	}
	var freePages int64
	if err := stLow.base.Writer().QueryRow(`PRAGMA freelist_count`).Scan(&freePages); err != nil {
		t.Fatal(err)
	}
	if err := stLow.Close(); err != nil {
		t.Fatal(err)
	}
	if freePages == 0 {
		t.Fatalf("expected VACUUM to be skipped under low disk space, but freelist_count=0")
	}

	// 2. Ample disk space (> 2x DB): Open runs VACUUM and shrinks the file.
	openVacuumDiskFree = func(string) (int64, error) { return beforeSize * 10, nil }
	stOk, err := Open(dir)
	if err != nil {
		t.Fatalf("Open under ample disk space failed: %v", err)
	}
	if err := stOk.base.Writer().QueryRow(`PRAGMA freelist_count`).Scan(&freePages); err != nil {
		t.Fatal(err)
	}
	if err := stOk.Close(); err != nil {
		t.Fatal(err)
	}
	afterInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if freePages != 0 || afterInfo.Size() >= beforeSize/2 {
		t.Fatalf("expected VACUUM to shrink db: freePages=%d before=%d after=%d",
			freePages, beforeSize, afterInfo.Size())
	}
}
