package configops

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"net/http"
)

func newStoreFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	root := t.TempDir()
	paths := map[string]string{}
	for _, name := range []string{"a", "b"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(path, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		paths[name] = path
	}
	core := &httptransport.SquadCore{Store: st}
	core.PlaceLookup = func(_ context.Context, id string) (projects.Scope, bool) {
		path, ok := paths[id]
		if !ok {
			return projects.Scope{}, false
		}
		return projects.ResolveScope(path)
	}
	core.PlaceList = func(context.Context) []projects.Place {
		return []projects.Place{
			{ID: "a", Path: paths["a"], Label: "Project A"},
			{ID: "b", Path: paths["b"], Label: "Project B"},
		}
	}
	s := New(Options{StateDir: dir})
	s.BindRuntime(Runtime{
		Store: st, SquadCatalog: core.Catalog,
		AdmitPinnedTarget: func(http.ResponseWriter, *http.Request, string) bool { return true },
		FindSession: func(context.Context, string) (session.Session, error) {
			return session.Session{}, app.Refusal{Code: "session_not_found", RawDetail: true}
		},
		ExecutionMachine: func() string { return "machine-fixture" },
	})
	return newServiceFixture(t, s)
}

func (f *fixture) ask(method, path, token, body, key string) (int, string) {
	rec := f.callKeyed(method, path, body, token, key)
	return rec.Code, rec.Body.String()
}
