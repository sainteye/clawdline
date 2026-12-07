//go:build darwin || linux

package antigravity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/antigravityproject"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/config"
)

func TestAntigravityProjectConsentOwnerStopsWithoutPublishingPermission(t *testing.T) {
	s, project, catalog := projectConsentService(t)
	if _, err := s.antigravityProjectRoot(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := s.StartAntigravityProjectConsent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	owner := s.antigravityProjectOwner.Load()
	if owner == nil {
		t.Fatal("owner not published")
	}
	if s.antigravityPolicyInputs.Load() != nil {
		t.Fatal("consent startup enabled native permission inputs")
	}
	if _, err := owner.Preview(ctx, project); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartAntigravityProjectConsent(ctx); err != antigravityproject.Changed {
		t.Fatal("duplicate owner", err)
	}
	if _, err := s.antigravityProjectRoot(ctx, filepath.Dir(project)); err != antigravityproject.Unverified {
		t.Fatal("unknown path borrowed Project", err)
	}
	delete(catalog, project)
	if _, err := owner.Preview(ctx, project); err != antigravityproject.Unverified {
		t.Fatal("removed catalog membership remained authorized", err)
	}
	catalog[project] = true
	cancel()
	if _, err := owner.Preview(context.Background(), project); err != antigravityproject.Unverified {
		t.Fatal("cancelled owner still resolves Project", err)
	}
	stop()
	stop()
	if s.antigravityProjectOwner.Load() != nil {
		t.Fatal("stopped owner retained")
	}
	stopAgain, err := s.StartAntigravityProjectConsent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stopAgain()
	if _, err := owner.Preview(context.Background(), project); err != antigravityproject.Unverified {
		t.Fatal("old owner borrowed restart", err)
	}
	if s.antigravityPolicyInputs.Load() != nil {
		t.Fatal("restart enabled native permission inputs")
	}
}
func TestAntigravityProjectConsentOwnerCancelledBeforeStartup(t *testing.T) {
	s, _, _ := projectConsentService(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if stop, err := s.StartAntigravityProjectConsent(ctx); stop != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("stop registered=%t error=%v", stop != nil, err)
	}
	if s.antigravityProjectOwner.Load() != nil {
		t.Fatal("cancelled startup published owner")
	}
}

func projectConsentService(t *testing.T) (*Service, string, map[string]bool) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "state")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	catalog := map[string]bool{project: true}
	s := New(config.Config{Dir: dir}, nil)
	s.BindRuntime(Runtime{Store: st, RegisteredProject: func(_ context.Context, path string) bool { return catalog[path] }})
	return s, project, catalog
}
