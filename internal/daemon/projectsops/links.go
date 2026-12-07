package projectsops

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// ProjectLinksReading is the wire-ready projection of a project's links and
// deploy status, decoupled from internal/adapters/projectlinks.
type ProjectLinksReading struct {
	Links       []contract.ProjectLink
	Repo        contract.ProjectRepository
	Unreadable  contract.ProjectGitFailure
	DeployQuiet *contract.ProjectDeployQuiet
	Truncated   bool
}

// ProjectLinksPort supplies cached link discovery and static deploy status.
type ProjectLinksPort interface {
	Get(ctx context.Context, cwd string) (ProjectLinksReading, time.Time)
	ReadDeploySetup(statusDir, cwd, key string, now float64) (contract.ProjectDeploySetup, contract.ProjectDeployActivity)
	Reading() capacity.Reading
	SetLimit(limit int64)
}

// sessionLinksRoute answers the Links sheet: everything this project has an
// address for (links.schema.json).
//
// A route rather than a field on the session list: the list goes out on the
// event stream on every change, and computing links invokes git and file reads.
func (s *Service) sessionLinksRoute(w http.ResponseWriter, r *http.Request, id string) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	item, err := s.runtime.FindSessionForRead(ctx, id)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	if strings.TrimSpace(item.CWD) == "" {
		httptransport.WriteRefusal(w, http.StatusNotFound, "not_found",
			"Could not find that session's working directory")
		return
	}
	httptransport.WriteJSON(w, s.projectLinksReply(ctx, item.CWD))
}

func (s *Service) projectLinksReply(ctx context.Context, cwd string) contract.ProjectLinksReply {
	reading, at := s.projectLinks(ctx, cwd)
	return contract.ProjectLinksReply{
		Links:       reading.Links,
		ObservedAt:  seconds(at),
		Repository:  reading.Repo,
		Unreadable:  reading.Unreadable,
		DeployQuiet: reading.DeployQuiet,
		Truncated:   reading.Truncated,
	}
}

// projectLinks is the shared projection for Links, Session info, and devstacks.
func (s *Service) projectLinks(ctx context.Context, cwd string) (ProjectLinksReading, time.Time) {
	if s.links == nil {
		return ProjectLinksReading{Links: []contract.ProjectLink{}}, time.Now()
	}
	return s.links.Get(ctx, cwd)
}

// deployRows is the Swift app's `/info` filter: the `links` rows a status line
// draws a chip from, unchanged, so a state means there what it means in the
// sheet.
func deployRows(rows []contract.ProjectLink) []contract.ProjectLink {
	out := make([]contract.ProjectLink, 0, len(rows))
	for _, row := range rows {
		switch row.Kind {
		case "deploy", "ci", "run":
			out = append(out, row)
		}
	}
	return out
}

func seconds(at time.Time) float64 {
	return float64(at.UnixMilli()) / 1000
}

// LinksReading is the `cache.session_links` row. A server built without the
// projection has walked nobody's directory, which is a known zero.
func (s *Service) LinksReading() capacity.Reading {
	if s.links == nil {
		return capacity.Reading{Known: true, Note: "nothing has asked where a project can be opened"}
	}
	return s.links.Reading()
}

// FillSessionLinks uses the same Project projection for Session info and Links.
func (s *Service) FillSessionLinks(ctx context.Context, cwd string, info *contract.SessionInfo) {
	reply := s.projectLinksReply(ctx, cwd)
	info.Links = reply.Links
	info.Deploy = deployRows(info.Links)
	info.LinksObservedAt = reply.ObservedAt
	info.Repository = reply.Repository
	info.RepositoryUnreadable = reply.Unreadable
	info.DeployQuiet = reply.DeployQuiet
}

// ReadDeploySetup reports cached deployment setup without running Git or probing ports.
func (s *Service) ReadDeploySetup(statusDir, cwd, key string, now float64) (contract.ProjectDeploySetup, contract.ProjectDeployActivity) {
	if s.links == nil {
		return contract.ProjectDeploySetupMissing, contract.ProjectDeployActivityUnknown
	}
	return s.links.ReadDeploySetup(statusDir, cwd, key, now)
}
