package http

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// newApprovalComputerFixture is the route fixture with the gate every real
// daemon has.
func newApprovalComputerFixture(t *testing.T) *computerFixture {
	t.Helper()
	f := newComputerFixture(t)
	f.s.computerCtl.skipApproval = false
	wantComputer(t, f.do(t, f.bearer(f.operate), "POST", "/v1/computer/settings", map[string]any{
		"enabled": true, "app_policy_mode": "all_apps"}), 200, "")
	return f
}

func (f *computerFixture) waitPending(t *testing.T) computer.ApprovalRequest {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w := f.do(t, f.bearer(f.operate), "GET", "/v1/computer/status", nil)
		var st struct {
			Pending *computer.ApprovalRequest `json:"pending_approval"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &st)
		if st.Pending != nil {
			return *st.Pending
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no approval became pending")
	return computer.ApprovalRequest{}
}

func (f *computerFixture) goCommand(t *testing.T, tool string) chan *httptest.ResponseRecorder {
	ch := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		ch <- f.do(t, f.asMachine(), "POST", "/v1/computer/commands",
			map[string]any{"conversation": f.conv, "tool": tool, "args": map[string]any{}})
	}()
	return ch
}

func TestComputerApprovalRouteApprovesOnceAndPreviewShowsThePicture(t *testing.T) {
	f := newApprovalComputerFixture(t)
	person := f.bearer(f.operate)
	wantComputer(t, f.do(t, person, "GET", "/v1/computer/preview", nil), 200, "")
	if w := f.do(t, person, "GET", "/v1/computer/preview", nil); !strings.Contains(w.Body.String(), `"available":false`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("empty preview: %s %v", w.Body, w.Header())
	}
	ch := f.goCommand(t, computer.ToolGetDesktopState)
	p := f.waitPending(t)
	if p.Tool != computer.ToolGetDesktopState || p.ActorKind != computer.ActorSession {
		t.Fatalf("pending = %+v", p)
	}
	if n := len(f.driver.called()); n != 0 {
		t.Fatalf("the driver ran %d times before approval", n)
	}
	// Status and stop answer at once while the call waits.
	wantComputer(t, f.do(t, f.asMachine(), "GET", "/v1/computer/status?conversation="+f.conv, nil), 200, "")
	// Read-only devices and Sessions may not answer.
	if w := f.do(t, f.bearer(f.readonly), "POST", "/v1/computer/approval", map[string]any{"id": p.ID, "decision": "once"}); w.Code != 403 {
		t.Fatalf("a read-only device approved: %d %s", w.Code, w.Body)
	}
	if w := f.do(t, f.asMachine(), "POST", "/v1/computer/approval", map[string]any{"id": p.ID, "decision": "once"}); w.Code == 200 {
		t.Fatalf("a Session approved itself: %s", w.Body)
	}
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/approval", map[string]any{"id": "stale", "decision": "once"}), 409, string(computer.CodeTargetStale))
	w := f.do(t, person, "POST", "/v1/computer/approval", map[string]any{"id": p.ID, "decision": "once"})
	wantComputer(t, w, 200, "")
	if strings.Contains(w.Body.String(), "approved_until") || !strings.Contains(w.Body.String(), `"decision":"once"`) {
		t.Fatalf("approval answer: %s", w.Body)
	}
	wantComputer(t, <-ch, 200, "")

	pv := f.do(t, person, "GET", "/v1/computer/preview", nil)
	var view struct {
		Available bool   `json:"available"`
		Seq       uint64 `json:"seq"`
		Image     string `json:"image_base64"`
		MediaType string `json:"media_type"`
		Op        string `json:"op"`
		Width     int    `json:"width"`
	}
	if err := json.Unmarshal(pv.Body.Bytes(), &view); err != nil || !view.Available || view.Seq != 1 || view.Image != "cG5n" ||
		view.MediaType != "image/png" || view.Op != computer.ToolGetDesktopState || view.Width != 10 {
		t.Fatalf("preview: %s", pv.Body)
	}
	if w := f.do(t, f.asMachine(), "GET", "/v1/computer/preview", nil); w.Code == 200 {
		t.Fatalf("a Session read the preview: %s", w.Body)
	}
	st := f.do(t, person, "GET", "/v1/computer/status", nil)
	if !strings.Contains(st.Body.String(), `"last_view":{"seq":1`) || strings.Contains(st.Body.String(), "image_base64") {
		t.Fatalf("status: %s", st.Body)
	}
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/stop", map[string]any{}), 200, "")
	if w := f.do(t, person, "GET", "/v1/computer/preview", nil); !strings.Contains(w.Body.String(), `"available":false`) {
		t.Fatalf("the picture outlived the stop: %s", w.Body)
	}
}

func TestComputerApprovalRouteFifteenMinutesAndDeny(t *testing.T) {
	f := newApprovalComputerFixture(t)
	person := f.bearer(f.operate)
	ch := f.goCommand(t, computer.ToolListApps)
	p := f.waitPending(t)
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/approval", map[string]any{"id": p.ID, "decision": "never"}), 400, string(computer.CodeBadRequest))
	w := f.do(t, person, "POST", "/v1/computer/approval", map[string]any{"id": p.ID, "decision": "15m"})
	wantComputer(t, w, 200, "")
	if !strings.Contains(w.Body.String(), "approved_until") {
		t.Fatalf("15m answer: %s", w.Body)
	}
	wantComputer(t, <-ch, 200, "")
	if st := f.do(t, person, "GET", "/v1/computer/status", nil); !strings.Contains(st.Body.String(), "approved_until") {
		t.Fatalf("status: %s", st.Body)
	}
	// Turning control off ends the window; the next call asks and is denied.
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/settings", map[string]any{"enabled": false}), 200, "")
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/settings", map[string]any{"enabled": true}), 200, "")
	ch = f.goCommand(t, computer.ToolListApps)
	p = f.waitPending(t)
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/approval", map[string]any{"id": p.ID, "decision": "deny"}), 200, "")
	wantComputer(t, <-ch, 403, string(computer.CodeApprovalDenied))
}

func TestComputerApprovalRefusalStatuses(t *testing.T) {
	if computerRefusalStatus(computer.CodeApprovalDenied) != 403 ||
		computerRefusalStatus(computer.CodeApprovalTimeout) != 408 ||
		computerRefusalStatus(computer.CodeScreenLocked) != 409 {
		t.Fatal("approval or screen lock refusals have the wrong HTTP status")
	}
}

func TestComputerScreenLockedRouteRefuses409(t *testing.T) {
	f := newApprovalComputerFixture(t)
	f.s.computerCtl.mu.Lock()
	f.s.computerCtl.bridge = nil
	f.s.computerCtl.screenLocked = func() bool { return true }
	f.s.computerCtl.mu.Unlock()
	w := f.do(t, f.asMachine(), "POST", "/v1/computer/commands", map[string]any{
		"conversation": f.conv, "tool": computer.ToolListApps, "args": map[string]any{},
	})
	wantComputer(t, w, 409, string(computer.CodeScreenLocked))
	st := f.do(t, f.bearer(f.operate), "GET", "/v1/computer/status", nil)
	if strings.Contains(st.Body.String(), "pending_approval") {
		t.Fatalf("screen locked should not create pending approval: %s", st.Body)
	}
}

func TestComputerDriverSettingAndInstallRouting(t *testing.T) {
	f := newApprovalComputerFixture(t)
	var installed []computer.DriverKind
	f.s.computerCtl.mu.Lock()
	f.s.computerCtl.install = func(_ context.Context, _ string, kind computer.DriverKind) error {
		installed = append(installed, kind)
		return nil
	}
	f.s.computerCtl.mu.Unlock()

	person := f.bearer(f.operate)
	// Default engine is agent_desktop.
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/setup/install-driver", map[string]any{}), 200, "")
	if len(installed) != 1 || installed[0] != computer.DriverAgentDesktop {
		t.Fatalf("default install kind = %v, want [agent_desktop]", installed)
	}

	// Switch to cua_driver in settings, then install uses cua_driver.
	w := f.do(t, person, "POST", "/v1/computer/settings", map[string]any{"driver": "cua_driver"})
	wantComputer(t, w, 200, "")
	if !strings.Contains(w.Body.String(), `"driver":"cua_driver"`) {
		t.Fatalf("settings did not persist driver: %s", w.Body)
	}
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/setup/install-driver", map[string]any{}), 200, "")
	if len(installed) != 2 || installed[1] != computer.DriverCua {
		t.Fatalf("switched install kind = %v, want cua_driver second", installed)
	}

	// Invalid driver value is refused with 400.
	wantComputer(t, f.do(t, person, "POST", "/v1/computer/settings", map[string]any{"driver": "unknown"}), 400, string(computer.CodeBadRequest))
}

func TestComputerApprovalAndPreviewCarryOverCloud(t *testing.T) {
	f := newApprovalComputerFixture(t)
	ch := f.goCommand(t, computer.ToolGetDesktopState)
	p := f.waitPending(t)
	if resp := f.cloud(t, false, nil, "POST", "/v1/computer/approval", map[string]any{"id": p.ID, "decision": "once"}); resp.Status == 200 {
		t.Fatalf("a read-only Cloud viewer approved: %d %s", resp.Status, resp.Body)
	}
	resp := f.cloud(t, true, nil, "POST", "/v1/computer/approval", map[string]any{"id": p.ID, "decision": "once"})
	if resp.Status != 200 {
		t.Fatalf("Cloud approval: %d %s", resp.Status, resp.Body)
	}
	wantComputer(t, <-ch, 200, "")
	pv := f.cloud(t, false, nil, "GET", "/v1/computer/preview", nil)
	if pv.Status != 200 || !strings.Contains(string(pv.Body), `"available":true`) {
		t.Fatalf("Cloud preview: %d %s", pv.Status, pv.Body)
	}
}
