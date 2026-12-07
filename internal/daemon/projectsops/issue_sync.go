package projectsops

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	gitadapter "github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/githubissues"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/issuesync"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

// IssueSyncTarget resolves the person's choice for a Project and applies
// IssueSyncGate. It answers nil, true when nothing was chosen. Without an
// authorization it refuses with issue_sync_authorization_required and
// writes nothing: the Console authorizes and sends the same request again.
func (s *Service) IssueSyncTarget(w http.ResponseWriter, r *http.Request, projectPath string, req *workv2.IssueSyncRequest) (*work.IssueTarget, bool) {
	if req == nil {
		return nil, true
	}
	var target work.IssueTarget
	authorized := false
	switch work.IssueProvider(req.Provider) {
	case work.IssueProviderGitHub:
		t, err := githubissues.TargetFor(r.Context(), gitadapter.New(), projectPath)
		if err != nil {
			httptransport.WriteRefusal(w, http.StatusConflict, err.Error(), issueSyncRemoteMessage(err))
			return nil, false
		}
		target, authorized = t, s.GitHubConnection().Authorized()
	case work.IssueProviderJira:
		var site string
		if jira := s.jira; jira != nil {
			site, authorized = jira.ConnectedSite()
		}
		if !authorized {
			httptransport.WriteRefusal(w, http.StatusConflict, "issue_sync_authorization_required", "Connect Jira on this machine before syncing this item.")
			return nil, false
		}
		target = work.IssueTarget{Provider: work.IssueProviderJira, JiraSite: site,
			JiraProject: strings.TrimSpace(req.JiraProject), JiraIssueType: strings.TrimSpace(req.JiraIssueType)}
	default:
		httptransport.WriteRefusal(w, http.StatusBadRequest, "issue_sync_target_invalid", "Issue sync is GitHub or Jira.")
		return nil, false
	}
	if err := work.IssueSyncGate(target, authorized); err != nil {
		var refusal work.RefusalV2
		errors.As(err, &refusal)
		status := http.StatusBadRequest
		if refusal.Code == "issue_sync_authorization_required" {
			status = http.StatusConflict
		}
		httptransport.WriteRefusal(w, status, refusal.Code, refusal.Message)
		return nil, false
	}
	return &target, true
}

func issueSyncRemoteMessage(err error) string {
	switch {
	case errors.Is(err, githubissues.ErrNoRemote):
		return "This Project's repository has no origin remote to open GitHub issues in."
	case errors.Is(err, githubissues.ErrNoRepository):
		return "This Project is not a Git repository."
	case errors.Is(err, githubissues.ErrRemoteNotGitHub):
		return "This Project's origin is not on github.com."
	}
	return "This Project's Git remote could not be read."
}

// issueSyncStore adapts the store's link rows to the reconciler.
type issueSyncStore struct{ s *store.Store }

func (a issueSyncStore) PendingIssueLinks(ctx context.Context, now time.Time, limit int) ([]issuesync.Due, error) {
	rows, err := a.s.Work.Gates.PendingIssueLinks(ctx, now, limit)
	if err != nil {
		return nil, err
	}
	out := make([]issuesync.Due, 0, len(rows))
	for _, d := range rows {
		l := d.Link
		out = append(out, issuesync.Due{Title: d.Title, Description: d.Description, Phase: d.Phase,
			Link: issuesync.Link{ItemID: l.WorkID, Target: l.Target, Observed: l.Observed, ExternalKey: l.ExternalKey,
				URL: l.URL, LastError: l.LastError, Attempts: l.Attempts, NextAttemptAt: l.NextAttemptAt}})
	}
	return out, nil
}

func (a issueSyncStore) RecordIssueSynced(ctx context.Context, id string, r issuesync.Result, at time.Time) error {
	return a.s.Work.Gates.RecordIssueSynced(ctx, id, r.Observed, r.ExternalKey, r.URL, at)
}

func (a issueSyncStore) RecordIssueFailed(ctx context.Context, id, code string, attempts int, next, at time.Time) error {
	return a.s.Work.Gates.RecordIssueFailed(ctx, id, code, attempts, next, at)
}

// issueSyncInterval is how often the reconciler looks without being woken:
// it is what catches an agent's phase change, which nothing wakes it for.
const issueSyncInterval = 15 * time.Second

type issueSyncWorker struct {
	once sync.Once
	wake chan struct{}
}

func (s *Service) issueSyncWorker() *issueSyncWorker {
	s.githubMu.Lock()
	defer s.githubMu.Unlock()
	if s.issueSync == nil {
		s.issueSync = &issueSyncWorker{wake: make(chan struct{}, 1)}
	}
	return s.issueSync
}

// WakeIssueSync asks for a pass now, after a person linked an item.
func (s *Service) WakeIssueSync() {
	select {
	case s.issueSyncWorker().wake <- struct{}{}:
	default:
	}
}

func (s *Service) issueReconciler() *issuesync.Reconciler {
	conn := s.GitHubConnection()
	trackers := map[work.IssueProvider]issuesync.Tracker{
		work.IssueProviderGitHub: issuesync.GitHubTracker{Conn: conn, Client: conn.Client()},
	}
	if jira := s.jira; jira != nil {
		if tracker := jira.Tracker(); tracker != nil {
			trackers[work.IssueProviderJira] = tracker
		}
	}
	return &issuesync.Reconciler{Store: issueSyncStore{s.runtime.Store}, Trackers: trackers}
}

// StartIssueSync runs the reconciler until ctx ends.
func (s *Service) StartIssueSync(ctx context.Context) func() {
	worker := s.issueSyncWorker()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	worker.once.Do(func() {
		r := s.issueReconciler()
		go func() {
			defer close(done)
			ticker := time.NewTicker(issueSyncInterval)
			defer ticker.Stop()
			for {
				if _, err := r.RunOnce(ctx); err != nil && ctx.Err() == nil {
					log.Printf("issue sync: pass failed: %v", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				case <-worker.wake:
				}
			}
		}()
	})
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
}

// issueSyncRoute is POST /v1/issue-sync/<item>/retry: the person's Retry on
// a failed link, which makes it due now.
func (s *Service) issueSyncRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/issue-sync/")
	id, action, ok := strings.Cut(rest, "/")
	if !ok || action != "retry" || id == "" {
		httptransport.WriteRefusal(w, http.StatusNotFound, "not_found", "POST /v1/issue-sync/<item>/retry")
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST")
		return
	}
	found, err := s.runtime.Store.Work.Gates.RetryIssueLink(r.Context(), id, time.Now())
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The retry could not be recorded.")
		return
	}
	if !found {
		httptransport.WriteRefusal(w, http.StatusNotFound, "issue_sync_not_linked", "This item is not synced to an issue.")
		return
	}
	s.WakeIssueSync()
	w.WriteHeader(http.StatusAccepted)
	httptransport.WriteJSON(w, map[string]any{"accepted": true})
}
