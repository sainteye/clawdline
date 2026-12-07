package projectsops

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/codegraph"
	"github.com/sainteye/clawdline/internal/adapters/opsdocs"
	"github.com/sainteye/clawdline/internal/adapters/projectlinks"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

type testCodeGraphAdapter struct{ b *codegraph.Builder }

func testCodeGraphPort(b *codegraph.Builder) CodeGraphPort { return &testCodeGraphAdapter{b: b} }

func testCodeGraphFactory(stateDir string) func(enabled func() bool) CodeGraphPort {
	return func(enabled func() bool) CodeGraphPort {
		return &testCodeGraphAdapter{b: codegraph.NewBuilder(filepath.Join(stateDir, "integrations", "codegraph"), enabled, nil)}
	}
}

func (a *testCodeGraphAdapter) BuildBodyBytesLimit() int64          { return codegraph.BuildBodyBytesLimit }
func (a *testCodeGraphAdapter) QueryBodyBytesLimit() int64          { return codegraph.QueryBodyBytesLimit }
func (a *testCodeGraphAdapter) QueryBytesLimit() int                { return codegraph.QueryBytesLimit }
func (a *testCodeGraphAdapter) Start(root, key string) (any, error) { return a.b.Start(root, key) }
func (a *testCodeGraphAdapter) View(ctx context.Context, r string) (any, error) {
	return a.b.View(ctx, r)
}
func (a *testCodeGraphAdapter) Query(ctx context.Context, d, q string) (any, error) {
	return a.b.Query(ctx, d, q)
}
func (a *testCodeGraphAdapter) ServiceCount() int64             { return a.b.ServiceCount() }
func (a *testCodeGraphAdapter) Counts() (int64, int64)          { return a.b.Counts() }
func (a *testCodeGraphAdapter) Close(ctx context.Context) error { return a.b.Close(ctx) }
func (a *testCodeGraphAdapter) ErrorCode(err error) (string, bool) {
	var typed codegraph.BuildError
	if errors.As(err, &typed) {
		return string(typed), true
	}
	return "", false
}

type testOpsDocsAdapter struct{ p *opsdocs.Prober }

func testOpsDocsFactory() func(token func(context.Context) string) OpsDocsPort {
	return func(token func(context.Context) string) OpsDocsPort {
		return &testOpsDocsAdapter{p: &opsdocs.Prober{
			Client: &http.Client{Timeout: opsdocs.GitHubProbeMillisecondsLimit * time.Millisecond},
			Token:  token,
		}}
	}
}

func (a *testOpsDocsAdapter) Setup(ctx context.Context, key string) contract.OpsSetup {
	return opsdocs.Setup(ctx, key)
}
func (a *testOpsDocsAdapter) Probe(ctx context.Context, key string, setup *contract.OpsSetup) {
	a.p.Probe(ctx, key, setup)
}
func (a *testOpsDocsAdapter) SetExcluded(ctx context.Context, key string, exclude bool) error {
	return opsdocs.SetExcluded(ctx, key, exclude)
}
func (a *testOpsDocsAdapter) IsNoRepository(err error) bool { return err == opsdocs.ErrNoRepository }
func (a *testOpsDocsAdapter) Cached() int                   { return a.p.Cached() }

type testProjectLinksPort struct {
	cache *projectlinks.Cache
}

func newTestProjectLinksPort() ProjectLinksPort {
	return testProjectLinksPort{cache: projectlinks.NewCache()}
}

func (a testProjectLinksPort) Get(ctx context.Context, cwd string) (ProjectLinksReading, time.Time) {
	read := func(ctx context.Context) projectlinks.Reading {
		home, _ := os.UserHomeDir()
		reader := projectlinks.NewReader(home, nil)
		reader.Registry = projects.RegistryRow
		return reader.Read(ctx, cwd)
	}
	var reading projectlinks.Reading
	var at time.Time
	if a.cache == nil {
		reading, at = read(ctx), time.Now()
	} else {
		reading, at = a.cache.Get(ctx, cwd, read)
	}
	links := make([]contract.ProjectLink, 0, len(reading.Links))
	for _, row := range reading.Links {
		links = append(links, contract.ProjectLink{
			Label: row.Label, URL: row.URL, Kind: row.Kind,
			State: row.State, Status: row.Status, Why: row.Why, Local: row.Local,
			StartedAt: row.StartedAt, TypicalSeconds: row.TypicalSeconds,
			Phase:         row.Phase,
			UnknownReason: contract.ProjectServerUnknown(row.UnknownReason),
		})
	}
	var quiet *contract.ProjectDeployQuiet
	if reading.DeployQuiet != nil {
		quiet = &contract.ProjectDeployQuiet{
			Kind:      contract.ProjectDeployQuietKind(reading.DeployQuiet.Kind),
			State:     reading.DeployQuiet.State,
			Why:       reading.DeployQuiet.Why,
			UpdatedAt: reading.DeployQuiet.UpdatedAt,
		}
	}
	return ProjectLinksReading{
		Links:       links,
		Repo:        contract.ProjectRepository(reading.Repo),
		Unreadable:  contract.ProjectGitFailure(reading.Unreadable),
		DeployQuiet: quiet,
		Truncated:   reading.Truncated,
	}, at
}

func (a testProjectLinksPort) ReadDeploySetup(statusDir, cwd, key string, now float64) (contract.ProjectDeploySetup, contract.ProjectDeployActivity) {
	status := projectlinks.ReadStatus(statusDir, cwd, key, now)
	switch {
	case status.Deploy != nil:
		switch status.Deploy.State {
		case "running":
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityRunning
		case "ok":
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivitySucceeded
		case "fail":
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityFailed
		default:
			return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityUnknown
		}
	case status.DeployQuiet == nil:
		return contract.ProjectDeploySetupMissing, contract.ProjectDeployActivityUnknown
	case status.DeployQuiet.Kind == projectlinks.DeployQuietStateNotDrawn:
		return contract.ProjectDeploySetupReady, contract.ProjectDeployActivityIdle
	case status.DeployQuiet.Kind == projectlinks.DeployQuietNoFile:
		return contract.ProjectDeploySetupMissing, contract.ProjectDeployActivityUnknown
	default:
		return contract.ProjectDeploySetupAttention, contract.ProjectDeployActivityUnknown
	}
}

func (a testProjectLinksPort) Reading() capacity.Reading {
	if a.cache == nil {
		return capacity.Reading{Known: true, Note: "nothing has asked where a project can be opened"}
	}
	return a.cache.Reading()
}
func (a testProjectLinksPort) SetLimit(limit int64) {
	if a.cache != nil {
		a.cache.SetLimit(limit)
	}
}
