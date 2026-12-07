package http

import (
	"net/http"
	"testing"
)

func TestRefusalStatsNamesCodegraphRoutes(t *testing.T) {
	// Verify codegraph stays named in routeKey instead of collapsing to /:id
	if got := routeKey(http.MethodGet, "/v1/sessions/", "/v1/sessions/s1/codegraph"); got != "GET /v1/sessions/:id/codegraph" {
		t.Fatalf("routeKey for session codegraph = %q", got)
	}
	if got := routeKey(http.MethodGet, "/v1/projects/", "/v1/projects/p1/codegraph"); got != "GET /v1/projects/:id/codegraph" {
		t.Fatalf("routeKey for project codegraph = %q", got)
	}

}
