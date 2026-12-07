package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestProjectLinksAdapterReadsAndTracksCapacity(t *testing.T) {
	adapter := newProjectLinksAdapter()
	dir := t.TempDir()
	devstackJSON := `{"version":1,"name":"demo","processes":[{"name":"web","port":3000,"url":"http://127.0.0.1:3000/"}]}`
	if err := os.WriteFile(filepath.Join(dir, ".devstack.json"), []byte(devstackJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	reading, at := adapter.Get(context.Background(), dir)
	if at.IsZero() {
		t.Fatal("expected non-zero observation time")
	}
	if len(reading.Links) == 0 {
		t.Fatal("expected at least one link from .devstack.json")
	}
	capReading := adapter.Reading()
	if !capReading.Known || capReading.Used < 1 {
		t.Fatalf("expected cache capacity reading >= 1, got %+v", capReading)
	}
	setup, activity := adapter.ReadDeploySetup(t.TempDir(), dir, "missing", 100)
	if setup != contract.ProjectDeploySetupMissing || activity != contract.ProjectDeployActivityUnknown {
		t.Fatalf("unexpected empty deploy status: setup=%s activity=%s", setup, activity)
	}
}

func TestProjectSyncFactoryTranslatesNotOffered(t *testing.T) {
	factory := newProjectSyncFactory()
	port := factory(httptransport.ProjectSyncDeps{
		Checkouts: func(context.Context) []httptransport.ProjectSyncCheckout { return nil },
	})
	manifest := port.Manifest(context.Background())
	if len(manifest.Projects) != 0 {
		t.Fatalf("expected empty manifest, got %d projects", len(manifest.Projects))
	}
	_, err := port.Entry(context.Background(), "github.com/example/missing")
	if !errors.Is(err, httptransport.ErrProjectSyncNotOffered) {
		t.Fatalf("expected ErrProjectSyncNotOffered, got %v", err)
	}
}
