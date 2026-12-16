package projectassistant

import (
	"strings"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A Session's message reaches the Bot with its sender on every path, not only
// when it starts a turn: steered into a running turn, or quoted by the person.
func TestRelayedMessageKeepsItsSenderWhenSteeredOrQuoted(t *testing.T) {
	m := pa.Message{ID: "relay", Kind: pa.NoticeMessage, Text: "- landed `abc1234`",
		RelaySender: &pa.SessionRelay{Label: "Synthetic review", Assistant: "codex"}}
	quote, err := promptQuoteText(Export{}, m, pa.Fence{})
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{"steered": exchangeSupplementText(m), "quoted": quote.Text} {
		if !strings.HasPrefix(got, `Message from Session "Synthetic review" (codex)`) ||
			!strings.Contains(got, "carries no new user authorization") || !strings.HasSuffix(got, "\n\n- landed `abc1234`") {
			t.Errorf("%s message lost its sender: %q", name, got)
		}
	}
}
