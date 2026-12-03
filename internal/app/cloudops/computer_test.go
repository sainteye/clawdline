package cloudops

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func computerOperationCases() []operationCase {
	var cases []operationCase
	for _, tc := range []struct {
		word, method, suffix, body string
	}{
		{"computer-status", "GET", "status", ""},
		{"computer-settings-read", "GET", "settings", ""},
		{"computer-audit", "GET", "audit", ""},
		{"computer-preview", "GET", "preview", ""},
		{"computer-approval", "POST", "approval", `{"decision":"once","id":"approval-1"}`},
		{"computer-settings-write", "POST", "settings", `{"driver":"agent_desktop","enabled":false}`},
		{"computer-control", "POST", "control", `{"action":"takeover","panel_id":"panel-1"}`},
		{"computer-stop", "POST", "stop", `{}`},
		{"computer-resume", "POST", "resume", `{"clear_quarantine":true}`},
		{"computer-person-snapshot", "POST", "person/snapshot", `{"panel_id":"panel-1"}`},
		{"computer-person-input", "POST", "person/input", `{"args":{"text":"test"},"control_epoch":1,"panel_id":"panel-1","snapshot_epoch":2,"tool":"type_text"}`},
		{"computer-setup-request-permission", "POST", "setup/request-permission", `{"permission":"accessibility"}`},
		{"computer-setup-install-driver", "POST", "setup/install-driver", `{"driver":"agent_desktop"}`},
	} {
		c := operationCase{
			word: tc.word, body: map[string]any{"type": tc.word, "session": MachineReplySession, "request": "computer-request"},
			session: MachineReplySession, name: "read:computer-request", method: tc.method, path: "/v1/computer/" + tc.suffix, body2: tc.body,
		}
		if tc.method == http.MethodPost {
			c.body["item"] = json.RawMessage(tc.body)
			c.name = "action:computer-request"
		}
		if tc.word == "computer-audit" {
			c.body["limit"] = 37
			c.query = map[string]string{"limit": "37"}
		}
		cases = append(cases, c)
	}
	return cases
}

func TestComputerCloudRoutesUseTheWriteGateAndDeviceActor(t *testing.T) {
	for _, c := range computerOperationCases() {
		t.Run(c.word, func(t *testing.T) {
			cmd := request(t, ClassCtl, c.body)
			r := &router{}
			closed := Bridge{MachineID: "mac-01", Router: r}
			if c.method == http.MethodPost {
				if answer := closed.Handle(context.Background(), cmd); answer.Code != "cloud_commands_disabled" || len(r.seen) != 0 {
					t.Fatalf("write gate: %+v, requests %+v", answer, r.seen)
				}
				closed = open(r)
			}
			answer := closed.Handle(context.Background(), cmd)
			if !answer.OK() || len(r.seen) != 1 || r.last().Header[actorHeader] != actorDevice {
				t.Fatalf("Cloud answer: %d %s, requests %+v", answer.Status, answer.Payload, r.seen)
			}
		})
	}
}
