package daemon

import ()

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func TestDaemonCloudCapacityMatchesSnapshot(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "transport", "http", "testdata", "capacity_measures.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	type shape struct {
		Name  string
		Known bool
		Note  bool
	}
	var snapshot []shape
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	want := make(map[string]shape)
	for _, row := range snapshot {
		if capacity.AreaOf(row.Name) == "cloud" {
			want[row.Name] = row
		}
	}
	for _, entry := range capacity.Register() {
		if capacity.AreaOf(entry.Name) == "cloud" {
			if _, ok := want[entry.Name]; !ok {
				t.Errorf("cloud row %s is missing from the snapshot", entry.Name)
			}
		}
	}
	cfg := config.Config{Dir: t.TempDir(), Host: "127.0.0.1", Port: 7757}
	server, cloud, err := NewWithCloud(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Store(server).Close() })
	t.Cleanup(func() { _ = server.Close() })
	for name := range cloud.CapacityMeasures() {
		if _, ok := want[name]; !ok {
			t.Errorf("Cloud measures %s outside the Cloud snapshot", name)
		}
	}
	local, _, err := server.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	server.StartCapacity(ctx)
	var panel contract.CapacityPanel
	clock := time.NewTicker(10 * time.Millisecond)
	defer clock.Stop()
	for panel.Capacity.Beat.Passes == 0 {
		request := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:7757/v1/capacity", nil)
		request.Header.Set("Authorization", "Bearer "+local)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("capacity HTTP %d: %s", recorder.Code, recorder.Body)
		}
		panel = contract.CapacityPanel{}
		if err := json.Unmarshal(recorder.Body.Bytes(), &panel); err != nil {
			t.Fatal(err)
		}
		if panel.Capacity.Beat.Passes > 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("no capacity pass finished")
		case <-clock.C:
		}
	}
	for _, row := range panel.Capacity.Entries {
		if expected, ok := want[row.Name]; ok {
			if got := (shape{Name: row.Name, Known: row.Used != nil && row.Error == "", Note: row.Note != ""}); got != expected {
				t.Errorf("%s measured %+v, want %+v (error %q)", row.Name, got, expected, row.Error)
			}
			delete(want, row.Name)
		}
	}
	for name := range want {
		t.Errorf("mounted capacity panel omitted %s", name)
	}
}
