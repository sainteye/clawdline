package doctor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/providerquota"
	"github.com/sainteye/clawdline/internal/adapters/shellenv"
	"github.com/sainteye/clawdline/internal/adapters/terminal/owned"
)

func TestDoctorBotShellEvidenceExcludesResolvedValuesAndOutput(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("account shell probe is available on macOS and Linux")
	}
	home := t.TempDir()
	shell := filepath.Join(home, "zsh")
	env := map[string]string{"HOME": home, "USER": "fixture", "LOGNAME": "fixture", "SHELL": shell, "PATH": "/usr/bin:/bin"}
	resolver := shellenv.New(owned.Machine{
		Getenv: func(k string) string { return env[k] },
		Shells: func() ([]byte, error) { return []byte(shell + "\n"), nil },
	})
	for _, behavior := range []struct{ command, path, gap string }{
		{"exec /bin/sh -c \"$4\"", "/synthetic-private-tool/bin", ""},
		{"exit 42", "", "bot_shell_exit_failed"},
	} {
		source := "#!/bin/sh\nexport PATH=/synthetic-private-tool/bin\necho synthetic-private-output\necho synthetic-private-error >&2\n" + behavior.command + "\n"
		if err := os.WriteFile(shell, []byte(source), 0700); err != nil {
			t.Fatal(err)
		}
		if resolver.Path(t.Context()) != behavior.path {
			t.Fatal("fixture did not resolve the expected PATH")
		}
		var report Report
		report.ObserveBotShell(resolver.Observe().State)
		data, err := json.Marshal(report)
		if err != nil || strings.Contains(string(data), "synthetic-private-") || strings.Contains(string(data), home) {
			t.Fatal("shell environment values or output entered the diagnostic report")
		}
		if got := strings.Join(report.Gaps, ","); got != behavior.gap {
			t.Fatalf("diagnostic reason = %q, want %q", got, behavior.gap)
		}
	}
}

func sample(at int64, issue string) providerquota.Snapshot {
	return providerquota.Snapshot{At: at, Providers: []providerquota.Row{{ID: "claude", Source: "private-path", Label: "private-account", Problem: issue}}}
}

func TestProjectionRetainsRealZeroAndExcludesUntrustedStrings(t *testing.T) {
	p, ok := Project(providerquota.Row{ID: "claude", Label: "private-account", Source: "secret-path", Problem: "Bearer secret", Windows: []providerquota.Window{{Name: "secret-model", UsedPercent: 0}}})
	b, _ := json.Marshal(p)
	if !ok || p.UsedPercent == nil || *p.UsedPercent != 0 || p.Problem != "unavailable" || strings.Contains(string(b), "secret") || strings.Contains(string(b), "private") {
		t.Fatalf("unsafe or lost reading: %s", b)
	}
	if _, ok := Project(providerquota.Row{ID: "private-provider"}); ok {
		t.Fatal("unknown provider entered the report")
	}
}

func TestHistorySurvivesRestartDeduplicatesAndExplainsRecovery(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Unix()
	r := New(dir)
	r.Record(sample(now, "no_record"))
	r.Record(sample(now+1, "no_record"))
	s := sample(now+2, "")
	s.Providers[0].Windows = []providerquota.Window{{UsedPercent: 0}}
	r.Record(s)
	h, c := New(dir).Evidence(time.Unix(now+3, 0))
	if len(h) != 2 || h[0].Provider.Problem != "no_record" || h[1].Provider.UsedPercent == nil || c.State != "ok" || c.Through == nil || *c.Through != now+2 {
		t.Fatalf("history=%+v coverage=%+v", h, c)
	}
	assertHistoryPermissions(t, filepath.Join(dir, "doctor", "history.json"))
}

func TestHistoryKeepsChangesWhenOnlyObservationTimeAdvances(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Unix()
	record := func(r *Recorder, at int64, used float64, stale bool) {
		s := providerquota.Snapshot{At: at, Providers: []providerquota.Row{{
			ID: "codex", ObservedAt: &at, Stale: stale,
			Windows: []providerquota.Window{{UsedPercent: used}},
		}}}
		r.Record(s)
	}
	r := New(dir)
	record(r, now, 0, false)
	record(New(dir), now+1, 0, false)
	r = New(dir)
	record(r, now+2, 25, false)
	record(r, now+3, 25, true)
	h, c := New(dir).Evidence(time.Unix(now+4, 0))
	if len(h) != 3 || h[0].At != now || *h[0].Provider.UsedPercent != 0 ||
		*h[1].Provider.UsedPercent != 25 || !h[2].Provider.Stale || c.Dropped != 0 {
		t.Fatalf("time-only refresh took a history slot or genuine changes were lost: %+v %+v", h, c)
	}
}

func TestHistoryBoundsAndExpiryCountMissingEvidence(t *testing.T) {
	dir := t.TempDir()
	r := New(dir)
	now := time.Now().Unix()
	for i := 0; i < HistoryRowsLimit+5; i++ {
		issue := "no_record"
		if i%2 == 0 {
			issue = "unreadable"
		}
		r.Record(sample(now+int64(i), issue))
	}
	h, c := New(dir).Evidence(time.Unix(now+100, 0))
	if len(h) != HistoryRowsLimit || c.Dropped != 5 {
		t.Fatalf("len=%d coverage=%+v", len(h), c)
	}
	h, c = r.Evidence(time.Unix(now+HistorySecondsLimit+100, 0))
	if len(h) != 0 || c.Dropped != HistoryRowsLimit+5 {
		t.Fatalf("expiry: %d %+v", len(h), c)
	}
}

func TestCorruptAndUnwritableHistoryAreNotSuccessfulEmptyEvidence(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "doctor"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "doctor", "history.json"), []byte(`{"events":[{"at":1,"provider":{"id":"secret"}}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	h, c := New(dir).Evidence(time.Now())
	if len(h) != 0 || c.State != "unreadable" {
		t.Fatalf("corruption disappeared: %+v %+v", h, c)
	}
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	r := New(blocked)
	at := time.Now().Unix()
	r.Record(sample(at, "no_record"))
	h, c = r.Evidence(time.Now())
	if len(h) != 1 || c.State != "write_failed" {
		t.Fatalf("write failure disappeared: %+v %+v", h, c)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	r.Record(sample(at+1, "no_record"))
	h, c = New(blocked).Evidence(time.Now())
	if len(h) != 1 || c.State != "ok" || h[0].At != at {
		t.Fatalf("repeat observation did not recover the failed write: %+v %+v", h, c)
	}
}

func TestPersistedHistoryCannotSmuggleExtraFieldsIntoReports(t *testing.T) {
	dir := t.TempDir()
	r := New(dir)
	now := time.Now()
	r.Record(sample(now.Unix(), "no_record"))
	path := filepath.Join(dir, "doctor", "history.json")
	b, _ := os.ReadFile(path)
	b = []byte(strings.Replace(string(b), `"problem":"no_record"`, `"problem":"no_record","token":"secret"`, 1))
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	h, c := New(dir).Evidence(now)
	if len(h) != 0 || c.State != "unreadable" {
		t.Fatalf("unknown fields accepted: %+v %+v", h, c)
	}
}
