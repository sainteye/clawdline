package projectsops

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/githubissues"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// fakeIssues is GitHub's issues API for one repository.
type fakeIssues struct {
	mu     sync.Mutex
	issues map[int]map[string]any
}

func (f *fakeIssues) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		base := "/repos/octo/widgets/issues"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base:
			var rows []map[string]any
			for _, i := range f.issues {
				rows = append(rows, i)
			}
			json.NewEncoder(w).Encode(rows)
		case r.Method == http.MethodPost && r.URL.Path == base:
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			n := len(f.issues) + 1
			body["number"], body["state"] = n, "open"
			body["html_url"] = "https://github.com/octo/widgets/issues/" + strconv.Itoa(n)
			f.issues[n] = body
			json.NewEncoder(w).Encode(body)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, base+"/"):
			n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, base+"/"))
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			f.issues[n]["state"], f.issues[n]["state_reason"] = body["state"], body["state_reason"]
			json.NewEncoder(w).Encode(f.issues[n])
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}
}

func gitRepoWithRemote(t *testing.T, dir, remote string) {
	t.Helper()
	os.RemoveAll(filepath.Join(dir, ".git"))
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", remote}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func TestASyncedItemOpensItsIssueAtImplementationAndClosesItWhenDone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	f := newProjectFixture(t, Options{})
	s := f.service
	gitRepoWithRemote(t, f.root, "git@github.com:octo/widgets.git")

	fake := &fakeIssues{issues: map[int]map[string]any{}}
	gh := httptest.NewServer(fake.handler(t))
	defer gh.Close()
	client := githubissues.NewClient()
	client.HTTP, client.OAuthURL, client.APIURL = gh.Client(), gh.URL, gh.URL
	tokens := filepath.Join(t.TempDir(), "github")
	s.githubConn = githubissues.NewConnection(client, tokens)

	ctx := t.Context()
	system := &app.WorkSystemV2{Store: daemonports.NewWorkV2Repository(s.runtime.Store)}
	targetRequest := &workv2.IssueSyncRequest{Provider: "github"}
	request := httptest.NewRequest(http.MethodPost, "/v1/work/v2/items", nil)
	refused := httptest.NewRecorder()
	if _, ok := s.IssueSyncTarget(refused, request, f.root, targetRequest); ok || refused.Code != http.StatusConflict ||
		httptransport.ExtractRefusalCode(refused.Body.Bytes()) != "issue_sync_authorization_required" {
		t.Fatalf("unauthorized target: %d %s", refused.Code, refused.Body)
	}
	if err := (githubissues.TokenStore{Dir: tokens}).Save(githubissues.Token{AccessToken: "tok", Login: "octocat"}); err != nil {
		t.Fatal(err)
	}
	target, ok := s.IssueSyncTarget(httptest.NewRecorder(), request, f.root, targetRequest)
	if !ok || target.Repo != "octo/widgets" {
		t.Fatalf("authorized target: %+v", target)
	}
	created, err := system.Create(ctx, app.NewWorkV2{ProjectID: f.place, ProjectPath: f.root,
		Kind: work.KindIssue, Title: "Login fails", Description: "Steps.", Actor: "local", IssueTarget: target}, nil)
	if err != nil || created.IssueLink == nil {
		t.Fatalf("create linked item: %+v (%v)", created, err)
	}
	id := created.Item.ID
	pass := func() int {
		t.Helper()
		n, err := s.issueReconciler().RunOnce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := pass(); n != 0 || len(fake.issues) != 0 {
		t.Fatalf("an unstarted item made %d calls", n)
	}

	const conversation = "10000000-0000-4000-8000-000000000004"
	assigned, err := system.Assign(ctx, id, app.AssignWorkV2{
		ExpectedVersion: created.Item.Version, Mode: "existing_session", SessionID: conversation,
		TerminalID: "pane-4", Assistant: "codex", Actor: "local",
	}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := system.Advance(ctx, id, app.AdvanceWorkV2{ExpectedVersion: assigned.Item.Version,
		SessionID: conversation, Next: work.PhaseImplementing, Actor: conversation}, nil); err != nil {
		t.Fatal(err)
	}
	if n := pass(); n != 1 || len(fake.issues) != 1 || fake.issues[1]["title"] != "Login fails" ||
		!strings.Contains(fake.issues[1]["body"].(string), "clawdline:item:"+id) {
		t.Fatalf("implementation opened %v after %d calls", fake.issues, n)
	}
	// A pass after the issue is open owes nothing, and a lost answer would
	// find the issue by its marker rather than open another.
	if n := pass(); n != 0 {
		t.Fatalf("an open issue on a working item made %d calls", n)
	}
	read, err := system.Item(ctx, id)
	if err != nil || read.IssueLink == nil || read.IssueLink.Observed != work.IssueOpen || read.IssueLink.ExternalKey != "#1" {
		t.Fatalf("item after opening: %+v (%v)", read.IssueLink, err)
	}
	retry := f.request(http.MethodPost, "/v1/issue-sync/"+id+"/retry", "{}", "", f.local)
	if retry.Code != http.StatusAccepted {
		t.Fatalf("retry: %d %s", retry.Code, retry.Body)
	}
	if _, err := system.Complete(ctx, id, read.Item.Version, "local", "Fixed", nil); err != nil {
		t.Fatal(err)
	}
	if n := pass(); n != 1 || fake.issues[1]["state"] != "closed" || fake.issues[1]["state_reason"] != "completed" {
		t.Fatalf("done left %v", fake.issues[1])
	}
}
