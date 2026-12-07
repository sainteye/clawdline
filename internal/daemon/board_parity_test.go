package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/board"
)

func TestCard3BoardViewerNarrativeProviderParity(t *testing.T) {
	srv := intSessNew(t)
	for _, tc := range []struct {
		method string
		body   string
	}{
		{http.MethodGet, ""},
		{http.MethodPost, `{"operation":"set_enabled","requestId":"board-parity","expectedRevision":0,"enabled":false}`},
	} {
		t.Run(tc.method, func(t *testing.T) {
			rec := httptest.NewRecorder()
			srv.intSessReadRoute(rec, intSessRequest(tc.method, "/v1/board", tc.body, "board-parity"))
			var reply struct {
				Board board.Envelope
				OK    bool
			}
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &reply) != nil {
				t.Fatalf("%s /v1/board: %d %s", tc.method, rec.Code, rec.Body)
			}
			if tc.method == http.MethodPost && (!reply.OK || reply.Board.Revision != 1 || reply.Board.Enabled) {
				t.Fatalf("board write did not apply: %s", rec.Body)
			}
			if got := reply.Board.Viewer.NarrativeProvider; got != "codex" {
				t.Errorf("board.viewer.narrativeProvider = %q, want codex", got)
			}
		})
	}
}
