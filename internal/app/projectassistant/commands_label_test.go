package projectassistant

import (
	"strings"
	"testing"
)

// A command line is shown on the phone through Cloud; the values a person
// passes as secrets on it are not.
func TestCommandLabelsCarryNoSecrets(t *testing.T) {
	// Synthetic values, assembled so this file itself carries none.
	value := "abcdefghijklmnopqrstuvwx"
	for _, line := range []string{
		"GITHUB_TOKEN=ghp" + "_" + value + " gh pr list",
		`curl -H "Authorization: Bearer ` + "ey" + "J" + value + `.payload.signature" https://api.example.com`,
		"deploy --password " + value + " --region x",
		"deploy --api-key=" + value,
		"git clone https://person:" + value + "@example.com/repo.git",
		"OPENAI_API_KEY='sk" + "-proj-" + value + "' node run.js",
		"echo xox" + "b-123456789012-" + value,
	} {
		got := commandLabel(line)
		for _, secret := range []string{value, "abcdefghijkl"} {
			if strings.Contains(got, secret) {
				t.Errorf("commandLabel(%q) = %q, still shows %q", line, got, secret)
			}
		}
	}
	for _, plain := range []string{"clawdline dev install --rev 107b44177", "go test ./internal/... -run TestKey", "make build TARGET=linux"} {
		if got := commandLabel(plain); got != plain {
			t.Errorf("commandLabel(%q) = %q, want it unchanged", plain, got)
		}
	}
}
