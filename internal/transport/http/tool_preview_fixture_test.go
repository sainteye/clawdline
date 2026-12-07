package http

import (
	"net/http"
	"testing"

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
}

func newSquadFixture(t *testing.T) *squadFixture {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := &Server{cfg: config.Config{Dir: dir, Port: 7757}, store: st}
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
		sender: sender}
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
