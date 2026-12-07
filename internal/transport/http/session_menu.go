package http

import (
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// keyBodyLimit is what one key weighs. `{"key":"shift+tab"}` is twenty bytes;
// four kilobytes is room for a body somebody wrote by hand, and for the
// question's sixty-four-digit fingerprint beside it, and nothing else.
//
// Every other body on this daemon is bounded — `/send` at the Swift server's
// twenty megabytes (actions.go), `/voice` at its own (body.go), `/v1/settings`
// at 64 KiB — and this one was not, so `{"key":"<a few hundred megabytes>"}`
// was read into memory before the allowlist below ever looked at it. The
// server sets no `ReadTimeout` either, so it was read slowly if the caller
// liked. It needs send, which is exactly what a phone answering a menu has.
const keyBodyLimit = 4 << 10

// menuWire is contract.SessionMenu as it is sent. It exists for one key the
// generator cannot express: `checked` is optional and `false` is a real
// answer (an unticked row of a multi-select), so it must be a pointer rather
// than the generated bool, whose omitempty would drop it. `selected` is a
// pointer for the same reason.
type menuWire struct {
	CommandApproval bool                        `json:"command_approval,omitempty"`
	Options         []menuOptionWire            `json:"options"`
	Question        string                      `json:"question,omitempty"`
	Revision        string                      `json:"revision,omitempty"`
	Selected        *int                        `json:"selected,omitempty"`
	Source          string                      `json:"source,omitempty"`
	Steps           []contract.SessionMenuStep  `json:"steps,omitempty"`
	Submit          *contract.SessionMenuSubmit `json:"submit,omitempty"`
}

type menuOptionWire struct {
	Can      bool   `json:"can"`
	Checked  *bool  `json:"checked,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Label    string `json:"label"`
	N        int    `json:"n"`
	Selected bool   `json:"selected"`
}

// wireMenu is RemoteServer.menuObject. Only a waiting session carries one.
func wireMenu(item session.Session) *menuWire {
	if item.Menu == nil || item.State != session.StateWaiting {
		return nil
	}
	m := item.Menu
	out := &menuWire{Options: make([]menuOptionWire, 0, len(m.Options)), Question: m.Question, Selected: m.Selected,
		Source: string(m.Source), Revision: m.Revision, CommandApproval: m.CommandApproval}
	for _, o := range m.Options {
		out.Options = append(out.Options, menuOptionWire{
			Can: o.Answerable(), Checked: o.Checked, Detail: o.Detail,
			Label: o.Label, N: o.Number, Selected: o.Selected,
		})
	}
	if m.Submit != nil {
		out.Submit = &contract.SessionMenuSubmit{Label: m.Submit.Label, Selected: m.Submit.Selected}
	}
	for _, step := range m.Steps {
		out.Steps = append(out.Steps, contract.SessionMenuStep{Label: step.Label, Done: step.Answered, Answer: step.Answer})
	}
	return out
}
