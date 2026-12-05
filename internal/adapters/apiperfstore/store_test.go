package apiperfstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/apiperformance"
)

func closeRuntime(t *testing.T, r *apiperformance.Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestExistingDatabaseUsesTheDeclaredPageFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "api-performance", "history.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	seed, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"PRAGMA page_size=512", "PRAGMA journal_mode=WAL", "CREATE TABLE sentinel(value TEXT)", "INSERT INTO sentinel VALUES ('preserved')"} {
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
	st, err := Open(dir, apiperformance.HardLimits())
	if st != nil {
		_ = st.Close()
	}
	if !errors.Is(err, apiperformance.ErrUnavailable) {
		t.Fatalf("foreign page format must be unavailable without conversion: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("refusal changed existing database bytes: %v", err)
	}
	seed, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	var value string
	var pages int64
	if err := seed.QueryRow("SELECT value FROM sentinel").Scan(&value); err != nil || value != "preserved" {
		t.Fatalf("existing bytes changed: %q %v", value, err)
	}
	if err := seed.QueryRow("PRAGMA page_size").Scan(&pages); err != nil || pages != 512 {
		t.Fatalf("existing format changed: %d %v", pages, err)
	}
}

func TestStorageRestartDedupAndConcurrentWriterFence(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, apiperformance.HardLimits())
	if err != nil {
		t.Fatal(err)
	}
	payload, rev, _, hasBytes, err := st.Load()
	if err != nil || len(payload) != 0 || rev != 0 || !hasBytes {
		t.Fatalf("initial load: payload=%q rev=%d hasBytes=%v err=%v", payload, rev, hasBytes, err)
	}
	sample := []byte(`{"schema":1}`)
	if _, _, err = st.Write(rev, sample); err != nil {
		t.Fatal(err)
	}
	if _, _, err = st.Write(rev, sample); !errors.Is(err, apiperformance.ErrUnavailable) {
		t.Fatalf("stale writer overwrote snapshot: %v", err)
	}
	_ = st.Close()

	st, err = Open(dir, apiperformance.HardLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	payload, rev, _, _, err = st.Load()
	if err != nil || rev != 1 || !bytes.Equal(payload, sample) {
		t.Fatalf("reopen mismatch: payload=%q rev=%d err=%v", payload, rev, err)
	}

	other, err := Open(dir, apiperformance.HardLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_, otherRev, _, _, err := other.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = st.Write(rev, sample); err != nil {
		t.Fatal(err)
	}
	if _, _, err = other.Write(otherRev, sample); !errors.Is(err, apiperformance.ErrUnavailable) {
		t.Fatalf("second boot was not fenced: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, "api-performance", "history.sqlite"))
	if err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("owner file permissions: %v %v", info, err)
	}
}

func TestDiskFullAndOversizedSnapshotDoNotReplaceLastGoodRecord(t *testing.T) {
	dir := t.TempDir()
	limits := apiperformance.HardLimits()
	limits["store"] = 64 << 10
	st, err := Open(dir, limits)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, rev, _, _, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"schema":1,"minutes":{},"hours":{},"routes":{}}`)
	if _, _, err = st.Write(rev, payload); err != nil {
		t.Fatal(err)
	}
	if _, _, err = st.Write(rev+1, bytes.Repeat([]byte("x"), 128<<10)); err == nil {
		t.Fatal("page cap did not reject growth")
	}
	// Opening with a smaller snapshot cap enforces that exact cap on Write too,
	// so the adapter can never write a payload that its own Load would refuse.
	tightLimits := apiperformance.HardLimits()
	tightLimits["snapshot"] = 1
	tight, err := Open(t.TempDir(), tightLimits)
	if err != nil {
		t.Fatal(err)
	}
	defer tight.Close()
	if _, _, err = tight.Write(0, payload); !errors.Is(err, apiperformance.ErrUnavailable) {
		t.Fatalf("snapshot cap: %v", err)
	}
	got, _, _, _, err := st.Load()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("failed commit changed durable bytes: %q %v", got, err)
	}
}

func TestRuntimeSQLitePersistenceRestartAndCorruptSchemaPreservation(t *testing.T) {
	dir := t.TempDir()
	r := apiperformance.New(apiperformance.Options{Dir: dir, Build: "sqlite-e2e", OpenStore: Open})
	for range 20 {
		r.Begin("GET /v1/health").Done(200, false)
	}
	closeRuntime(t, r)

	r2 := apiperformance.New(apiperformance.Options{Dir: dir, Build: "sqlite-e2e", OpenStore: Open})
	v, err := r2.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var completed uint64
	for _, m := range v.RecentMinutes {
		completed += m.Totals.Completed
	}
	if completed != 20 || v.StorageState != "ok" {
		t.Fatalf("reloaded reading: completed=%d state=%s", completed, v.StorageState)
	}
	closeRuntime(t, r2)

	// Reopening again without new traffic must not double-count.
	r3 := apiperformance.New(apiperformance.Options{Dir: dir, Build: "sqlite-e2e", OpenStore: Open})
	v3, err := r3.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	completed = 0
	for _, m := range v3.RecentMinutes {
		completed += m.Totals.Completed
	}
	closeRuntime(t, r3)
	if completed != 20 {
		t.Fatalf("restart replayed completions: %d", completed)
	}

	// Corrupt/future schema must stay rejected and never be overwritten on boot.
	corruptDir := t.TempDir()
	st, err := Open(corruptDir, apiperformance.HardLimits())
	if err != nil {
		t.Fatal(err)
	}
	_, rev, _, _, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	futurePayload := []byte(`{"schema":999}`)
	if _, _, err = st.Write(rev, futurePayload); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	bad := apiperformance.New(apiperformance.Options{Dir: corruptDir, OpenStore: Open})
	vBad, err := bad.Query(context.Background(), 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	closeRuntime(t, bad)
	if vBad.StorageState != "unavailable" || vBad.StoreFailures != 1 {
		t.Fatalf("corrupt schema was not reported unavailable: %+v", vBad)
	}
	check, err := Open(corruptDir, apiperformance.HardLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	got, _, _, _, err := check.Load()
	if err != nil || !bytes.Equal(got, futurePayload) {
		t.Fatalf("corrupt schema payload was overwritten: %q %v", got, err)
	}
}
