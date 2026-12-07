package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/sessions"
	"github.com/sainteye/clawdline/internal/domain/session"
)

type intOrchRcController struct {
	sends      int
	fail       bool
	reads      int
	images     int
	interrupts int
	selections int
	expect     string
	menu       *session.Menu
}

func (c *intOrchRcController) SendRemote(ctx context.Context, s session.Session, text string, check func() error) error {
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	c.sends++
	if c.fail {
		return errors.New("Remote Control outcome unknown")
	}
	return nil
}
func (c *intOrchRcController) Page(ctx context.Context, s session.Session, limit int, before, after int64, revision string) (contract.TranscriptPage, error) {
	c.reads++
	return contract.TranscriptPage{ID: s.ID, Evidence: contract.EvidenceTranscript, Signature: "rc-fixture", Entries: []contract.TranscriptEntry{{Role: "error", Text: "Weekly quota exhausted"}}}, nil
}
func intOrchRcServer(t *testing.T, c *intOrchRcController) (*Server, string) {
	row := session.Session{ID: "claude-remote:42:cse_fixture", RemoteSessionID: "cse_fixture", PID: 42, Backend: session.BackendClaudeRemote, Assistant: session.AssistantClaude}
	s := intOrchServer(t)
	s.SetRemoteControl(c)
	s.ConfigureInventory(app.Inventory{Process: intOrchRcProcesses{row}})
	s.sessionService().(*sessions.Service).BindRuntime(SessionRuntimeFor(s))
	return s, row.ID
}

type intOrchRcProcesses struct{ row session.Session }

func (p intOrchRcProcesses) Scan(context.Context) (session.Inventory, error) {
	return session.Inventory{Sessions: []session.Session{p.row}, Complete: true, Provenance: "ps"}, nil
}
func (c *intOrchRcController) SendRemoteImages(ctx context.Context, row session.Session, text string, images []string, check func() error) error {
	c.images += len(images)
	return c.SendRemote(ctx, row, text, check)
}
func (c *intOrchRcController) InspectRemote(context.Context, session.Session) (*session.Menu, error) {
	c.reads++
	if c.fail {
		return nil, errors.New("unknown")
	}
	return c.menu, nil
}
func (c *intOrchRcController) SelectRemote(ctx context.Context, row session.Session, n int, expect string, check func() error) error {
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	c.selections++
	c.expect = expect
	return nil
}
func (c *intOrchRcController) InterruptRemote(ctx context.Context, row session.Session, check func() error) error {
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	c.interrupts++
	return nil
}
func (c *intOrchRcController) CloseRemote(context.Context, session.Session, func() error) error {
	return errors.New("not requested")
}
func TestRemoteControlHTTPImagesAndPermissionUseDurableReceipts(t *testing.T) {
	c := &intOrchRcController{menu: &session.Menu{Question: "Bash\nfixture", Revision: "fixture-native-permission", Numbered: true, Options: []session.MenuOption{{Number: 1, Label: "Allow once"}, {Number: 2, Label: "Deny"}}}}
	s, id := intOrchRcServer(t, c)
	for i := 0; i < 2; i++ {
		w := intOrchSessionAction(t, s, id, "send", "image-once", `{"text":"fixture","images":["fixture-image"]}`)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "accepted") {
			t.Fatal(w.Body.String())
		}
	}
	if c.images != 1 || c.sends != 1 {
		t.Fatal("image was retried or required pasteboard")
	}
	read := func(query string) contract.SessionInfoReply {
		local, _ := intOrchTokens(t, s)
		w := intOrchServe(s.Handler(), intOrchRequest(http.MethodGet, "/v1/sessions/"+id+"/info"+query, "", local, "", ""))
		var reply contract.SessionInfoReply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatal(w.Body.String())
		}
		return reply
	}
	if read("").Info.RemotePermissionKnown || c.reads != 0 {
		t.Fatal("routine info request posted a control event")
	}
	reply := read("?parts=remote-permission")
	if !reply.Info.RemotePermissionKnown || reply.Info.RemotePermission == nil || reply.Info.RemotePermissionExpect == "" {
		t.Fatal("permission offer missing")
	}
	body, _ := json.Marshal(contract.KeyRequest{Key: "1", Expect: reply.Info.RemotePermissionExpect})
	for i := 0; i < 2; i++ {
		w := intOrchSessionAction(t, s, id, "key", "permission-once", string(body))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "accepted") {
			t.Fatal(w.Body.String())
		}
	}
	if c.selections != 1 || c.expect != session.MenuFingerprint(*c.menu) {
		t.Fatal("answer lost fingerprint or was retried")
	}
	for i := 0; i < 2; i++ {
		w := intOrchSessionAction(t, s, id, "interrupt", "interrupt-once", `{}`)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	if c.interrupts != 1 {
		t.Fatal("interrupt was retried")
	}
	c.fail = true
	if read("?parts=remote-permission").Info.RemotePermissionKnown {
		t.Fatal("unknown permission treated as no pending request")
	}
}
