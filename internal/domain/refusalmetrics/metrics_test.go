package refusalmetrics

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type memoryRefusalStore struct {
	mu       sync.Mutex
	events   []Event
	flushErr error
	closed   bool
}

func (m *memoryRefusalStore) open(string, map[string]int64) (Store, error) {
	return m, nil
}

func (m *memoryRefusalStore) Counts(context.Context) (StoreCounts, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return StoreCounts{
		BucketRows: int64(len(m.events)),
		RecentRows: int64(len(m.events)),
		StoreBytes: int64(len(m.events) * 64),
	}, nil
}

func (m *memoryRefusalStore) Flush(_ context.Context, batch []Event, _ int64) (StoreCounts, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.flushErr != nil {
		return StoreCounts{}, m.flushErr
	}
	m.events = append(m.events, batch...)
	return StoreCounts{
		BucketRows: int64(len(m.events)),
		RecentRows: int64(len(m.events)),
		StoreBytes: int64(len(m.events) * 64),
	}, nil
}

func (m *memoryRefusalStore) Query(_ context.Context, f Filter, startHourMS, endHourMS int64, _ int) (QueryResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	res := QueryResult{
		Totals: Totals{
			BySource: map[string]int64{SourceHTTP: 0, SourceBotTool: 0, SourceCloud: 0},
		},
	}
	for _, e := range m.events {
		h := HourFloorMS(e.At.UnixMilli())
		if h < startHourMS || h > endHourMS {
			continue
		}
		if f.Source != "" && e.Source != f.Source {
			continue
		}
		if f.Kind != "" && e.Kind != f.Kind {
			continue
		}
		res.Totals.Total++
		res.Totals.BySource[e.Source]++
		if e.Kind == KindPermissionDenied {
			res.Totals.PermissionDenied++
		} else {
			res.Totals.Error++
		}
		res.Recent = append(res.Recent, RecentRow{
			AtMS:    e.At.UnixMilli(),
			Source:  e.Source,
			Kind:    e.Kind,
			Status:  e.Status,
			Code:    e.Code,
			Target:  e.Target,
			Caller:  e.Caller,
			Rule:    e.Rule,
			Subject: e.Subject,
		})
	}
	return res, nil
}

func (m *memoryRefusalStore) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

func TestClassifyKind(t *testing.T) {
	if got := ClassifyKind(SourceHTTP, 403, "something_custom"); got != KindPermissionDenied {
		t.Fatalf("403 must be permission_denied, got %s", got)
	}
	if got := ClassifyKind(SourceHTTP, 401, "unauthorized"); got != KindPermissionDenied {
		t.Fatalf("401 must be permission_denied, got %s", got)
	}
	if got := ClassifyKind(SourceBotTool, 0, "pa_scope_denied"); got != KindPermissionDenied {
		t.Fatalf("pa_scope_denied must be permission_denied, got %s", got)
	}
	if got := ClassifyKind(SourceBotTool, 0, "pa_invalid"); got != KindError {
		t.Fatalf("pa_invalid must be error, got %s", got)
	}
	if got := ClassifyKind(SourceCloud, 403, "read_only_channel"); got != KindPermissionDenied {
		t.Fatalf("read_only_channel must be permission_denied, got %s", got)
	}
	if got := ClassifyKind(SourceHTTP, 500, "internal"); got != KindError {
		t.Fatalf("500 internal must be error, got %s", got)
	}
}

func TestRuntimeNormalizesFlushesAndAnswersQueriesViaStorePort(t *testing.T) {
	mem := &memoryRefusalStore{}
	now := time.Date(2026, 12, 1, 12, 30, 0, 0, time.UTC)
	rt := New(Options{
		Dir:       "/synthetic/refusals",
		Build:     "domain-unit",
		Now:       func() time.Time { return now },
		OpenStore: mem.open,
	})

	rt.Record(Event{
		At:     now.Add(-5 * time.Minute),
		Source: "unknown_source",
		Status: 403,
		Code:   "",
		Target: "",
		Caller: "",
	})
	rt.Record(Event{
		At:      now.Add(-2 * time.Minute),
		Source:  SourceBotTool,
		Code:    "pa_invalid",
		Target:  "message_work",
		Caller:  "bot",
		Subject: "bot-atlas",
	})

	sum, err := rt.Query(context.Background(), Filter{Hours: 24})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if sum.Build != "domain-unit" || sum.StorageState != "ok" || sum.Totals.Total != 2 || sum.Totals.PermissionDenied != 1 || sum.Totals.Error != 1 {
		t.Fatalf("unexpected summary: %+v", sum)
	}
	if len(sum.Recent) != 2 || sum.Recent[0].Code != "http_403" || sum.Recent[0].Target != "(unknown)" || sum.Recent[0].Caller != "anonymous" {
		t.Fatalf("normalization failed: %+v", sum.Recent)
	}
	if _, err := rt.Query(context.Background(), Filter{Hours: 2}); !errors.Is(err, ErrQuery) {
		t.Fatalf("expected ErrQuery for invalid hours, got %v", err)
	}
	if err := rt.Close(context.Background()); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if !mem.closed {
		t.Fatal("Close did not close underlying Store")
	}
}

func TestRuntimeDegradesAndRecoversWithoutStoreOpener(t *testing.T) {
	noStore := New(Options{Dir: "/synthetic/none"})
	defer noStore.Close(context.Background())
	if _, err := noStore.Query(context.Background(), Filter{Hours: 24}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable without OpenStore, got %v", err)
	}

	mem := &memoryRefusalStore{flushErr: errors.New("write failed")}
	rt := New(Options{Dir: "/synthetic/degraded", OpenStore: mem.open})
	defer rt.Close(context.Background())
	rt.Record(Event{Source: SourceHTTP, Status: 500, Code: "boom", Target: "GET /v1/x"})
	sum, err := rt.Query(context.Background(), Filter{Hours: 24})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if sum.StorageState != "degraded" || sum.StoreFailures != 1 {
		t.Fatalf("expected degraded state with 1 failure, got %+v", sum)
	}
}
