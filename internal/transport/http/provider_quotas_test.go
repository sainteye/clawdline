package http

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/claudeusage"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/providerquota"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestProviderQuotaEndpointIsReadOnlyAndUsesThePublishedContract(t *testing.T) {
	home := t.TempDir()
	s := &Server{providerQuotaService: providerquota.New(home, limits.NewReader(home, nil))}
	rec := httptest.NewRecorder()
	s.providerQuotas(rec, httptest.NewRequest("GET", "/v1/provider-quotas", nil))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var got contract.ProviderQuotaSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Providers) != 4 || got.Updating {
		t.Fatalf("%+v", got)
	}
	for _, r := range got.Providers {
		if len(r.Windows) != 0 {
			t.Fatalf("a missing reading became quota: %+v", r)
		}
	}
	rec = httptest.NewRecorder()
	s.providerQuotas(rec, httptest.NewRequest("POST", "/v1/provider-quotas", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("write accepted: %d", rec.Code)
	}
}

func TestManualProviderQuotaRefreshChecksClaudeDespiteAFreshStatusLine(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	record, err := json.Marshal(map[string]any{
		"at": now.Add(-2 * time.Minute).Unix(),
		"rate_limits": map[string]any{"seven_day": map[string]any{
			"used_percentage": 81, "resets_at": now.Add(time.Hour).Unix(),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".claude", "statusline-cache")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rate-limits.json"), record, 0600); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish)
	asked := make(chan struct{}, 2)
	local := limits.NewReader(home, nil).WithClaudeCode(func(ctx context.Context) ([]claudeusage.Window, claudeusage.Outcome) {
		asked <- struct{}{}
		select {
		case <-release:
			return []claudeusage.Window{{Name: "7d", UsedPercent: 27}}, ""
		case <-ctx.Done():
			return nil, claudeusage.Failed
		}
	})
	s := &Server{providerQuotaService: providerquota.New(home, local)}
	read := func(path string) contract.ProviderQuotaSnapshot {
		t.Helper()
		rec := httptest.NewRecorder()
		s.providerQuotas(rec, httptest.NewRequest("GET", path, nil))
		var got contract.ProviderQuotaSnapshot
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
		return got
	}
	initial := s.providerQuotaReader().Inspect(now)
	if initial.Updating || initial.Providers[0].Windows[0].UsedPercent != 81 {
		t.Fatalf("initial reading: %+v", initial)
	}
	for i := 0; i < 2; i++ {
		got := read("/v1/provider-quotas/refresh")
		if !got.Updating || got.Providers[0].Windows[0].UsedPercent != 81 {
			t.Fatalf("refresh should report work in flight and keep the previous reading: %+v", got)
		}
	}
	select {
	case <-asked:
	case <-time.After(time.Second):
		t.Fatal("manual refresh did not ask Claude Code")
	}
	finish()
	deadline := time.Now().Add(time.Second)
	for {
		got := read("/v1/provider-quotas")
		if !got.Updating {
			row := got.Providers[0]
			if row.Source != "provider_cli" || len(row.Windows) != 1 || row.Windows[0].UsedPercent != 27 {
				t.Fatalf("the newer Claude answer did not reach the shared snapshot: %+v", row)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the Claude check did not settle")
		}
		time.Sleep(time.Millisecond)
	}
	if got := read("/v1/provider-quotas/refresh"); got.Updating {
		t.Fatal("another check started inside the cooldown")
	}
	select {
	case <-asked:
		t.Fatal("manual refresh repeated an in-flight check")
	default:
	}
}

func TestGrokSessionInfoIncludesAccountQuotaStateInBothChannels(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GROK_HOME", filepath.Join(home, ".grok"))
	p := &pane{s: session.Session{ID: "%19", Assistant: session.AssistantGrok, Backend: session.BackendTmux, State: session.StateIdle}}
	s := paneServer(t, p)
	s.providerQuotaService = providerquota.New(home, nil)
	for _, parts := range []string{"summary", "all"} {
		rec := httptest.NewRecorder()
		s.sessionInfoRoute(rec, httptest.NewRequest("GET", "/v1/sessions/fixture/info?parts="+parts, nil), "%19")
		var got contract.SessionInfoReply
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatal(rec.Code, rec.Body.String())
		}
		q := got.Info.Limits
		if q == nil || len(q.Windows) != 0 || q.UnknownReason != contract.AssistantUnknownReasonNoRecord || q.ReadAtMs == 0 {
			t.Fatalf("%s lost account state: %+v", parts, q)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".grok")); !os.IsNotExist(err) {
		t.Fatal("read created account state")
	}
}

func TestGrokLimitsKeepMeasuredZeroStalenessAndUnknownDistinct(t *testing.T) {
	now := time.Unix(2000000, 0)
	at, reset := now.Unix()-60, now.Unix()+3600
	row := providerquota.Row{ID: "grok", ObservedAt: &at, Windows: []providerquota.Window{{Name: "7d", UsedPercent: 0, ResetsAt: &reset}}}
	got := grokLimits(row, now)
	if len(got.Windows) != 1 || got.Windows[0].UsedPercent != 0 || got.Windows[0].ResetsAt != reset || got.Stale || got.UnknownReason != "" || *got.AgeSeconds != 60 {
		t.Fatal(got)
	}
	row.Problem = "unavailable"
	if got = grokLimits(row, now); !got.Stale || len(got.Windows) != 1 {
		t.Fatal(got)
	}
	row.Problem = ""
	if got = grokLimits(row, now.Add(time.Hour)); !got.Stale {
		t.Fatal(got)
	}
	row.Windows = []providerquota.Window{{Name: "7d", UsedPercent: math.NaN()}, {Name: "7d", UsedPercent: 101}}
	if got = grokLimits(row, now); len(got.Windows) != 0 || got.UnknownReason != "no_reading" {
		t.Fatal(got)
	}
	passedReset := now.Unix() - 10
	row = providerquota.Row{ID: "gemini", ObservedAt: &at, Windows: []providerquota.Window{{Name: "7d", UsedPercent: 61, ResetsAt: &passedReset}}}
	if got = providerQuotaLimits("Gemini", row, now); !got.Stale || len(got.Windows) != 1 || got.Windows[0].UsedPercent != 61 {
		t.Fatalf("passed reset must mark limits stale: %+v", got)
	}
}

func TestGeminiSessionInfoAndFooterShareOneSourceOfTruth(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	p := &pane{s: session.Session{ID: "%21", Assistant: session.AssistantAntigravity, Backend: session.BackendTmux, State: session.StateIdle}}
	s := paneServer(t, p)
	var reads int
	var mu sync.Mutex
	reset := time.Now().Add(2 * time.Hour).Unix()
	s.providerQuotaService = providerquota.New(home, nil).WithGemini(func(context.Context) ([]providerquota.Window, string) {
		mu.Lock()
		reads++
		mu.Unlock()
		return []providerquota.Window{
			{Name: "5h", UsedPercent: 100, ResetsAt: &reset},
			{Name: "7d", UsedPercent: 61, ResetsAt: &reset},
		}, ""
	})
	readFooter := func() contract.ProviderQuotaRow {
		t.Helper()
		rec := httptest.NewRecorder()
		s.providerQuotas(rec, httptest.NewRequest("GET", "/v1/provider-quotas", nil))
		var snap contract.ProviderQuotaSnapshot
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &snap) != nil {
			t.Fatalf("footer: %d %s", rec.Code, rec.Body.String())
		}
		for _, r := range snap.Providers {
			if r.ID == "gemini" {
				return r
			}
		}
		t.Fatalf("gemini row missing: %+v", snap)
		return contract.ProviderQuotaRow{}
	}
	readInfo := func(parts string) *contract.SessionLimits {
		t.Helper()
		path := "/v1/sessions/fixture/info"
		if parts != "" {
			path += "?parts=" + parts
		}
		rec := httptest.NewRecorder()
		s.sessionInfoRoute(rec, httptest.NewRequest("GET", path, nil), "%21")
		var got contract.SessionInfoReply
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("info %s: %d %s", parts, rec.Code, rec.Body.String())
		}
		return got.Info.Limits
	}
	footer := readFooter()
	deadline := time.Now().Add(2 * time.Second)
	for len(footer.Windows) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
		footer = readFooter()
	}
	if len(footer.Windows) != 2 || footer.Windows[1].UsedPercent != 61 || footer.ObservedAt == 0 {
		t.Fatalf("footer=%+v", footer)
	}
	for _, parts := range []string{"summary", "all"} {
		q := readInfo(parts)
		if q == nil || len(q.Windows) != 2 || q.Windows[0].Name != "5h" || q.Windows[0].UsedPercent != 100 || !q.Windows[0].Hit || q.Windows[1].Name != "7d" || q.Windows[1].UsedPercent != 61 || q.At != footer.ObservedAt || q.Stale {
			t.Fatalf("%s diverged from footer=%+v got=%+v", parts, footer, q)
		}
	}
	// An explicit /usage observation updates the shared slot for both footer and Session Info.
	s.recordNativeGeminiQuota(&contract.SessionLimits{Windows: []contract.SessionLimitWindow{
		{Name: "5h", UsedPercent: 100, Hit: true, ResetsAt: reset},
		{Name: "7d", UsedPercent: 64, ResetsAt: reset},
	}}, nil)
	footer = readFooter()
	if len(footer.Windows) != 2 || footer.Windows[1].UsedPercent != 64 {
		t.Fatalf("footer missed recorded update: %+v", footer)
	}
	for _, parts := range []string{"summary", "all"} {
		q := readInfo(parts)
		if q == nil || len(q.Windows) != 2 || q.Windows[1].UsedPercent != 64 || q.At != footer.ObservedAt {
			t.Fatalf("%s missed recorded update: footer=%+v got=%+v", parts, footer, q)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if reads != 1 {
		t.Fatalf("duplicate native Gemini quota reads: %d", reads)
	}
}
