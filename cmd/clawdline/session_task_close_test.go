package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestSessionTaskCloseUsesTheTaskCredential(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/orchestrator/tasks/"+taskTestID+"/complete" ||
			r.URL.Query().Get("mode") != "close_amendment" || r.Header.Get(beatsvc.HeaderTaskSecret) != taskTestSecret || r.Header.Get("Idempotency-Key") == "" {
			t.Errorf("wrong task-close route or credential: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var body struct {
			Close         session.ReportClose `json:"close"`
			InputRevision int64               `json:"input_revision"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Close.Decision != "ready" || body.InputRevision != 7 {
			t.Errorf("bad close body: %v, %v", body, err)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	var out, stderr bytes.Buffer
	b := &broker{base: srv.URL, client: srv.Client()}
	if code := reportTaskClose(&out, &stderr, b, localTaskTestDir(t), session.ReportClose{Decision: "ready"}, 7, ""); code != 0 {
		t.Fatalf("close report exit %d: %s %s", code, &out, &stderr)
	}
}

func TestRoundReportWithoutDaemonLeavesReceiptUnconfirmed(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	var out, stderr bytes.Buffer
	if code := askCollect(&out, &stderr, taskdir.Finished{TaskID: taskTestID, Secret: taskTestSecret, ReportRound: 2},
		port, http.DefaultClient); code == 0 || stderr.Len() == 0 {
		t.Fatalf("missing confirmation reported as a success: exit %d, %s %s", code, &out, &stderr)
	}
}
