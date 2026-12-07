package http

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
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

// ProjectLinksPort abstracts cached link discovery and static deploy status
// reads so transport/http does not import internal/adapters/projectlinks.
type ProjectLinksPort interface {
	Get(ctx context.Context, cwd string) (ProjectLinksReading, time.Time)
	ReadDeploySetup(statusDir, cwd, key string, now float64) (contract.ProjectDeploySetup, contract.ProjectDeployActivity)
	Reading() capacity.Reading
	SetLimit(limit int64)
}

// linksPath recognises GET /v1/sessions/{id}/links and returns the id.
func linksPath(r *http.Request) (string, bool) {
	return sessionVerbIs(r, "links", http.MethodGet)
}

// sessionLinksRoute answers the Links sheet: everything this project has an
// address for (links.schema.json).
//
// A route rather than a field on the session list: the list goes out on the
// event stream on every change, and computing links invokes git and file reads.
func (s *Server) sessionLinksRoute(w http.ResponseWriter, r *http.Request, id string) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	item, err := s.actions().FindForRead(ctx, id)
	if err != nil {
		writeActionRefusal(w, err)
		return
	}
	if strings.TrimSpace(item.CWD) == "" {
		writeRefusal(w, http.StatusNotFound, "not_found",
			"Could not find that session's working directory")
		return
	}
	reading, at := s.projectLinks(ctx, item.CWD)
	reply := contract.ProjectLinksReply{
		Links:       reading.Links,
		ObservedAt:  seconds(at),
		Repository:  reading.Repo,
		Unreadable:  reading.Unreadable,
		DeployQuiet: reading.DeployQuiet,
		Truncated:   reading.Truncated,
	}
	writeJSON(w, reply)
}

// projectLinks is the one way in to the projection, used by this route and by
// `/info`. A server built without a links port answers an empty reading.
func (s *Server) projectLinks(ctx context.Context, cwd string) (ProjectLinksReading, time.Time) {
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

// linksReading is the `cache.session_links` row. A server built without the
// projection has walked nobody's directory, which is a known zero.
func (s *Server) linksReading() capacity.Reading {
	if s.links == nil {
		return capacity.Reading{Known: true, Note: "nothing has asked where a project can be opened"}
	}
	return s.links.Reading()
}
