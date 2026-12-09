package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// The HTTP handlers, SQLite ledger and Git reads are real; the roster and
// archived records are synthetic. No live daemon, terminal or user store is used.
func intOrchBrokerProjectionFixture(t testing.TB, count int) (*Server, string) {
	t.Helper()
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "LC_ALL=C")
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git: %s %v", b, err)
		}
		return strings.TrimSpace(string(b))
	}
	run("init", "-q", "--initial-branch=main")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", "Initial fixture")
	base := run("rev-parse", "HEAD")
	s := intOrchServer(t)
	st, broker := Store(s), OrchestratorBroker(s)
	state := s.cfg.Dir
	ctx := context.Background()
	for i := 0; i < count; i++ {
		r := brokerstate.Record{Protocol: brokerstate.Protocol, ID: fmt.Sprintf("b9000000-0000-4000-8000-%012d", i), Title: "Archived fixture", Assistant: "claude", State: model.StateSuccess, CreatedAt: time.Unix(1700000000, 0), ProjectDir: repo, Repository: repo,
			Worktree: &brokerstate.Worktree{Repository: repo, Path: filepath.Join(state, "removed", fmt.Sprint(i)), Branch: "removed-delivery", Base: base, Head: base}, Landing: &brokerstate.Landing{State: model.LandingLanded, Target: "main"}}
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Tasks.Broker.SaveBrokerTask(ctx, ledger.BrokerRow{ID: r.ID, Project: repo, Repository: repo, Assistant: r.Assistant, State: string(r.State), CreatedAt: r.CreatedAt, Record: raw}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := proposalstore.NewHandover(st.DB()).MarkReclaim(ctx, ledger.Reclaim{Task: r.ID, Subject: resourcesvc.ReclaimWorktree, Outcome: resourcesvc.ReclaimRemoved, LastAt: time.Now()}, nil); err != nil {
			t.Fatal(err)
		}
	}
	live := brokerstate.Record{Protocol: brokerstate.Protocol, ID: "b9100000-0000-4000-8000-000000000001", Title: "Outstanding fixture", Assistant: "claude", State: model.StateBriefed, ProjectDir: repo, Repository: repo, CreatedAt: time.Unix(1700000001, 0)}
	raw, _ := json.Marshal(live)
	if err := st.Tasks.Broker.SaveBrokerTask(ctx, ledger.BrokerRow{ID: live.ID, Project: repo, Repository: repo, Assistant: live.Assistant, State: string(live.State), CreatedAt: live.CreatedAt, Record: raw}, nil); err != nil {
		t.Fatal(err)
	}
	if records, bad, err := broker.Ledger.Records(ctx); err != nil || len(records) != count+1 || len(bad) != 0 {
		t.Fatalf("fixture records=%d unreadable=%d err=%v", len(records), len(bad), err)
	}
	return s, repo
}

func BenchmarkBrokerHistoryHTTP(b *testing.B) {
	for _, route := range []string{"inflight", "inventory"} {
		b.Run(route, func(b *testing.B) {
			s, repo := intOrchBrokerProjectionFixture(b, 128)
			_, machine := intOrchTokens(b, s)
			server := httptest.NewServer(s.Handler())
			defer server.Close()
			endpoint := server.URL + "/v1/orchestrator/" + route + "?project=" + url.QueryEscape(repo)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				req, err := http.NewRequest(http.MethodGet, endpoint, nil)
				if err != nil {
					b.Fatal(err)
				}
				req.Host = "127.0.0.1:7757"
				req.Header.Set("X-Clawdline-Orchestrator", machine)
				resp, err := server.Client().Do(req)
				if err != nil {
					b.Fatal(err)
				}
				raw, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil || resp.StatusCode != 200 {
					b.Fatalf("response=%d err=%v body=%s", resp.StatusCode, err, raw)
				}
				var body map[string]json.RawMessage
				if err := json.Unmarshal(raw, &body); err != nil {
					b.Fatal(err)
				}
				field := "inflight"
				if route == "inventory" {
					field = "live"
				}
				var rows []struct {
					ID   string `json:"id"`
					Task string `json:"task"`
				}
				if err := json.Unmarshal(body[field], &rows); err != nil || len(rows) != 1 {
					b.Fatalf("fixture membership: rows=%d err=%v", len(rows), err)
				}
			}
		})
	}
}

func TestInflightProjectResolutionAndAliases(t *testing.T) {
	s, repo := intOrchBrokerProjectionFixture(t, 2)
	_, machine := intOrchTokens(t, s)
	h := s.Handler()
	for _, query := range []string{"project=" + url.QueryEscape(repo), "project_dir=" + url.QueryEscape(repo)} {
		rec := intOrchServe(h, intOrchRequest(http.MethodGet, "/v1/orchestrator/inflight?"+query, "", "", machine, ""))
		var body struct {
			Repository string `json:"repository"`
			Inflight   []any  `json:"inflight"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 200 || body.Repository != repo || len(body.Inflight) != 1 {
			t.Fatalf("query=%s code=%d body=%s err=%v", query, rec.Code, rec.Body.String(), err)
		}
	}
	for _, project := range []string{"", "relative", t.TempDir()} {
		rec := intOrchServe(h, intOrchRequest(http.MethodGet, "/v1/orchestrator/inflight?project="+url.QueryEscape(project), "", "", machine, ""))
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"bad_request"`) {
			t.Fatalf("invalid project response=%d %s", rec.Code, rec.Body.String())
		}
	}
}

// The repository-wide route must not build the full cleanup inventory just
// to resolve a project before asking for outstanding work.
func TestInflightHTTPReadsOnlyOutstandingWork(t *testing.T) {
	s, repo := intOrchBrokerProjectionFixture(t, 8)
	_, machine := intOrchTokens(t, s)
	h := s.Handler()
	trace := filepath.Join(t.TempDir(), "trace.jsonl")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	rec := intOrchServe(h, intOrchRequest(http.MethodGet, "/v1/orchestrator/inflight?project="+url.QueryEscape(repo), "", "", machine, ""))
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	commands := 0
	for _, line := range bytes.Split(data, []byte("\n")) {
		var e struct {
			Event string `json:"event"`
		}
		if json.Unmarshal(line, &e) == nil && e.Event == "start" {
			commands++
		}
	}
	if commands != 1 {
		t.Fatalf("ran %d Git commands; want only project resolution", commands)
	}
}
