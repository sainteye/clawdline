package http

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectlinks"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	psync "github.com/sainteye/clawdline/internal/adapters/projectsync"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	domain "github.com/sainteye/clawdline/internal/domain/projectsync"
)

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

type testProjectSyncPort struct {
	svc *psync.Service
}

func testProjectSyncFactory() ProjectSyncFactory {
	return func(deps ProjectSyncDeps) ProjectSyncPort {
		return testProjectSyncPort{svc: &psync.Service{
			Mirror:    deps.Mirror,
			Icon:      deps.Icon,
			CloneRoot: deps.CloneRoot,
			Register:  deps.Register,
			Checkouts: func(ctx context.Context) []psync.Checkout {
				rows := deps.Checkouts(ctx)
				out := make([]psync.Checkout, len(rows))
				for i, row := range rows {
					out[i] = psync.Checkout{Path: row.Path, Label: row.Label}
				}
				return out
			},
		}}
	}
}

type mappedTestProjectSyncError struct {
	sentinel error
	err      error
}

func (e mappedTestProjectSyncError) Error() string   { return e.err.Error() }
func (e mappedTestProjectSyncError) Unwrap() []error { return []error{e.sentinel, e.err} }

func mapTestProjectSyncError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, psync.ErrNotOffered):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncNotOffered, err: err}
	case errors.Is(err, psync.ErrSourceMismatch):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncSourceMismatch, err: err}
	case errors.Is(err, psync.ErrCloneTarget):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncCloneTarget, err: err}
	case errors.Is(err, psync.ErrCloneBusy):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncCloneBusy, err: err}
	case errors.Is(err, psync.ErrInvalid):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncInvalid, err: err}
	case errors.Is(err, psync.ErrNoCloneRoot):
		return mappedTestProjectSyncError{sentinel: ErrProjectSyncNoCloneRoot, err: err}
	default:
		return err
	}
}

func (a testProjectSyncPort) Manifest(ctx context.Context) domain.Manifest {
	return a.svc.Manifest(ctx)
}
func (a testProjectSyncPort) Entry(ctx context.Context, repo string) (domain.Entry, error) {
	entry, err := a.svc.Entry(ctx, repo)
	return entry, mapTestProjectSyncError(err)
}
func (a testProjectSyncPort) State() any                       { return a.svc.State() }
func (a testProjectSyncPort) Detach(repo string) (bool, error) { return a.svc.Detach(repo) }
func (a testProjectSyncPort) MirrorCount() (int64, bool) {
	if a.svc == nil || a.svc.Mirror == nil {
		return 0, false
	}
	return a.svc.Mirror.Count(), true
}
func (a testProjectSyncPort) CloneCount() int64 { return int64(len(a.svc.State().Clones)) }
func (a testProjectSyncPort) Apply(ctx context.Context, req ProjectSyncApplyRequest) (any, error) {
	res, err := a.svc.Apply(ctx, psync.ApplyRequest{
		Source:        req.Source,
		Project:       req.Project,
		Clone:         req.Clone,
		ReplaceSource: req.ReplaceSource,
	})
	return res, mapTestProjectSyncError(err)
}
