package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	psync "github.com/sainteye/clawdline/internal/adapters/projectsync"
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
}

func TestProjectLinksAdapterReadDeploySetupMapsEveryStatus(t *testing.T) {
	adapter := newProjectLinksAdapter()
	cwd := t.TempDir()
	const now = 1_700_000_000.0

	cases := []struct {
		name         string
		body         string // empty string => no file written
		wantSetup    contract.ProjectDeploySetup
		wantActivity contract.ProjectDeployActivity
	}{
		{
			name:         "missing file",
			body:         "",
			wantSetup:    contract.ProjectDeploySetupMissing,
			wantActivity: contract.ProjectDeployActivityUnknown,
		},
		{
			name:         "running",
			body:         `{"state":"running","url":"https://example.com/run/1","updated_at":1700000000}`,
			wantSetup:    contract.ProjectDeploySetupReady,
			wantActivity: contract.ProjectDeployActivityRunning,
		},
		{
			name:         "succeeded",
			body:         `{"state":"ok","url":"https://example.com/run/2","updated_at":1700000000}`,
			wantSetup:    contract.ProjectDeploySetupReady,
			wantActivity: contract.ProjectDeployActivitySucceeded,
		},
		{
			name:         "failed",
			body:         `{"state":"fail","url":"https://example.com/run/3","updated_at":1700000000}`,
			wantSetup:    contract.ProjectDeploySetupReady,
			wantActivity: contract.ProjectDeployActivityFailed,
		},
		{
			name:         "state not drawn is idle",
			body:         `{"state":"idle","url":"https://example.com/run/4","updated_at":1700000000}`,
			wantSetup:    contract.ProjectDeploySetupReady,
			wantActivity: contract.ProjectDeployActivityIdle,
		},
		{
			name:         "unreadable json needs attention",
			body:         `{not valid json`,
			wantSetup:    contract.ProjectDeploySetupAttention,
			wantActivity: contract.ProjectDeployActivityUnknown,
		},
		{
			name:         "missing url needs attention",
			body:         `{"state":"ok","updated_at":1700000000}`,
			wantSetup:    contract.ProjectDeploySetupAttention,
			wantActivity: contract.ProjectDeployActivityUnknown,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			statusDir := t.TempDir()
			if tc.body != "" {
				if err := os.WriteFile(filepath.Join(statusDir, "ghrun-demo.json"), []byte(tc.body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			gotSetup, gotActivity := adapter.ReadDeploySetup(statusDir, cwd, "demo", now)
			if gotSetup != tc.wantSetup || gotActivity != tc.wantActivity {
				t.Fatalf("ReadDeploySetup = (%s, %s), want (%s, %s)", gotSetup, gotActivity, tc.wantSetup, tc.wantActivity)
			}
		})
	}
}

func TestProjectSyncErrorMappingPreservesVerbatimMessage(t *testing.T) {
	cases := []struct {
		name   string
		source error
		target error
	}{
		{"not offered", psync.ErrNotOffered, httptransport.ErrProjectSyncNotOffered},
		{"source mismatch", psync.ErrSourceMismatch, httptransport.ErrProjectSyncSourceMismatch},
		{"clone target", psync.ErrCloneTarget, httptransport.ErrProjectSyncCloneTarget},
		{"clone busy", psync.ErrCloneBusy, httptransport.ErrProjectSyncCloneBusy},
		{"invalid", psync.ErrInvalid, httptransport.ErrProjectSyncInvalid},
		{"no clone root", psync.ErrNoCloneRoot, httptransport.ErrProjectSyncNoCloneRoot},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Bare sentinel keeps exact text (crucial for clone_root_unavailable translation key lookup).
			got := mapProjectSyncError(tc.source)
			if !errors.Is(got, tc.target) || !errors.Is(got, tc.source) {
				t.Fatalf("mapped sentinel did not match both sentinels: %v", got)
			}
			if got.Error() != tc.source.Error() {
				t.Fatalf("Error() = %q, want verbatim %q", got.Error(), tc.source.Error())
			}

			// Wrapped sentinel keeps exact wrapped text without duplicating the sentinel prefix.
			wrapped := fmt.Errorf("%w: extra detail", tc.source)
			gotWrapped := mapProjectSyncError(wrapped)
			if !errors.Is(gotWrapped, tc.target) || !errors.Is(gotWrapped, tc.source) {
				t.Fatalf("mapped wrapped error did not match both sentinels: %v", gotWrapped)
			}
			if gotWrapped.Error() != wrapped.Error() {
				t.Fatalf("wrapped Error() = %q, want verbatim %q", gotWrapped.Error(), wrapped.Error())
			}
		})
	}

	other := errors.New("unrelated failure")
	if got := mapProjectSyncError(other); got != other {
		t.Fatalf("unrelated error should pass through unchanged, got %v", got)
	}
	if got := mapProjectSyncError(nil); got != nil {
		t.Fatalf("nil error should remain nil, got %v", got)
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
	if err.Error() != psync.ErrNotOffered.Error() {
		t.Fatalf("Entry error = %q, want verbatim %q", err.Error(), psync.ErrNotOffered.Error())
	}
}
