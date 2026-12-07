package http

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/icon"
)

// mountProjectsFixture is implemented by the external test package so these
// transport fixtures can use the real module without creating an import cycle.
var mountProjectsFixture func(*Server, config.Config, *icon.Registry)

func SetProjectsFixtureMount(mount func(*Server, config.Config, *icon.Registry)) {
	mountProjectsFixture = mount
}

func bindFixtureProjects(s *Server, icons *icon.Registry) {
	if s.projectsOps() == nil {
		mountProjectsFixture(s, s.cfg, icons)
	}
}

// callProjectRoute invokes an already-admitted route in integration fixtures
// treating the transport's gate separately from their shared data assertions.
func callProjectRoute(t *testing.T, s *Server, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	for _, spec := range s.routeTable() {
		if spec.Pattern == routePath(r) {
			spec.handle(w, r)
			return
		}
	}
	t.Fatalf("project fixture does not serve %s", routePath(r))
}

func setFixtureProjectPlaces(t *testing.T, paths ...string) {
	t.Helper()
	data, err := json.Marshal(paths)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "places.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(projects.FixtureEnv, file)
}
