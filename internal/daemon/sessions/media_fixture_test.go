package sessions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func newMediaTestService(t *testing.T, items ...session.Session) *Service {
	t.Helper()
	svc := New(Options{StateDir: t.TempDir()})
	t.Cleanup(func() { _ = svc.Close() })
	find := func(_ context.Context, id string) (session.Session, error) {
		for _, item := range items {
			if item.ID == id {
				return item, nil
			}
		}
		return session.Session{}, app.Refusal{Code: "not_found", Detail: "No session named that"}
	}
	svc.runtime.FindForRead = find
	svc.runtime.Media.Find = find
	svc.runtime.Media.RecordPath = transcript.NewHost().RecordPath
	return svc
}

type mediaCall struct {
	method, path, body string
	headers            map[string]string
}

func (c mediaCall) do(handler http.Handler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(c.method, "http://127.0.0.1:7757"+c.path, strings.NewReader(c.body))
	for name, value := range c.headers {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// transcriptPage is the newest `limit` entries of one session's own record.
func (s *Service) transcriptPage(id string, item session.Session, limit int) contract.TranscriptPage {
	return s.transcriptPageBefore(id, item, limit, 0)
}

func (s *Service) transcriptPageBefore(id string, item session.Session, limit int, before int64, revision ...string) contract.TranscriptPage {
	return s.transcriptPageBeforeView(id, item, limit, before, false, revision...)
}

func (s *Service) transcriptPageBeforeView(id string, item session.Session, limit int, before int64, compact bool, revision ...string) contract.TranscriptPage {
	return s.transcriptPageBeforeProjection(id, item, limit, before, compact, false, revision...)
}

// transcriptPageAfter is the rows appended at or after the byte cursor
// `after`, oldest first, for a page that already holds everything before it.
// It answers stale, and the route refuses the cursor, whenever merging these
// rows could show something a whole read would not: a cursor that no longer
// meets the record, more new rows than one page, rows the byte budget would
// cut, or a record that could not be read at all. NextBefore is left out: the
// page keeps the one its whole read gave it.
func (s *Service) transcriptPageAfter(id string, item session.Session, limit int, after int64, revision ...string) (contract.TranscriptPage, bool) {
	return s.transcriptPageAfterView(id, item, limit, after, false, revision...)
}

func (s *Service) transcriptPageAfterView(id string, item session.Session, limit int, after int64, compact bool, revision ...string) (contract.TranscriptPage, bool) {
	return s.transcriptPageAfterProjection(id, item, limit, after, compact, false, revision...)
}
