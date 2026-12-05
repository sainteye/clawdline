package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/jiraissues"
	"github.com/sainteye/clawdline/internal/app/issuesync"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// JiraAdapter adapts internal/adapters/jiraissues to httptransport.JiraPort.
type JiraAdapter struct {
	dir    string
	mu     sync.Mutex
	client *jiraissues.Client
}

var errJiraCredentialUnwritable = errors.New("jira credential unwritable")

func NewJiraAdapter(dir string) *JiraAdapter {
	return &JiraAdapter{dir: dir}
}

func (a *JiraAdapter) store() jiraissues.Store {
	return jiraissues.Store{Dir: filepath.Join(a.dir, "integrations", "jira")}
}

func (a *JiraAdapter) httpClient() *jiraissues.Client {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.client == nil {
		a.client = jiraissues.NewClient()
	}
	return a.client
}

func (a *JiraAdapter) Status() httptransport.JiraStatus {
	cred, err := a.store().Load()
	switch {
	case err == nil:
		return httptransport.JiraStatus{State: "connected", Site: cred.Site, Email: cred.Email, Account: cred.Account}
	case errors.Is(err, jiraissues.ErrNotConnected):
		return httptransport.JiraStatus{State: "disconnected"}
	default:
		return httptransport.JiraStatus{State: "failed", Error: "jira_credential_unreadable"}
	}
}

func (a *JiraAdapter) ConnectedSite() (string, bool) {
	cred, err := a.store().Load()
	if err != nil {
		return "", false
	}
	return cred.Site, true
}

func (a *JiraAdapter) Connect(ctx context.Context, site, email, token string) (httptransport.JiraStatus, error) {
	cred := jiraissues.Credential{Site: site, Email: email, Token: token}
	account, err := a.httpClient().Myself(ctx, cred)
	if err != nil {
		return httptransport.JiraStatus{}, err
	}
	cred.Account = account
	if err := a.store().Save(cred); err != nil {
		return httptransport.JiraStatus{}, errJiraCredentialUnwritable
	}
	return a.Status(), nil
}

func (a *JiraAdapter) Disconnect() error {
	return a.store().Delete()
}

func (a *JiraAdapter) Projects(ctx context.Context) (string, any, error) {
	cred, err := a.store().Load()
	if err != nil {
		return "", nil, jiraissues.ErrNotConnected
	}
	projects, err := a.httpClient().Projects(ctx, cred)
	if err != nil {
		return "", nil, err
	}
	return cred.Site, projects, nil
}

func (a *JiraAdapter) ClassifyError(err error) httptransport.JiraErrorKind {
	switch {
	case errors.Is(err, errJiraCredentialUnwritable):
		return httptransport.JiraErrorCredentialUnwritable
	case errors.Is(err, jiraissues.ErrNotConnected):
		return httptransport.JiraErrorNotConnected
	case errors.Is(err, jiraissues.ErrUnauthorized):
		return httptransport.JiraErrorUnauthorized
	case errors.Is(err, jiraissues.ErrRateLimited):
		return httptransport.JiraErrorRateLimited
	case errors.Is(err, jiraissues.ErrTargetNotFound):
		return httptransport.JiraErrorTargetNotFound
	default:
		return httptransport.JiraErrorUnreachable
	}
}

func (a *JiraAdapter) Tracker() issuesync.Tracker {
	return issuesync.JiraTracker{Store: a.store(), Client: a.httpClient()}
}
