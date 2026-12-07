package daemon

import (
	"net/http"
	"os"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// A Codex session that nobody has typed into yet is on this list like any
// other, and the list says so in words rather than by leaving the row blank.
// The row somebody opened a moment ago is exactly the row they are looking
// for, and an empty one reads as a session that is not there.
func TestAFreshCodexIsOnTheWireWithBothAPlaceAndAReason(t *testing.T) {
	fresh := session.Session{
		ID: "ttys039", TTY: "ttys039", PID: 74653,
		Backend: session.BackendITerm, Assistant: session.AssistantCodex,
		State: session.StateUnknown, Evidence: session.EvidenceProcess,
		Binding: session.BindingNoRecord,
		Rungs:   session.LabelRungs{Coordinate: "Codex · ttys039"},
	}
	row := func(binding session.Binding) map[string]any {
		item := fresh
		item.Binding = binding
		s := intOrchPaneServer(t, &intOrchPane{item: item})
		return intOrchAsJSON(t, intOrchSessionRow(t, s, item.ID))
	}
	got := row(session.BindingNoRecord)
	if got["label"] != "Codex · ttys039" {
		t.Fatalf("label = %v", got["label"])
	}
	if got["identity"] != "no_record" {
		t.Fatalf("identity = %v, want the reason it has no id", got["identity"])
	}
	if _, ok := got["sessionId"]; ok {
		t.Fatalf("sessionId = %v, want no id invented for it", got["sessionId"])
	}

	// The reading failing is a different answer from the session not having
	// written anything, and the wire keeps them apart.
	if got := row(session.BindingUnreadable)["identity"]; got != "unreadable" {
		t.Fatalf("identity = %v", got)
	}

	// A row nothing was asked about carries no key at all, rather than a
	// value that would read as one of the six real answers.
	if _, ok := row("")["identity"]; ok {
		t.Fatal("identity is present on a row no source answered for")
	}
}

func TestAnUnstartedCodexCanCloseWithoutAConversation(t *testing.T) {
	p := intOrchUnboundPane()
	p.item.Assistant = session.AssistantCodex
	p.item.Binding = session.BindingNoRecord
	s := intOrchPaneServer(t, p)
	c := intOrchSessionRow(t, s, p.item.ID).Closeability
	if c.State != "safe" || len(c.Reasons) != 0 {
		t.Fatalf("unstarted Codex closeability = %s %+v", c.State, c.Reasons)
	}
	closed := intOrchSessionAction(t, s, "%4", "close", "close-empty-codex", `{"expected_closeability_version":"`+c.Version+`"}`)
	if closed.Code != http.StatusOK || len(p.intOrchRecorded()) != 1 {
		t.Fatalf("close: %d %s, terminal=%q", closed.Code, closed.Body, p.intOrchRecorded())
	}
}

func TestAnUnboundProcessWithoutProofOfAnUnstartedCodexStaysUnknown(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*session.Session)
	}{
		{"unreadable Codex record", func(p *session.Session) { p.Binding = session.BindingUnreadable }},
		{"missing process identity", func(p *session.Session) { p.PID = 0 }},
		{"another assistant", func(p *session.Session) { p.Assistant = session.AssistantClaude }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := intOrchUnboundPane()
			p.item.Assistant = session.AssistantCodex
			p.item.Binding = session.BindingNoRecord
			tc.change(&p.item)
			s := intOrchPaneServer(t, p)
			c := intOrchSessionRow(t, s, p.item.ID).Closeability
			if c.State != "unknown" || len(c.Reasons) != 1 || c.Reasons[0].Code != "session_identity_unbound" {
				t.Fatalf("closeability = %s %+v", c.State, c.Reasons)
			}
		})
	}
}

// A project is a name somebody can recognise; a tty is only where the
// terminal happens to be. It is the fallback immediately above the coordinate
// and never replaces a name the person, broker or conversation supplied.
func TestProjectNamesANewSessionBeforeItsTerminalCoordinate(t *testing.T) {
	item := session.Session{
		Assistant: session.AssistantCodex,
		Rungs:     session.LabelRungs{Coordinate: "Codex · ttys020"},
	}
	if got := daemonports.SessionRowLabel(item, ownrecords.Titles{}, "my-app"); got != "Codex · my-app" {
		t.Fatalf("label = %q", got)
	}
	if got := daemonports.SessionRowLabel(item, ownrecords.Titles{Manual: "Release helper"}, "my-app"); got != "Release helper" {
		t.Fatalf("manual label was replaced by %q", got)
	}
}

func intOrchUnboundPane() *intOrchPane {
	return &intOrchPane{item: session.Session{ID: "%4", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		State: session.StateIdle, TTY: "ttys004", PID: os.Getpid(), Binding: session.BindingNoRecord}}
}
