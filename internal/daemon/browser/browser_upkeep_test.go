package browser

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/browserlaunch"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
)

func TestBrowserTabUsageDropsTabsFromAnExitedTestChrome(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("this proof requires the Chrome profile lock used on macOS and Linux")
	}
	for _, locked := range []bool{false, true} {
		name := "exited"
		if locked {
			name = "profile_locked"
		}
		t.Run(name, func(t *testing.T) {
			s := newTestBrowser(t)
			state := []byte(`{"mode":"isolated","owner":{"41":"previous-session"},"current":{"previous-session":41},"person":[],"muted":[]}`)
			if err := os.WriteFile(filepath.Join(s.cfg.Dir, browserbridge.TabsFile), state, 0600); err != nil {
				t.Fatal(err)
			}
			if locked {
				dir := browserlaunch.ProfileDir(s.cfg.Dir)
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "SingletonLock"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			usualProfile := filepath.Join(s.cfg.Dir, "browser-profiles", "user_chrome")
			if err := os.MkdirAll(usualProfile, 0700); err != nil {
				t.Fatal(err)
			}
			usualState := []byte(`{"mode":"user_chrome","owner":{"41":"other-session"},"current":{"other-session":41},"person":[],"muted":[]}`)
			if err := os.WriteFile(filepath.Join(usualProfile, browserbridge.TabsFile), usualState, 0600); err != nil {
				t.Fatal(err)
			}
			if count, _ := s.Profiles().OpenTabUsage(); count != 2 {
				t.Fatalf("fixture open tab count: %d", count)
			}
			s.refreshBrowserTabs(t.Context())
			want := 1
			if locked {
				want = 2
			}
			if count, _ := s.Profiles().OpenTabUsage(); count != want {
				t.Fatalf("count after Chrome inventory refresh: %d, want %d", count, want)
			}
		})
	}
}
