package providerquota

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProviderPayloadsKeepZeroUnknownAndWindowIdentity(t *testing.T) {
	cases := []struct {
		name, id, body string
		count          int
		percent        float64
		window         string
	}{
		{"gemini remaining zero", "gemini", `{"buckets":[{"modelId":"gemini-pro","remainingFraction":0,"resetTime":"2026-12-01T00:00:00Z"}]}`, 1, 100, "gemini-pro"},
		{"gemini unused", "gemini", `{"buckets":[{"modelId":"gemini-flash","remainingFraction":1}]}`, 1, 0, "gemini-flash"},
		{"gemini missing fraction", "gemini", `{"buckets":[{"modelId":"gemini-pro"}]}`, 0, 0, ""},
		{"gemini malformed fraction", "gemini", `{"buckets":[{"modelId":"gemini-pro","remainingFraction":2}]}`, 0, 0, ""},
		{"grok explicit zero", "grok", `{"config":{"creditUsagePercent":0}}`, 1, 0, "7d"},
		{"grok unknown", "grok", `{"config":{"onDemandUsed":{"val":0}}}`, 0, 0, ""},
		{"grok dated weekly missing percent remains unknown", "grok", `{"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","start":"2026-10-01T00:00:00Z","end":"2026-10-08T00:00:00Z"},"billingPeriodStart":"2026-10-01T00:00:00Z","billingPeriodEnd":"2026-10-08T00:00:00Z"}`, 0, 0, ""},
		{"grok monthly never weekly", "grok", `{"config":{"monthlyLimit":{"val":"200"},"used":{"val":"50"}}}`, 1, 25, "monthly"},
		{"grok bad money", "grok", `{"monthlyLimit":{"val":"200oops"},"used":{"val":"50"}}`, 0, 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var rows []Window
			var err error
			if tc.id == "gemini" {
				rows, err = parseGemini([]byte(tc.body))
			} else {
				rows, err = parseGrok([]byte(tc.body))
			}
			if err != nil || len(rows) != tc.count {
				t.Fatalf("rows=%+v err=%v", rows, err)
			}
			if len(rows) > 0 && (rows[0].UsedPercent != tc.percent || rows[0].Name != tc.window) {
				t.Fatalf("rows=%+v", rows)
			}
		})
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}
func writeCredential(t *testing.T, home, id, body string) {
	t.Helper()
	dir := filepath.Join(home, "."+id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := "auth.json"
	if id == "gemini" {
		name = "oauth_creds.json"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
func waitFinished(t *testing.T, s *Service) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		s.mu.Lock()
		busy := false
		for _, v := range s.slots {
			busy = busy || v.busy
		}
		s.mu.Unlock()
		if !busy {
			return
		}
		select {
		case <-deadline:
			t.Fatal("refresh did not finish")
		case <-time.After(time.Millisecond):
		}
	}
}
func TestMissingCredentialsNeverCallProviders(t *testing.T) {
	s := New(t.TempDir(), nil)
	s.getenv = func(string) string { return "" }
	s.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		t.Error("provider called without credentials")
		return response(500, ""), nil
	})
	got := s.Snapshot(time.Now())
	if len(got.Providers) != 2 || got.Updating {
		t.Fatalf("%+v", got)
	}
	for _, r := range got.Providers {
		if len(r.Windows) > 0 || r.Problem != "not_signed_in" {
			t.Fatalf("%+v", r)
		}
	}
}
func TestSingleFlightCooldownFailuresAndAccountChanges(t *testing.T) {
	home := t.TempDir()
	writeCredential(t, home, "grok", `{"https://auth.x.ai":{"key":"synthetic-token","user_id":"synthetic-user"}}`)
	s := New(home, nil)
	s.getenv = func(string) string { return "" }
	var hits atomic.Int64
	var status atomic.Int64
	status.Store(200)
	gate := make(chan struct{})
	started := make(chan struct{})
	s.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if hits.Add(1) == 1 {
			close(started)
			<-gate
		}
		if r.URL.String() != "https://cli-chat-proxy.grok.com/v1/billing?format=credits" || r.Header.Get("X-XAI-Token-Auth") != "xai-grok-cli" || r.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Errorf("unexpected request contract")
		}
		return response(int(status.Load()), `{"config":{"creditUsagePercent":37}}`), nil
	})
	now := time.Now()
	s.Snapshot(now)
	<-started
	for i := 0; i < 20; i++ {
		s.Snapshot(now)
	}
	if hits.Load() != 1 {
		t.Fatalf("concurrent requests=%d", hits.Load())
	}
	close(gate)
	waitFinished(t, s)
	got := s.Snapshot(now)
	if got.Providers[1].Windows[0].UsedPercent != 37 {
		t.Fatalf("%+v", got)
	}
	// HTTP 401 retains a last-good number as stale, without exposing the provider body.
	status.Store(401)
	s.Snapshot(now.Add(RefreshSecondsLimit * time.Second))
	waitFinished(t, s)
	got = s.Snapshot(now.Add(RefreshSecondsLimit * time.Second))
	r := got.Providers[1]
	if !r.Stale || r.Problem != "reauth_required" || len(r.Windows) != 1 {
		t.Fatalf("%+v", r)
	}
	encoded, _ := json.Marshal(got)
	if strings.Contains(string(encoded), "synthetic-token") || strings.Contains(string(encoded), "synthetic-user") {
		t.Fatal("credential or account identifier leaked")
	}
	if hits.Load() != 2 {
		t.Fatalf("unexpected retry count=%d", hits.Load())
	}
	// A different account cannot inherit the old account's percentage.
	writeCredential(t, home, "grok", `{"https://auth.x.ai":{"key":"other-token","expires_at":"2020-01-01T00:00:00Z"}}`)
	got = s.Snapshot(now)
	if len(got.Providers[1].Windows) != 0 || got.Updating {
		t.Fatalf("account switch leaked previous reading: %+v", got)
	}
}
func TestGeminiQueriesOnlyQuotaMetadata(t *testing.T) {
	home := t.TempDir()
	writeCredential(t, home, "gemini", `{"access_token":"synthetic-token","expiry_date":4102444800000}`)
	s := New(home, nil)
	s.getenv = func(string) string { return "" }
	var hits atomic.Int64
	s.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		hits.Add(1)
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Error("wrong metadata request")
		}
		if strings.HasSuffix(r.URL.Path, ":loadCodeAssist") {
			return response(200, `{"cloudaicompanionProject":{"id":"synthetic-project"}}`), nil
		}
		if !strings.HasSuffix(r.URL.Path, ":retrieveUserQuota") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"project":"synthetic-project"}` {
			t.Errorf("unexpected body %s", body)
		}
		return response(200, `{"buckets":[{"modelId":"gemini-pro","remainingFraction":0.25}]}`), nil
	})
	s.Snapshot(time.Now())
	waitFinished(t, s)
	got := s.Snapshot(time.Now())
	if hits.Load() != 2 || got.Providers[0].Windows[0].UsedPercent != 75 {
		t.Fatalf("hits=%d snapshot=%+v", hits.Load(), got)
	}
}
func TestRateLimitAndResponseSizeAreBounded(t *testing.T) {
	s := New(t.TempDir(), nil)
	s.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		r := response(429, "")
		r.Header.Set("Retry-After", "3600")
		return r, nil
	})
	_, problem, retry := s.request(context.Background(), "GET", "https://example.invalid", credential{}, "")
	if problem != "rate_limited" || time.Until(retry) < 59*time.Minute {
		t.Fatalf("%s %v", problem, retry)
	}
	s.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		return response(200, strings.Repeat("x", ResponseBytesLimit+1)), nil
	})
	_, problem, _ = s.request(context.Background(), "GET", "https://example.invalid", credential{}, "")
	if problem != "invalid_response" {
		t.Fatalf("oversized response: %s", problem)
	}
}
func TestExpiredCredentialsDoNotRefreshOrWriteLogin(t *testing.T) {
	home := t.TempDir()
	writeCredential(t, home, "gemini", `{"access_token":"synthetic","expiry_date":1}`)
	s := New(home, nil)
	s.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		t.Error("expired credential made an HTTP call")
		return response(500, ""), nil
	})
	before, _ := os.ReadFile(filepath.Join(home, ".gemini/oauth_creds.json"))
	got := s.Snapshot(time.Now())
	after, _ := os.ReadFile(filepath.Join(home, ".gemini/oauth_creds.json"))
	if string(before) != string(after) || got.Providers[0].Problem != "reauth_required" {
		t.Fatalf("%+v", got)
	}
}

func TestDoctorInspectionDoesNotReadCredentialsOrStartRefresh(t *testing.T) {
	s := New(t.TempDir(), nil)
	s.readFile = func(string) ([]byte, error) { t.Fatal("Doctor read credential files"); return nil, nil }
	got := s.Inspect(time.Now())
	if got.Updating || len(got.Providers) != 2 {
		t.Fatalf("%+v", got)
	}
	for _, row := range got.Providers {
		if row.Problem != "" || len(row.Windows) != 0 {
			t.Fatalf("inspection invented a login outcome: %+v", row)
		}
	}
}

func TestNativeGeminiReplacesLegacyCredentialsAndKeepsSingleFlight(t *testing.T) {
	s := New(t.TempDir(), nil)
	s.getenv = func(string) string { return "" }
	s.readFile = func(path string) ([]byte, error) {
		if strings.Contains(path, ".gemini") {
			t.Error("native reader touched retired Gemini credentials")
		}
		return nil, os.ErrNotExist
	}
	s.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		t.Error("native reader called legacy HTTP API")
		return response(500, ""), nil
	})
	var hits atomic.Int32
	var fail atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	s.WithGemini(func(ctx context.Context) ([]Window, string) {
		if hits.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, "unavailable"
			}
		}
		if fail.Load() {
			return nil, "unavailable"
		}
		return []Window{{Name: "5h", UsedPercent: 0}, {Name: "7d", UsedPercent: 25}}, ""
	})
	now := time.Now()
	s.Inspect(now)
	if hits.Load() != 0 {
		t.Fatal("diagnostics triggered native quota")
	}
	s.Snapshot(now)
	<-entered
	for i := 0; i < 10; i++ {
		s.Snapshot(now)
	}
	if hits.Load() != 1 {
		t.Fatal("duplicate native request", hits.Load())
	}
	close(release)
	waitFinished(t, s)
	r := s.Snapshot(now).Providers[0]
	if r.ID != "gemini" || r.Source != "provider_cli" || r.Stale || len(r.Windows) != 2 || r.Windows[0].UsedPercent != 0 {
		t.Fatalf("row=%+v", r)
	}
	fail.Store(true)
	s.Snapshot(now.Add(RefreshSecondsLimit * time.Second))
	waitFinished(t, s)
	r = s.Inspect(now.Add(RefreshSecondsLimit * time.Second)).Providers[0]
	if !r.Stale || r.Problem != "unavailable" || len(r.Windows) != 2 || hits.Load() != 2 {
		t.Fatalf("failure lost last good quota: %+v calls=%d", r, hits.Load())
	}
}

func TestGrokSessionReadSharesCacheWithoutRefreshingOtherProviders(t *testing.T) {
	home := t.TempDir()
	writeCredential(t, home, "grok", `{"https://auth.x.ai":{"key":"synthetic-token"}}`)
	s := New(home, nil).WithGemini(func(context.Context) ([]Window, string) {
		t.Error("Grok read refreshed Gemini")
		return nil, "unavailable"
	})
	s.getenv = func(string) string { return "" }
	var hits atomic.Int64
	started, gate := make(chan struct{}), make(chan struct{})
	s.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		if hits.Add(1) == 1 {
			close(started)
		}
		<-gate
		return response(200, `{"config":{"creditUsagePercent":26}}`), nil
	})
	now := time.Now()
	s.Grok(now)
	<-started
	for i := 0; i < 20; i++ {
		s.Grok(now)
	}
	close(gate)
	waitFinished(t, s)
	got := s.Grok(now)
	if hits.Load() != 1 || len(got.Windows) != 1 || got.Windows[0].UsedPercent != 26 {
		t.Fatal(hits.Load(), got)
	}
	if other := New(t.TempDir(), nil).Grok(now); len(other.Windows) != 0 {
		t.Fatal("another machine inherited quota", other)
	}
	all := s.Inspect(now)
	if len(all.Providers) != 2 || len(all.Providers[0].Windows) != 0 || len(all.Providers[1].Windows) != 1 || all.Providers[1].Windows[0].UsedPercent != 26 {
		t.Fatal(all)
	}
	if err := os.Remove(filepath.Join(home, ".grok", "auth.json")); err != nil {
		t.Fatal(err)
	}
	if got = s.Grok(now); len(got.Windows) != 0 || got.Problem != "not_signed_in" || hits.Load() != 1 {
		t.Fatal("logout retained account", got)
	}
}

func TestGeminiSessionReadSharesCacheDynamicSourceAndRecordUpdates(t *testing.T) {
	home := t.TempDir()
	var hostReady atomic.Bool
	var hits atomic.Int64
	started, gate := make(chan struct{}), make(chan struct{})
	s := New(home, nil).WithGeminiSource(func() func(context.Context) ([]Window, string) {
		if !hostReady.Load() {
			return nil
		}
		return func(ctx context.Context) ([]Window, string) {
			if hits.Add(1) == 1 {
				close(started)
				<-gate
			}
			return []Window{{Name: "5h", UsedPercent: 100}, {Name: "7d", UsedPercent: 61}}, ""
		}
	})
	s.getenv = func(string) string { return "" }
	s.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		t.Error("Gemini read refreshed Grok or legacy HTTP API")
		return response(500, ""), nil
	})
	now := time.Now()
	// Before the native host attaches, a read stays absent without poisoning the slot.
	if before := s.Gemini(now); len(before.Windows) != 0 || before.Problem != "not_signed_in" || hits.Load() != 0 {
		t.Fatalf("before host=%+v hits=%d", before, hits.Load())
	}
	hostReady.Store(true)
	s.Gemini(now)
	<-started
	for i := 0; i < 10; i++ {
		s.Gemini(now)
	}
	close(gate)
	waitFinished(t, s)
	got := s.Gemini(now)
	all := s.Snapshot(now)
	if hits.Load() != 1 || got.Source != "provider_cli" || len(got.Windows) != 2 || got.Windows[1].UsedPercent != 61 {
		t.Fatalf("gemini=%+v hits=%d", got, hits.Load())
	}
	if all.Providers[0].ObservedAt == nil || got.ObservedAt == nil || *all.Providers[0].ObservedAt != *got.ObservedAt || all.Providers[0].Windows[1].UsedPercent != 61 {
		t.Fatalf("footer and session diverged: footer=%+v session=%+v", all.Providers[0], got)
	}
	if len(all.Providers[1].Windows) != 0 {
		t.Fatalf("Gemini read touched Grok: %+v", all.Providers[1])
	}
	// Explicit /usage or /quota publishes into the same shared slot immediately.
	later := now.Add(time.Minute)
	s.RecordGemini(later, []Window{{Name: "5h", UsedPercent: 80}, {Name: "7d", UsedPercent: 64}}, "")
	afterSession := s.Gemini(later)
	afterFooter := s.Snapshot(later).Providers[0]
	if hits.Load() != 1 || afterSession.Windows[1].UsedPercent != 64 || afterFooter.Windows[1].UsedPercent != 64 || *afterSession.ObservedAt != later.Unix() || *afterFooter.ObservedAt != later.Unix() {
		t.Fatalf("recorded update did not sync: session=%+v footer=%+v hits=%d", afterSession, afterFooter, hits.Load())
	}
	// Failed explicit read preserves the last known windows marked stale.
	s.RecordGemini(later.Add(time.Second), nil, "unavailable")
	failed := s.Gemini(later.Add(time.Second))
	if !failed.Stale || failed.Problem != "unavailable" || len(failed.Windows) != 2 || failed.Windows[1].UsedPercent != 64 {
		t.Fatalf("failed record lost last good windows: %+v", failed)
	}
}
