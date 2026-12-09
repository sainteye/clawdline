package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
	"github.com/sainteye/clawdline/internal/productcopy"

	"github.com/google/uuid"
)

func TestResourceAdmissionHTTPAllowsOverTargetStorageDuringCacheMaintenance(t *testing.T) {
	s := intOrchServer(t)
	h := s.Handler()
	_, machine := intOrchTokens(t, s)
	s.broker.Ledger.Resources.AsyncAdmission = false
	ctx := context.Background()
	service := s.broker.Ledger.Resources.Managed
	service.FreeSpace = func() (int64, error) { return 1 << 40, nil }
	service.Uses = func(context.Context, taskresource.Resource) string { return "absent" }
	project, output := t.TempDir(), t.TempDir()
	completedAt := time.Now().Add(-25 * time.Hour).Unix()
	if err := os.WriteFile(filepath.Join(output, "result.txt"), []byte("retained result"), 0o600); err != nil {
		t.Fatal(err)
	}
	service.Owner = func(_ context.Context, kind, id string) (taskresources.OwnerState, error) {
		return taskresources.OwnerState{
			Owner:    taskresource.Owner{Kind: kind, ID: id, Project: project},
			Complete: true, CompletedAt: completedAt,
			Presence: "absent", UsePresence: "absent", OutputsSaved: true,
			OutputRoot: output, EvidenceDigest: "fixture result",
		}, nil
	}
	scope := taskresources.Scope{Actor: "daemon", AllProjects: true, Inspect: true, Publish: true}
	var cached taskresource.Resource
	var entry string
	if err := service.UseSharedGo(ctx, scope, project, func(r taskresource.Resource, path string) error {
		cached = r
		prefix := filepath.Join(path, "aa")
		if err := os.Mkdir(prefix, 0o700); err != nil {
			return err
		}
		entry = filepath.Join(prefix, strings.Repeat("a", 64)+"-a")
		return os.WriteFile(entry, []byte("rebuildable Go cache entry"), 0o600)
	}); err != nil {
		t.Fatal(err)
	}

	var sweeping atomic.Bool
	var sweeps atomic.Int32
	service.OtherUsage = func(c context.Context) (taskresource.Usage, error) {
		if !sweeping.CompareAndSwap(false, true) {
			return taskresource.Usage{Known: true}, nil
		}
		defer sweeping.Store(false)
		for range 3 {
			if _, _, err := s.broker.ResourceService().Sweep(c, ""); err != nil {
				return taskresource.Usage{}, err
			}
			sweeps.Add(1)
		}
		return taskresource.Usage{
			Known:        true,
			CacheTotal:   taskresource.CacheTotalBytesLimit + 1,
			ScratchTotal: taskresource.ScratchTotalBytesLimit + 1,
		}, nil
	}

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Host = "127.0.0.1:7757"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Clawdline-Orchestrator", machine)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := post("/v1/orchestrator/resources/admit", "{}")
	if rec.Code != 200 {
		t.Fatalf("admission after %d completed sweeps: HTTP %d %s", sweeps.Load(), rec.Code, rec.Body)
	}
	usage := service.Usage()
	if sweeps.Load() != 3 || !usage.Known || usage.ScratchTotal != taskresource.ScratchTotalBytesLimit+1 || usage.CacheTotal <= taskresource.CacheTotalBytesLimit {
		t.Fatalf("expected one scan reporting over-target totals and three overlapping sweeps, got %d sweeps and %+v", sweeps.Load(), usage)
	}

	// The dev installer submits the same compile lease identity until storage
	// preparation has a durable outcome. Even another sweep before the lease
	// poll must leave the prepared admission usable.
	s.broker.Ledger.Resources.AsyncAdmission = true
	id := uuid.NewString()
	leaseBody := `{"resource":"heavy_compile","request_id":"` + id + `","holder":"dev-install fixture"}`
	rec = post("/v1/orchestrator/leases", leaseBody)
	var lease contract.LeaseReply
	if err := json.Unmarshal(rec.Body.Bytes(), &lease); err != nil || rec.Code != 200 || lease.State != "queued" {
		t.Fatal(rec.Code, rec.Body, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		events, err := s.broker.Ledger.Store.Events.LatestEvents(ctx, "resource.preparation.finished", []string{id})
		if err != nil {
			t.Fatal(err)
		}
		if len(events) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("dev-install lease did not finish storage preparation")
		}
		time.Sleep(time.Millisecond)
	}
	sweeping.Store(true)
	if _, _, err := s.broker.ResourceService().Sweep(ctx, ""); err != nil {
		t.Fatal(err)
	}
	sweeping.Store(false)
	rec = post("/v1/orchestrator/leases", leaseBody)
	if err := json.Unmarshal(rec.Body.Bytes(), &lease); err != nil || rec.Code != 200 || lease.State != "granted" || sweeps.Load() != 6 {
		t.Fatalf("dev-install lease after %d overlapping sweeps: HTTP %d %s, decode %v", sweeps.Load(), rec.Code, rec.Body, err)
	}
	post("/v1/orchestrator/leases/release", `{"resource":"heavy_compile","request_id":"`+id+`"}`)

	resource, err := usagestore.NewResource(s.broker.Ledger.Store.Events.(*store.Store).DB()).TaskResource(ctx, cached.ID)
	if err != nil || resource.Manifest == "" || resource.LastExecution != "" {
		t.Fatal("a within-budget cache should be sealed without starting a cleanup intent", resource, err)
	}
	if _, err := os.Stat(entry); err != nil {
		t.Fatal("within-budget cache data changed", err)
	}
}

