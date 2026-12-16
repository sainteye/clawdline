package browser

import (
	"context"
	"testing"

	"errors"
	"github.com/sainteye/clawdline/internal/adapters/projectassistanthost"
	"github.com/sainteye/clawdline/internal/app/browserbridge"
	"github.com/sainteye/clawdline/internal/domain/session"
	"time"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func TestBrowserCloseReceiptUsageIsUnknownUntilMeasured(t *testing.T) {
	s := newTestBrowser(t)
	measures := s.CapacityMeasures()
	for name := range measures {
		if area := capacity.AreaOf(name); area != "browser" {
			t.Errorf("%s belongs to %q, want browser", name, area)
		}
	}
	for _, name := range []string{capacity.BrowserCloseReceipts, capacity.BrowserCloseReceiptBytes} {
		reading := measures[name]()
		var entry capacity.Entry
		for _, e := range capacity.Register() {
			if e.Name == name {
				entry = e
				break
			}
		}
		st, _ := capacity.NewTracker().Observe(capacity.Resolved{Entry: entry, Limit: entry.Limit}, reading, time.Now())
		if reading.Known || st.State != capacity.Unknown {
			t.Fatalf("unmeasured %s appeared empty: %+v %+v", name, reading, st)
		}
	}
}

func TestBrowserSweepWaitsForSessionIdentity(t *testing.T) {
	s := newTestBrowser(t)
	policy, err := s.Policy()
	if err != nil {
		t.Fatal(err)
	}
	profiles := s.Profiles()
	if _, err := profiles.DoSession(t.Context(), "live", "read", nil, policy, "native", true); err != browserbridge.NativeTools {
		t.Fatal(err)
	}
	reading := session.Inventory{Complete: true, Sessions: []session.Session{
		{ID: "%1", Backend: session.BackendTmux, Assistant: session.AssistantCodex},
	}}
	s.BindRuntime(Runtime{ReadSessions: func(context.Context) session.Inventory { return reading }})
	s.pruneSessionChoices(t.Context())
	if got := profiles.SelectionCount(); got != 1 {
		t.Fatalf("unidentified session lost its choice: %d", got)
	}
	reading.Sessions = nil
	s.pruneSessionChoices(t.Context())
	if got := profiles.SelectionCount(); got != 0 {
		t.Fatalf("verified empty inventory retained %d choices", got)
	}
}

func TestBrowserSweepPreservesBotChoicesUntilHostConfirmsOwners(t *testing.T) {
	s := newTestBrowser(t)
	policy, err := s.Policy()
	if err != nil {
		t.Fatal(err)
	}
	profiles := s.Profiles()
	for _, owner := range []string{"bot-live", "bot-old"} {
		if _, err := profiles.DoSession(t.Context(), owner, "read", nil, policy, "native", true); err != browserbridge.NativeTools {
			t.Fatal(err)
		}
	}
	hostReady := false
	s.BindRuntime(Runtime{
		ReadSessions: func(context.Context) session.Inventory { return session.Inventory{} },
		BotChoiceOwners: func(context.Context, []string) (map[string]projectassistanthost.BrowserOwnerBot, error) {
			if !hostReady {
				return nil, errors.New("host unavailable")
			}
			return map[string]projectassistanthost.BrowserOwnerBot{"bot-live": {}}, nil
		},
	})
	s.pruneSessionChoices(t.Context())
	if got := profiles.SelectionCount(); got != 2 {
		t.Fatalf("unavailable host lost Bot choices: %d", got)
	}
	hostReady = true
	s.pruneSessionChoices(t.Context())
	if got := profiles.SelectionCount(); got != 1 {
		t.Fatalf("host confirmed one Bot owner, retained %d choices", got)
	}
}
