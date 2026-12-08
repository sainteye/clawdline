package cloudhttp

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/peerstore"
	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
)

func TestPeerInboxHTTPRejectsUnpinnedExecutionBeforeReadingStoredBody(t *testing.T) {
	s := New(Options{StateDir: t.TempDir()})
	s.BindRuntime(Runtime{AdmitExecution: func(context.Context, string, string, string) error {
		return errors.New("execution_generation_changed")
	}})
	f := newRouteHarness(t, s)
	st, err := peerstore.Open(filepath.Join(f.dir, cloudkeys.DirName))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const secret = "private peer inbox body"
	if err := st.PutInbox(context.Background(), agenthandoff.InboxItem{
		Request: agenthandoff.Request{RequestID: "peer-request", Target: agenthandoff.Endpoint{
			MachineID: "target-machine", SessionID: "%19",
			ExecutionGeneration: strings.Repeat("a", 32)}},
		Body: secret, At: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	endpoint := "/v1/cloud/peer/inbox?machine_id=target-machine&session_id=" +
		url.QueryEscape("%19") + "&execution_generation=" + strings.Repeat("a", 32)
	for _, tc := range []struct {
		name, token string
		status      int
	}{
		{"unpaired viewer", "", http.StatusUnauthorized},
		{"paired reader with stale execution", f.phone, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.do(http.MethodGet, endpoint, tc.token, "")
			if rec.Code != tc.status || strings.Contains(rec.Body.String(), secret) {
				t.Fatalf("inbox refusal: status=%d body=%q", rec.Code, rec.Body.String())
			}
		})
	}
}