func TestResourceFailureHTTPDistinguishesLeaseAdmitCancellationAndMissingRecord(t *testing.T) {
	for _, kind := range []string{"lease", "admit", "canceled admit", "churning admit", "missing"} {
		t.Run(kind, func(t *testing.T) {
			s := intOrchServer(t)
			h := s.Handler()
			_, machine := intOrchTokens(t, s)
			s.broker.Ledger.Resources.AsyncAdmission = false
			const secretData = "private database query contents"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			service := s.broker.Ledger.Resources.Managed
			owner := taskresource.Owner{Kind: "task", ID: uuid.NewString(), Project: t.TempDir()}
			service.Owner = func(context.Context, string, string) (taskresources.OwnerState, error) {
				return taskresources.OwnerState{Owner: owner}, nil
			}
			service.FreeSpace = func() (int64, error) { return 1 << 40, nil }
			scans := 0
			s.broker.Ledger.Resources.Managed.OtherUsage = func(c context.Context) (taskresource.Usage, error) {
				scans++
				if kind == "canceled admit" {
					cancel()
					return taskresource.Usage{}, c.Err()
				}
				if kind == "churning admit" {
					_, err := service.Allocate(c, taskresources.Scope{Actor: "daemon", AllProjects: true, Publish: true}, owner.Kind, owner.ID, taskresource.Cache)
					return taskresource.Usage{Known: true}, err
				}
				return taskresource.Usage{}, errors.New(secretData)
			}
			id := uuid.NewString()
			path := "/v1/orchestrator/resources/admit"
			body := map[string]any{}
			if kind == "lease" {
				path = "/v1/orchestrator/leases"
				body = map[string]any{"request_id": id, "resource": "heavy_compile", "holder": "fixture build"}
			}
			if kind == "missing" {
				path = "/v1/orchestrator/resources/plan"
				body = map[string]any{"resources": []string{id}}
			}
			raw, _ := json.Marshal(body)
			r := httptest.NewRequest("POST", path, strings.NewReader(string(raw))).WithContext(ctx)
			r.Host = "127.0.0.1:7757"
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-Clawdline-Orchestrator", machine)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			var response struct {
				Error struct {
					Code       string                   `json:"code"`
					Diagnostic taskresources.Diagnostic `json:"resource_diagnostic"`
					Recorded   bool                     `json:"resource_diagnostic_recorded"`
					RetryAfter int                      `json:"retry_after"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatal(rec.Code, rec.Body, err)
			}
			d := response.Error.Diagnostic
			var scalar map[string]map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &scalar); err != nil || scalar["error"]["phase"] != d.Phase || scalar["error"]["caller"] != d.Caller {
				t.Fatal("CLI scalar correlation lost", rec.Body)
			}
			want := "resource_legacy_measurement_unknown"
			if kind == "missing" {
				want = "resource_not_found"
			}
			if kind == "canceled admit" {
				want = "resource_measurement_interrupted"
			}
			if kind == "churning admit" {
				want = "resource_measurement_changed"
			}
			if rec.Code < 400 || response.Error.Code != want || d.Code != want || strings.Contains(rec.Body.String(), secretData) {
				t.Fatal(rec.Code, rec.Body)
			}
			switch kind {
			case "missing":
				if d.Phase != "resource.lookup" || d.ResourceID != id || d.Cause != "not_found" {
					t.Fatal(d)
				}
			case "churning admit":
				if rec.Code != 503 || scans != taskresource.AdmissionMeasurementAttemptsLimit || d.Phase != "measure.revision" || d.Cause != "revision_changed" || !response.Error.Recorded || service.Usage().Known {
					t.Fatalf("expected bounded concurrent-change failure, got HTTP %d, %d scans, %+v", rec.Code, scans, d)
				}
				if response.Error.RetryAfter != taskresource.MeasurementRetrySecondsLimit || rec.Header().Get("Retry-After") != strconv.Itoa(taskresource.MeasurementRetrySecondsLimit) {
					t.Errorf("direct admission retry_after=%d Retry-After=%q", response.Error.RetryAfter, rec.Header().Get("Retry-After"))
				}
			default:
				if d.Phase != "measure.legacy" || d.ResourceID != "" || !response.Error.Recorded {
					t.Fatal("refusal correlation or receipt lost", d, response.Error.Recorded)
				}
				if scans != 1 {
					t.Fatalf("read failure attempted %d measurements, want one", scans)
				}
				if kind == "canceled admit" && (d.Cause != "canceled" || d.ContextState != "canceled") {
					t.Fatal(d)
				}
			}
			if kind == "lease" {
				if d.Caller != "heavy.acquire" || d.CallerID != id || !d.HasDeadline {
					t.Fatal(d)
				}
				views, err := s.broker.Coordination.Leases(context.Background())
				if err != nil || len(views) != 0 {
					t.Fatal("refused lease was acquired", views, err)
				}
			} else if kind != "missing" && (d.Caller != "resources.admit" || d.CallerID != "" || d.HasDeadline) {
				t.Fatal(d)
			}
		})
	}
}

func TestCompileHTTPReturnsQueuedWhileDiskPreparationContinues(t *testing.T) {
	s := intOrchServer(t)
	h := s.Handler()
	_, machine := intOrchTokens(t, s)
	s.broker.Ledger.Resources.AsyncAdmission = false
	s.broker.Ledger.Resources.AsyncAdmission = true
	s.broker.Ledger.Resources.Managed.FreeSpace = func() (int64, error) { return 1 << 40, nil }
	release := make(chan struct{})
	released := false
	s.broker.Ledger.Resources.Managed.OtherUsage = func(c context.Context) (taskresource.Usage, error) {
		select {
		case <-release:
			return taskresource.Usage{Known: true}, nil
		case <-c.Done():
			return taskresource.Usage{}, c.Err()
		}
	}
	server := httptest.NewServer(h)
	defer server.Close()
	id := uuid.NewString()
	defer func() {
		if !released {
			close(release)
		}
	}()
	post := func(path, body string) *http.Response {
		t.Helper()
		r, _ := http.NewRequest("POST", server.URL+path, strings.NewReader(body))
		r.Header.Set("X-Clawdline-Orchestrator", machine)
		r.Header.Set("Content-Type", "application/json")
		r.Host = "127.0.0.1:7757"
		client := &http.Client{Timeout: time.Second}
		out, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	begin := time.Now()
	resp := post("/v1/orchestrator/leases", `{"resource":"heavy_compile","request_id":"`+id+`","holder":"synthetic HTTP preparation"}`)
	var a contract.LeaseReply
	err := json.NewDecoder(resp.Body).Decode(&a)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || a.State != "queued" || a.HoldReason != "storage_preparing" {
		t.Fatal(a, resp.StatusCode, err)
	}
	t.Logf("queued HTTP response in %s while storage is blocked (client deadline 1s)", time.Since(begin))
	// Cross the client's deadline with preparation still blocked. Closing that
	// HTTP response must not cancel the durable waiter or background work.
	time.Sleep(1100 * time.Millisecond)
	close(release)
	released = true
	deadline := time.Now().Add(3 * time.Second)
	for {
		events, err := s.broker.Ledger.Store.Events.LatestEvents(context.Background(), "resource.preparation.finished", []string{id})
		if err != nil {
			t.Fatal(err)
		}
		if len(events) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("request cancellation stopped accepted preparation")
		}
		time.Sleep(time.Millisecond)
	}
	resp = post("/v1/orchestrator/leases", `{"resource":"heavy_compile","request_id":"`+id+`","holder":"synthetic HTTP preparation"}`)
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil || a.State != "granted" {
		t.Fatal(a, err)
	}
	t.Logf("prepared and granted after %s with the same request identity", time.Since(begin))
	resp = post("/v1/orchestrator/leases/release", `{"resource":"heavy_compile","request_id":"`+id+`"}`)
	resp.Body.Close()
}

func TestCompileHTTPRepreparesAfterMeasurementChanged(t *testing.T) {
	s := intOrchServer(t)
	h := s.Handler()
	_, machine := intOrchTokens(t, s)
	s.broker.Ledger.Resources.AsyncAdmission = false
	s.broker.Ledger.Resources.AsyncAdmission = true
	service := s.broker.Ledger.Resources.Managed
	service.FreeSpace = func() (int64, error) { return 1 << 40, nil }
	owner := taskresource.Owner{Kind: "task", ID: uuid.NewString(), Project: t.TempDir()}
	service.Owner = func(context.Context, string, string) (taskresources.OwnerState, error) {
		return taskresources.OwnerState{Owner: owner}, nil
	}
	var scans atomic.Int32
	service.OtherUsage = func(ctx context.Context) (taskresource.Usage, error) {
		if scans.Add(1) <= taskresource.AdmissionMeasurementAttemptsLimit {
			_, err := service.Allocate(ctx, taskresources.Scope{Actor: "daemon", AllProjects: true, Publish: true}, owner.Kind, owner.ID, taskresource.Cache)
			return taskresource.Usage{Known: true}, err
		}
		return taskresource.Usage{Known: true}, nil
	}
	id := uuid.NewString()
	poll := func() (*httptest.ResponseRecorder, contract.LeaseReply) {
		req := httptest.NewRequest("POST", "/v1/orchestrator/leases",
			strings.NewReader(`{"resource":"heavy_compile","request_id":"`+id+`","holder":"synthetic revision change"}`))
		req.Host = "127.0.0.1:7757"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Clawdline-Orchestrator", machine)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var lease contract.LeaseReply
		if err := json.Unmarshal(rec.Body.Bytes(), &lease); err != nil {
			t.Fatal(err)
		}
		return rec, lease
	}
	pollUntilSettled := func() *httptest.ResponseRecorder {
		deadline := time.Now().Add(3 * time.Second)
		for {
			rec, lease := poll()
			if rec.Code != 200 || lease.State != "queued" {
				return rec
			}
			if time.Now().After(deadline) {
				t.Fatal("compile request did not settle", rec.Body)
			}
			time.Sleep(time.Millisecond)
		}
	}
	if rec, lease := poll(); rec.Code != 200 || lease.State != "queued" {
		t.Fatal(rec.Code, rec.Body)
	}
	rec := pollUntilSettled()
	var refusal struct {
		Error struct {
			Code       string `json:"code"`
			Message    string `json:"message"`
			DetailKey  string `json:"detail_key"`
			RetryAfter int    `json:"retry_after"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil || rec.Code != 503 || refusal.Error.Code != "resource_measurement_changed" {
		t.Fatal(rec.Code, rec.Body, err)
	}
	retryAfter := taskresource.MeasurementRetrySecondsLimit
	if refusal.Error.RetryAfter != retryAfter || rec.Header().Get("Retry-After") != strconv.Itoa(retryAfter) {
		t.Errorf("transient refusal lacks retry interval: header %q, body %s", rec.Header().Get("Retry-After"), rec.Body)
	}
	if detail := productcopy.HTTPRefusalText("zh-TW", refusal.Error.DetailKey, refusal.Error.Message); detail != "量測途中儲存資料有變動，請稍後重試。" {
		t.Errorf("Traditional Chinese detail = %q", detail)
	}
	events, err := s.broker.Ledger.Store.Events.LatestEvents(context.Background(), "resource.preparation.finished", []string{id})
	if err != nil || len(events) != 0 {
		t.Errorf("transient refusal was stored as a finished preparation: %d receipts, %v", len(events), err)
	}
	views, err := s.broker.Coordination.Leases(context.Background())
	if err != nil || len(views) != 1 || views[0].Holder != nil || len(views[0].Queue) != 1 || views[0].Queue[0].RequestID != id {
		t.Errorf("transient refusal lost the original waiter: %+v, %v", views, err)
	}
	if rec, lease := poll(); rec.Code != 200 || lease.State != "queued" {
		t.Fatalf("same request failed to restart measurement: HTTP %d %s", rec.Code, rec.Body)
	}
	rec = pollUntilSettled()
	var lease contract.LeaseReply
	if err := json.Unmarshal(rec.Body.Bytes(), &lease); err != nil || rec.Code != 200 || lease.State != "granted" || scans.Load() != taskresource.AdmissionMeasurementAttemptsLimit+1 {
		t.Fatalf("same request after recovery: HTTP %d %s, %d scans, %v", rec.Code, rec.Body, scans.Load(), err)
	}
}
