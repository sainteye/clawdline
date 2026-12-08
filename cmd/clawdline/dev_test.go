package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/config"
)

func TestADevBuildIsNamedForTheReleaseItGoesOver(t *testing.T) {
	commit := "4c41b18ae9f0ecd4daccc1b55dc044fe7b792f80"
	for running, want := range map[string]string{
		"v1.0.7":             "v1.0.7-dev.4c41b18",
		"v1.0.7-dev.1234567": "v1.0.7-dev.4c41b18",
	} {
		if got, err := devVersion(running, commit); err != nil || got != want {
			t.Errorf("over %s: %q, %v; want %q", running, got, err, want)
		}
	}
	if _, err := devVersion("v1.1.0-beta.2", commit); err == nil {
		t.Error("a dev build went over a beta, which it would then follow")
	}
}

type sourceDevRunner struct {
	calls []string
	err   error
}

func (r *sourceDevRunner) run(dir string, out, stderr io.Writer, name string, args ...string) error {
	r.calls = append(r.calls, dir+" "+name+" "+strings.Join(args, " "))
	return r.err
}

func fakeClawdlineCheckout(t *testing.T) (dir, commit string) {
	t.Helper()
	dir = t.TempDir()
	buildScript := filepath.Join(dir, "tools", "release", "build.sh")
	if err := os.MkdirAll(filepath.Dir(buildScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(buildScript, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q")
	runGit("add", "tools/release/build.sh")
	runGit("commit", "-q", "-m", "init")
	resolved, err := filepath.EvalSymlinks(dir)
	if err == nil {
		dir = resolved
	}
	return dir, runGit("rev-parse", "HEAD")
}

func TestDevInstallFromABotNativeProcessHandsOffToCallback(t *testing.T) {
	repo, commit := fakeClawdlineCheckout(t)
	t.Chdir(repo)
	const botConv = "20000000-0000-4000-8000-000000000011"

	var received struct {
		TaskID         string   `json:"task_id"`
		Intent         string   `json:"intent"`
		Title          string   `json:"title"`
		Argv           []string `json:"argv"`
		Dir            string   `json:"dir"`
		TimeoutMinutes int      `json:"timeout_minutes"`
		Root           struct {
			SessionID string `json:"session_id"`
			Assistant string `json:"assistant"`
		} `json:"root"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/orchestrator/callbacks" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":   true,
			"task": map[string]any{"id": received.TaskID, "state": "briefed"},
		})
	}))
	defer srv.Close()

	env := map[string]string{
		config.BotNativeProcessEnv: "1",
		"CLAUDE_CODE_SESSION_ID":   botConv,
		"PATH":                     os.Getenv("PATH"),
	}
	getenv := func(k string) string { return env[k] }
	connect := func(int) (*broker, error) {
		return &broker{base: srv.URL, token: "machine-token", client: srv.Client()}, nil
	}
	r := &sourceDevRunner{}
	var out, stderr bytes.Buffer
	const retryID = "c6000000-0000-4000-8000-000000000011"
	code := devInstallWith(&out, &stderr, "HEAD", 0, retryID, r, getenv, connect)
	if code != 0 || len(r.calls) != 0 || stderr.Len() != 0 {
		t.Fatalf("code=%d calls=%v stdout=%q stderr=%q", code, r.calls, out.String(), stderr.String())
	}
	// When --port is omitted (as Linux source deploys require), argv must not
	// inject --port; --task-id is preserved so uncertain POSTs can retry safely.
	if received.TaskID != retryID || received.Intent != dispatchsvc.CallbackIntentHeavy || received.Dir != repo ||
		received.Root.SessionID != botConv || received.Root.Assistant != "claude" ||
		len(received.Argv) != 5 || strings.Join(received.Argv[1:], " ") != "dev install --rev "+commit {
		t.Fatalf("unexpected callback payload: %+v", received)
	}
	if !strings.Contains(out.String(), "callback "+received.TaskID+" briefed") || !strings.Contains(out.String(), "End your turn now") {
		t.Fatalf("unexpected stdout: %q", out.String())
	}
}

func TestDevInstallFromABotNativeProcessSurfacesDaemonRefusalWithoutCircularAdvice(t *testing.T) {
	repo, _ := fakeClawdlineCheckout(t)
	t.Chdir(repo)
	const botConv = "20000000-0000-4000-8000-000000000012"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": false,
			"error": map[string]any{
				"code":    "bot_callback_peer_request_refused",
				"message": "A Bot turn handling another Bot's request cannot start a callback; ask the person directly in this Bot's chat.",
			},
		})
	}))
	defer srv.Close()

	env := map[string]string{
		config.BotNativeProcessEnv: "1",
		"CLAUDE_CODE_SESSION_ID":   botConv,
	}
	getenv := func(k string) string { return env[k] }
	connect := func(int) (*broker, error) {
		return &broker{base: srv.URL, token: "machine-token", client: srv.Client()}, nil
	}
	r := &sourceDevRunner{}
	var out, stderr bytes.Buffer
	code := devInstallWith(&out, &stderr, "HEAD", 0, "", r, getenv, connect)
	if code != 1 || len(r.calls) != 0 ||
		!strings.Contains(stderr.String(), "bot_callback_peer_request_refused") ||
		strings.Contains(stderr.String(), "bot_dev_install_requires_session") {
		t.Fatalf("code=%d calls=%v stderr=%q", code, r.calls, stderr.String())
	}

	// Without a conversation ID in the environment, report the real callback
	// requirement clearly without circular advice.
	out.Reset()
	stderr.Reset()
	noConvEnv := func(k string) string {
		if k == config.BotNativeProcessEnv {
			return "1"
		}
		return ""
	}
	code = devInstallWith(&out, &stderr, "HEAD", 0, "", r, noConvEnv, connect)
	if code != 1 || len(r.calls) != 0 ||
		!strings.Contains(stderr.String(), "bot_dev_install_requires_callback") {
		t.Fatalf("missing conversation code=%d stderr=%q", code, stderr.String())
	}
}

func TestSourceDevUsesTheSameEntryAndPreservesDeploymentFailures(t *testing.T) {
	t.Setenv("CLAWDLINE_NEXT_DIR", t.TempDir())
	t.Setenv("CLAWDLINE_ROOT_WORKTREES", "")
	previous := commandLanguage
	commandLanguage = "zh-Hant"
	t.Cleanup(func() { commandLanguage = previous })
	for _, tc := range []struct {
		name, platform string
		port           int
		failure        error
		want, calls    int
	}{
		{"Linux source to dev", "linux", 0, nil, 0, 1},
		{"source dev to next dev", "linux", 0, nil, 0, 1},
		{"build or rollback failed", "linux", 0, errors.New("build failed before switch"), 1, 1},
		{"unowned port", "linux", 8899, nil, 1, 0},
		{"unsupported service", "darwin", 0, nil, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &sourceDevRunner{err: tc.failure}
			var out, stderr bytes.Buffer
			code := devSourceInstall(&out, &stderr, "/repo", "abcdef1234567", tc.platform, tc.port, r)
			if code != tc.want || len(r.calls) != tc.calls {
				t.Fatalf("code %d, calls %v, error %s", code, r.calls, stderr.String())
			}
			if tc.calls == 1 && r.calls[0] != "/repo bash /repo/tools/deploy-linux-user.sh --dev --rev abcdef1234567" {
				t.Fatal(r.calls)
			}
			if tc.calls == 1 {
				for _, want := range []string{"Clawdline 磁碟用量", "task-resources-v1", "tasks", "worktrees", "root-worktrees", "root-assignments", "用量未知", "未超過門檻", "clawdline resources reclaim --apply", "tools/check-worktrees.sh --apply"} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("usage output missing %q in %s", want, out.String())
					}
				}
			}
			if tc.want != 0 && stderr.Len() == 0 {
				t.Fatal("failure had no explanation")
			}
		})
	}
}
