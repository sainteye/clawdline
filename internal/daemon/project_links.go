package daemon

import (
	"context"
	"os"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projectlinks"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type projectLinksAdapter struct {
	cache *projectlinks.Cache
}

func newProjectLinksAdapter() httptransport.ProjectLinksPort {
	return projectLinksAdapter{cache: projectlinks.NewCache()}
}

// Get walks project links using a fresh reader per walk so the current home
// directory is always respected (the cache still bounds walk frequency).
func (a projectLinksAdapter) Get(ctx context.Context, cwd string) (httptransport.ProjectLinksReading, time.Time) {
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
	return httptransport.ProjectLinksReading{
		Links:       wireProjectLinks(reading.Links),
		Repo:        contract.ProjectRepository(reading.Repo),
		Unreadable:  contract.ProjectGitFailure(reading.Unreadable),
		DeployQuiet: wireProjectDeployQuiet(reading.DeployQuiet),
		Truncated:   reading.Truncated,
	}, at
}

func (a projectLinksAdapter) ReadDeploySetup(statusDir, cwd, key string, now float64) (contract.ProjectDeploySetup, contract.ProjectDeployActivity) {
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

func (a projectLinksAdapter) Reading() capacity.Reading {
	if a.cache == nil {
		return capacity.Reading{Known: true, Note: "nothing has asked where a project can be opened"}
	}
	return a.cache.Reading()
}

func (a projectLinksAdapter) SetLimit(limit int64) {
	if a.cache != nil {
		a.cache.SetLimit(limit)
	}
}

func wireProjectLinks(rows []projectlinks.Link) []contract.ProjectLink {
	out := make([]contract.ProjectLink, 0, len(rows))
	for _, row := range rows {
		out = append(out, contract.ProjectLink{
			Label: row.Label, URL: row.URL, Kind: row.Kind,
			State: row.State, Status: row.Status, Why: row.Why, Local: row.Local,
			StartedAt: row.StartedAt, TypicalSeconds: row.TypicalSeconds,
			Phase:         row.Phase,
			UnknownReason: contract.ProjectServerUnknown(row.UnknownReason),
		})
	}
	return out
}

// wireProjectDeployQuiet carries the reason a repository on GitHub still has
// no deploy row without translating the producer's own words.
func wireProjectDeployQuiet(quiet *projectlinks.DeployQuiet) *contract.ProjectDeployQuiet {
	if quiet == nil {
		return nil
	}
	return &contract.ProjectDeployQuiet{
		Kind:      contract.ProjectDeployQuietKind(quiet.Kind),
		State:     quiet.State,
		Why:       quiet.Why,
		UpdatedAt: quiet.UpdatedAt,
	}
}
