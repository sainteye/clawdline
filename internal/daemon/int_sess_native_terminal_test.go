package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type intSessNativeHTTPPane struct{ *intSessPane }

func (h *intSessNativeHTTPPane) NativeTerminalIdentity(context.Context, session.Session) (string, error) {
	return "verified-cli:birth", nil
}

func TestIntSessNativeTerminalUsesRealHTTPAdmissionAndIdempotentReceipts(t *testing.T) {
	s := intSessNew(t)
	p := intSessWaitingPane("%4", "Select a model\n> current\n  next")
	h := &intSessNativeHTTPPane{p}
	hosts := []ports.TerminalHost{h}
	s.intSessConfigureInventory(app.Inventory{Terminals: hosts, Screen: p})
	handler := s.Handler()
	_, sender := intSessDevice(t, s, "phone", true)
	path := "/v1/sessions/%254/native-terminal"
	unauth := intSessCall{method: http.MethodGet, path: path}.intSessDo(handler)
	if unauth.Code == 200 {
		t.Fatal("unauthenticated terminal read")
	}
	headers := map[string]string{"Authorization": "Bearer " + sender, "Content-Type": "application/json"}
	read := intSessCall{method: http.MethodGet, path: path, headers: headers}.intSessDo(handler)
	if read.Code != 200 {
		t.Fatalf("%d %s", read.Code, read.Body)
	}
	var frame app.NativeTerminalFrame
	if err := json.Unmarshal(read.Body.Bytes(), &frame); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(app.NativeTerminalInput{Expect: frame.Expect, Key: "down"})
	headers["Idempotency-Key"] = "native-key-1"
	for i := 0; i < 2; i++ {
		sent := intSessCall{method: http.MethodPost, path: path, headers: headers, body: string(raw)}.intSessDo(handler)
		if sent.Code != 200 {
			t.Fatalf("%d %s", sent.Code, sent.Body)
		}
	}
	if got := p.intSessDone(); len(got) != 1 || got[0] != "key:\x1b[B" {
		t.Fatalf("%q", got)
	}
	forbidden := intSessCall{method: http.MethodPost, path: path, body: string(raw), headers: map[string]string{"Content-Type": "application/json"}}.intSessDo(handler)
	if forbidden.Code == 200 || len(p.intSessDone()) != 1 {
		t.Fatal("unauthenticated input reached the CLI")
	}
}
