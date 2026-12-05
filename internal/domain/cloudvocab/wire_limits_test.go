package cloudvocab

import (
	"strings"
	"testing"
)

func TestValidUsageID(t *testing.T) {
	valid := []string{
		"a",
		"conv-123_456.789",
		strings.Repeat("a", 200),
	}
	for _, id := range valid {
		if !ValidUsageID(id) {
			t.Errorf("expected ValidUsageID(%q) = true", id)
		}
	}
	invalid := []string{
		"",
		"-leading-dash",
		".leading-dot",
		"has..dots",
		"has/slash",
		"has space",
		strings.Repeat("a", 201),
	}
	for _, id := range invalid {
		if ValidUsageID(id) {
			t.Errorf("expected ValidUsageID(%q) = false", id)
		}
	}
}

func TestValidScheduleWebhookHookID(t *testing.T) {
	good := "swh_" + strings.Repeat("a", 26)
	if !ValidScheduleWebhookHookID(good) {
		t.Fatalf("expected valid hook id %q", good)
	}
	for _, bad := range []string{
		"",
		"swh_short",
		"bad_" + strings.Repeat("a", 26),
		"swh_" + strings.Repeat("i", 26),
		"swh_" + strings.Repeat("l", 26),
		"swh_" + strings.Repeat("o", 26),
		"swh_" + strings.Repeat("u", 26),
		"swh_" + strings.Repeat("a", 27),
	} {
		if ValidScheduleWebhookHookID(bad) {
			t.Errorf("expected invalid hook id %q", bad)
		}
	}
}

func TestActorHeaderConstants(t *testing.T) {
	if ActorHeader != "X-Clawdline-Actor" || ActorDevice != "device" {
		t.Fatalf("unexpected actor header constants: %q %q", ActorHeader, ActorDevice)
	}
}
