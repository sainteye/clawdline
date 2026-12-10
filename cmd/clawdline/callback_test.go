package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
)

func TestCallbackArgumentsNameACommandAndATitle(t *testing.T) {
	inv, err := callbackArgs([]string{"--title", "The deploy is live", "--timeout", "15m", "--", "sh", "-c", "deploy && wait"}, "/w")
	if err != nil {
		t.Fatal(err)
	}
	if inv.dir != "/w" || inv.timeout != 15*time.Minute || strings.Join(inv.argv, "|") != "sh|-c|deploy && wait" {
		t.Fatalf("%+v", inv)
	}
	if inv.intent != dispatchsvc.CallbackIntentWait {
		t.Fatalf("default intent %q", inv.intent)
	}
	heavy, err := callbackArgs([]string{"--title", "Build finished", "--intent", "heavy", "--", "true"}, "/w")
	if err != nil || heavy.intent != dispatchsvc.CallbackIntentHeavy {
		t.Fatalf("heavy intent: %+v, %v", heavy, err)
	}
	for _, args := range [][]string{
		{"--title", "t"},
		{"--", "true"},
		{"--title", "t", "--timeout", "30s", "--", "true"},
		{"--title", "t", "--timeout", "5h", "--", "true"},
		{"--title", "t", "--task-id", "NOT-A-UUID", "--", "true"},
		{"--title", "t", "--env", "TOKEN=x", "--", "true"},
		{"--title", "t", "--intent", "unknown", "--", "true"},
	} {
		if _, err := callbackArgs(args, "/w"); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}

func TestCallbackArgumentsPreserveParentSegmentsForDaemonResolution(t *testing.T) {
	cwd := t.TempDir()
	dir := "link" + string(filepath.Separator) + ".."
	for _, input := range []string{dir, cwd + string(filepath.Separator) + dir} {
		inv, err := callbackArgs([]string{"--title", "Run in the resolved directory", "--dir", input, "--", "true"}, cwd)
		want := cwd + string(filepath.Separator) + dir
		if err != nil || inv.dir != want {
			t.Fatalf("working directory = %q, error = %v, want %q", inv.dir, err, want)
		}
	}
}

func TestBotCallbackCannotFallBackToANativeConversationWithoutAnExecutionBinding(t *testing.T) {
	env := map[string]string{
		config.BotNativeProcessEnv: "1",
		"CODEX_THREAD_ID":          "20000000-0000-4000-8000-000000000077",
	}
	caller, err := callbackCaller(callbackInvocation{}, func(key string) string { return env[key] })
	if err == nil || caller != nil {
		t.Fatalf("Bot with a missing binding resolved as a terminal caller: %+v, %v", caller, err)
	}
}

func TestANewCallbackIDIsALowercaseUUID(t *testing.T) {
	id := newCallbackID()
	if len(id) != 36 || id[14] != '4' || strings.ToLower(id) != id {
		t.Fatalf("%q", id)
	}
}

// A finished callback is shown as a command, not as a child that forgot its
// result.json.
func TestAFinishedCallbackIsShownAsACommand(t *testing.T) {
	var out bytes.Buffer
	writeTaskView(&out, contract.BrokerTask{ID: "c", Title: "t", Kind: dispatchsvc.TaskKindCallback,
		State: contract.TaskStateFailure, Verdict: "exit 1 after 3s; last lines:\nboom", Summary: "exit 1 after 3s; last lines:\nboom"})
	got := out.String()
	if !strings.Contains(got, "state:        failure — exit 1 after 3s") || strings.Contains(got, "result.json") ||
		strings.Contains(got, "landing") || strings.Count(got, "boom") != 1 {
		t.Fatalf("%s", got)
	}
}
