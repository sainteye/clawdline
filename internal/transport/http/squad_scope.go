package http

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/projects"
)

func (s *Server) squadScope(ctx context.Context, placeID, scopeID string) (projects.Scope, error) {
	if placeID != "" && scopeID != "" {
		return projects.Scope{}, errors.New("scope_mismatch")
	}
	if placeID == "" && scopeID == "" {
		return projects.Scope{Kind: "global", ID: "global"}, nil
	}
	if placeID != "" {
		scope, ok := s.squadKnownPlace(ctx, placeID)
		if !ok {
			return projects.Scope{}, errors.New("unknown_project")
		}
		return scope, nil
	}
	ids, err := s.store.SquadScopes(ctx)
	if err != nil {
		return projects.Scope{}, err
	}
	for _, id := range ids {
		if id == scopeID {
			kind := projects.ScopeRepository
			if strings.HasPrefix(id, "place:") {
				kind = projects.ScopePlace
			}
			return projects.Scope{Kind: kind, ID: id}, nil
		}
	}
	for _, p := range s.squadListedPlaces(ctx) {
		if scope, ok := projects.ResolveScope(p.Path); ok && scope.ID == scopeID {
			return scope, nil
		}
	}
	return projects.Scope{}, errors.New("unknown_project")
}

func squadScopeRefusal(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	switch err.Error() {
	case "scope_mismatch":
		writeRefusal(w, http.StatusBadRequest, "scope_mismatch", "Name either place_id or scope_id.")
	case "unknown_project":
		writeRefusal(w, http.StatusNotFound, "unknown_project", "That Project is not known to this machine.")
	default:
		squadFailure(w, err, true)
	}
}
