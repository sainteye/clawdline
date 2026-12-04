package projectassistant

import (
	"slices"
	"testing"
)

func TestBotToolsAreAKnownListTheEditReplacesWhole(t *testing.T) {
	bot := Bot{Version: 3}
	if bot.ToolEnabled(ToolDiscovery) {
		t.Fatal("a Bot starts without tools")
	}
	on := []string{ToolDiscovery, ToolDiscovery}
	got, err := ApplyEdit(bot, EditBot{Name: "n", ExpectedVersion: 3, Tools: &on, Appearance: Appearance{Shape: "blob", Color: "#e39567"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Tools, []string{ToolDiscovery}) || !got.ToolEnabled(ToolDiscovery) {
		t.Fatalf("enabled tools %v", got.Tools)
	}
	got.Version = 4
	kept, err := ApplyEdit(got, EditBot{Name: "n", ExpectedVersion: 4, Appearance: got.Appearance})
	if err != nil || !kept.ToolEnabled(ToolDiscovery) {
		t.Fatalf("an edit without tools changed them: %v %v", kept.Tools, err)
	}
	none := []string{}
	off, err := ApplyEdit(got, EditBot{Name: "n", ExpectedVersion: 4, Tools: &none, Appearance: got.Appearance})
	if err != nil || off.ToolEnabled(ToolDiscovery) {
		t.Fatalf("an empty list kept Discovery: %v %v", off.Tools, err)
	}
	unknown := []string{"teleport"}
	if _, err := ApplyEdit(got, EditBot{Name: "n", ExpectedVersion: 4, Tools: &unknown, Appearance: got.Appearance}); Code(err) != Invalid {
		t.Fatalf("an unknown tool was accepted: %v", err)
	}
}
