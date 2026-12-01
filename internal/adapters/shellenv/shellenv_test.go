//go:build darwin || linux

package shellenv

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/terminal/owned"
	"github.com/sainteye/clawdline/internal/app/ports"
)

func testResolver(t *testing.T, shell string) (*Resolver, string) {
	t.Helper()
	home := t.TempDir()
	env := map[string]string{"HOME": home, "USER": "fixture", "LOGNAME": "fixture", "SHELL": shell, "PATH": "/usr/bin:/bin"}
	return New(owned.Machine{
		Getenv: func(k string) string { return env[k] },
		Shells: func() ([]byte, error) { return []byte(shell + "\n"), nil },
	}), home
}

func writeFixture(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func TestZshToolPathRefreshesWhenRCChanges(t *testing.T) {
	shell, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh is not installed")
	}
	r, home := testResolver(t, shell)
	config := filepath.Join(home, "dotfiles")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(home, ".zshenv"), "export ZDOTDIR="+config+"\n", 0600)
	rc := filepath.Join(config, ".zshrc")
	mark := filepath.Join(home, "ran")
	profile := "echo welcome; echo ran >> " + mark + "; export PATH="
	writeFixture(t, rc, profile+"/first/bin:/usr/bin:/bin\n", 0600)
	got := r.Path(t.Context())
	if got != "/first/bin:/usr/bin:/bin" || r.Observe().State != ports.BotShellReady {
		t.Fatalf("unexpected path or state from zsh startup: state %s", r.Observe().State)
	}
	if r.Path(t.Context()) != got {
		t.Fatal("unchanged startup files missed the cache")
	}
	writeFixture(t, rc, profile+"/second/toolchain/bin:/usr/bin:/bin\n", 0600)
	if r.Path(t.Context()) != "/second/toolchain/bin:/usr/bin:/bin" {
		t.Fatal("editing the effective .zshrc did not refresh PATH")
	}
	calls, err := os.ReadFile(mark)
	if err != nil || string(calls) != "ran\nran\n" {
		t.Fatalf("startup ran a different number of times: %q, %v", calls, err)
	}
}

func TestShellProbeFailuresLeaveFallbackAvailable(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		want       ports.BotShellState
	}{
		{"timeout", "/bin/sleep 10 & wait", ports.BotShellTimeout},
		{"nonzero exit", "echo ignored; exit 41", ports.BotShellExitFailed},
		{"garbled output", "echo synthetic-invalid; exit 0", ports.BotShellInvalid},
		{"overflow", "/usr/bin/head -c 70000 /dev/zero; exit 0", ports.BotShellInvalid},
		{"missing shell", "", ports.BotShellMissing},
	} {
		t.Run(tt.name, func(t *testing.T) {
			shell := filepath.Join(t.TempDir(), "zsh")
			r, _ := testResolver(t, shell)
			if tt.want == ports.BotShellMissing {
				r.machine.Executable = func(string) bool { return true }
			} else {
				writeFixture(t, shell, "#!/bin/sh\n"+tt.body+"\n", 0700)
			}
			if tt.want == ports.BotShellTimeout {
				r.timeout = 100 * time.Millisecond
			}
			began := time.Now()
			if r.Path(t.Context()) != "" {
				t.Fatal("an unsuccessful probe supplied a replacement PATH")
			}
			if tt.want == ports.BotShellTimeout && time.Since(began) > time.Second {
				t.Fatal("the caller waited for the sleeping startup script")
			}
			r.mu.Lock()
			pending := r.pending
			r.mu.Unlock()
			if pending != nil {
				select {
				case <-pending.done:
				case <-time.After(time.Second):
					t.Fatal("the timed-out probe did not release its flight")
				}
			}
			if got := r.Observe().State; got != tt.want {
				t.Fatalf("probe state = %s, want %s", got, tt.want)
			}
			if r.Path(t.Context()) != "" {
				t.Fatal("a cached failure supplied a replacement PATH")
			}
		})
	}
}

func TestShellProbeSurvivesOneCallerCancellation(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "bash")
	r, _ := testResolver(t, shell)
	writeFixture(t, shell, "#!/bin/sh\n/bin/sleep 0.2\nexport PATH=relative::/fixture/bin\nexec /bin/sh -c \"$4\"\n", 0700)
	short, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if r.Path(short) != "" {
		t.Fatal("a cancelled caller did not fall back")
	}
	if r.Path(t.Context()) != "/fixture/bin" || r.Observe().State != ports.BotShellReady {
		t.Fatal("cancelling one caller erased the shared result, or PATH retained relative entries")
	}
}
