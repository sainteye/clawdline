package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// SessionModuleFixture is the real Sessions module mounted by external tests
// on transport fixtures that own the broker or provider under test.
type SessionModuleFixture interface {
	RouteModule
	SessionService
	BindRuntime(SessionRuntime)
	Close() error
	ServeTranscript(http.ResponseWriter, *http.Request)
	ServeSessionInfo(http.ResponseWriter, *http.Request, string)
	ArtifactsCapacityMeasures() map[string]func() capacity.Reading
}

var newSessionModuleFixture func(string) SessionModuleFixture

func RegisterTestSessionModule(factory func(string) SessionModuleFixture) {
	newSessionModuleFixture = factory
}

type mediaFixtureRowKey struct{}

func (s *Server) sessionFixture() SessionModuleFixture {
	if svc, ok := sessionService(s).(SessionModuleFixture); ok {
		return svc
	}
	svc := newSessionModuleFixture(s.cfg.Dir)
	rt := SessionRuntimeFor(s)
	find := rt.FindForRead
	rt.FindForRead = func(ctx context.Context, id string) (session.Session, error) {
		if row, ok := ctx.Value(mediaFixtureRowKey{}).(session.Session); ok && id == row.ID {
			return row, nil
		}
		return find(ctx, id)
	}
	svc.BindRuntime(rt)
	WithRouteModule(svc)(s)
	WithSessionService(svc)(s)
	WithCapacityArea("artifacts", svc.ArtifactsCapacityMeasures)(s)
	WithCloseHook(svc.Close)(s)
	return svc
}

func testPictureStore(t *testing.T, s *Server) *artifacts.Store {
	t.Helper()
	if s.cfg.Dir == "" {
		s.cfg.Dir = t.TempDir()
	}
	s.sessionFixture()
	return artifacts.NewStore(s.cfg.Dir)
}

func (s *Server) transcriptRoute(w http.ResponseWriter, r *http.Request) {
	s.sessionFixture().ServeTranscript(w, r)
}

func (s *Server) sessionInfoRoute(w http.ResponseWriter, r *http.Request, id string) {
	s.sessionFixture().ServeSessionInfo(w, r, id)
}

func (s *Server) imagesRoute(w http.ResponseWriter, r *http.Request) {
	for _, route := range s.sessionFixture().Routes() {
		if route.Pattern == "/v1/artifacts/images" {
			route.Handle(w, r)
			return
		}
	}
	panic("Sessions did not register the image upload")
}

func (s *Server) transcriptPage(id string, item session.Session, limit int) contract.TranscriptPage {
	return s.transcriptPageBefore(id, item, limit, 0)
}

func (s *Server) transcriptPageBefore(id string, item session.Session, limit int, before int64, revision ...string) contract.TranscriptPage {
	return s.transcriptPageBeforeProjection(id, item, limit, before, false, false, revision...)
}

func (s *Server) transcriptPageBeforeProjection(id string, item session.Session, limit int, before int64, compact, lazy bool, revision ...string) contract.TranscriptPage {
	q := url.Values{"session": {id}, "limit": {strconv.Itoa(limit)}}
	if before > 0 {
		q.Set("before", strconv.FormatInt(before, 10))
	}
	if compact {
		q.Set("view", "tools-v1")
	}
	if lazy {
		q.Set("view", "tools-v2")
	}
	if len(revision) > 0 {
		q.Set("revision", revision[0])
	}
	r := httptest.NewRequest(http.MethodGet, "/v1/transcript?"+q.Encode(), nil)
	r = r.WithContext(context.WithValue(r.Context(), mediaFixtureRowKey{}, item))
	rec := httptest.NewRecorder()
	s.transcriptRoute(rec, r)
	var page contract.TranscriptPage
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil {
		page.Note = strings.TrimSpace(rec.Body.String())
	}
	return page
}
