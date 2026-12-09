package orchestrator

import (
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

func TestDisplayLanguageFollowsSettingMachineThenCatalog(t *testing.T) {
	machine := []string{"zh-TW"}
	cases := []struct {
		name, setting, catalog, want string
		machine                      []string
	}{
		{"setting", "en", "zh-Hant", "en", machine},
		{"auto asks machine", "auto", "zh-Hant", "zh-TW", machine},
		{"auto with space and suffix asks machine", "auto .UTF-8", "zh-Hant", "zh-TW", machine},
		{"posix C locale falls back", "C.UTF-8", "zh-Hant", "zh-TW", machine},
		{"missing asks machine", "", "zh-Hant", "zh-TW", machine},
		{"catalog fallback", "auto", "zh-Hant", "zh-Hant", nil},
		{"built-in fallback", "auto", "", "zh-Hant", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := displayLanguage(c.setting, c.machine, c.catalog); got != c.want {
				t.Fatalf("displayLanguage() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestCodexSessionCarriesTheBoardLanguage(t *testing.T) {
	b, ctx := newTestBroker(t)
	if _, err := nextconfig.Open(b.Ledger.Dir).Set(map[string]any{"language": "zh-Hant"}); err != nil {
		t.Fatal(err)
	}
	launcher := &recordingLauncher{pane: "%92"}
	b.Host.Launcher = launcher
	if _, err := b.Coordination.OpenSession(ctx, t.TempDir(), "clawdline-language-test", "codex", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(launcher.line(),
		`developer_instructions="Write every Clawdline Board item title, description, and step you author in the language identified by BCP 47 tag \"zh-Hant\".`) {
		t.Fatalf("the Codex launch does not carry the Board language:\n%s", launcher.line())
	}
}

func TestSessionLanguageFollowsClawdlineAndDefersToThePersonsClaudeSettings(t *testing.T) {
	dir := t.TempDir()
	if _, err := nextconfig.Open(dir).Set(map[string]any{"language": "zh-TW"}); err != nil {
		t.Fatal(err)
	}
	sets := false
	settings := testSettingsFromDir(dir)
	settings.OnClaudeSetsLanguage = func() bool { return sets }
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Dir: dir,
		},
		Host: brokerstate.SessionHost{
			Settings: settings,
		},
	})
	if got := b.Host.SessionLanguage("claude"); got != "Traditional Chinese (繁體中文)" {
		t.Fatalf("SessionLanguage(claude) = %q", got)
	}
	if got := b.Host.SessionLanguage("codex"); got != "zh-TW" {
		t.Fatalf("SessionLanguage(codex) = %q, want zh-TW", got)
	}
	sets = true
	if got := b.Host.SessionLanguage("claude"); got != "" {
		t.Fatalf("with the person's own setting, SessionLanguage = %q, want none", got)
	}
	if got := (New(Config{
		Ledger: &brokerstate.TaskLedger{
			Dir: dir,
		},
	})).Host.SessionLanguage("claude"); got != "" {
		t.Fatalf("with no reader, SessionLanguage = %q, want none", got)
	}
}

func TestProductLanguageDoesNotChangeAgentLanguage(t *testing.T) {
	dir := t.TempDir()
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Dir: dir,
		},
		Host: brokerstate.SessionHost{
			Settings: testSettingsFromDir(dir),
		},
	})
	if got := b.Host.ProductLanguage(); got != "en" {
		t.Fatalf("new installation product language = %q", got)
	}
	if _, err := nextconfig.Open(dir).Set(map[string]any{"language": "zh-Hant", "voice_language": "ja", "product_language": "de"}); err != nil {
		t.Fatal(err)
	}
	if got := b.Host.ProductLanguage(); got != "de" {
		t.Fatalf("product language = %q", got)
	}
	if got := b.Host.SessionLanguage("codex"); got != "zh-Hant" {
		t.Fatalf("agent language changed to %q", got)
	}
	values, err := nextconfig.Open(dir).Read()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := values.String("voice_language"); got != "ja" {
		t.Fatalf("voice preference changed to %q", got)
	}
}
