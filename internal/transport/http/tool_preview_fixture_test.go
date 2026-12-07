package http

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/auth"
)

// squadFixture is a Server over two Projects with local, read-only and Send
// credentials, for transport features that read the squad catalog.
type squadFixture struct {
	h                     http.Handler
	s                     *Server
	local, reader, sender string
	paths                 map[string]string
}

func newSquadFixture(t *testing.T) *squadFixture {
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
	s := &Server{cfg: config.Config{Dir: dir, Port: 7757}, store: st}
	s.SquadCore().PlaceLookup = func(_ context.Context, id string) (projects.Scope, bool) {
		path, ok := paths[id]
		if !ok {
			return projects.Scope{}, false
		}
		return projects.ResolveScope(path)
	}
	s.SquadCore().PlaceList = func(context.Context) []projects.Place {
		return []projects.Place{
			{ID: "a", Path: paths["a"], Label: "Project A"},
			{ID: "b", Path: paths["b"], Label: "Project B"},
		}
	}
	g := s.gate()
	if g.err != nil {
		t.Fatal(g.err)
	}
	local, err := g.auth.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	_, reader, err := g.auth.AddDevice("reader", auth.NewCaps(auth.Read), false)
	if err != nil {
		t.Fatal(err)
	}
	_, sender, err := g.auth.AddDevice("sender", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	return &squadFixture{h: s.Handler(), s: s, local: local, reader: reader,
		sender: sender, paths: paths}
}

func (f *squadFixture) ask(method, path, token, body, key string) (int, string) {
	headers := map[string]string{}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	if body != "" {
		headers["Content-Type"] = "application/json"
	}
	if key != "" {
		headers["Idempotency-Key"] = key
	}
	rec := call{method: method, path: path, body: body, headers: headers}.do(f.h)
	return rec.Code, rec.Body.String()
}
