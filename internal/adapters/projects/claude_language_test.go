package projects

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeLanguageNamesOnlyWhatItKnows(t *testing.T) {
	cases := map[string]string{
		"zh-Hant":     "Traditional Chinese (繁體中文)",
		"zh-TW":       "Traditional Chinese (繁體中文)",
		"zh_HK.UTF-8": "Traditional Chinese (繁體中文)",
		"zh-Hans":     "Simplified Chinese (简体中文)",
		"zh-CN":       "Simplified Chinese (简体中文)",
		"zh":          "Simplified Chinese (简体中文)",
		"ja-JP":       "Japanese (日本語)",
		"ko":          "Korean (한국어)",
		"en-US":       "",
		"en":          "",
		"tlh":         "",
		"C":           "",
		"":            "",
	}
	for tag, want := range cases {
		if got := ClaudeLanguage(tag); got != want {
			t.Errorf("ClaudeLanguage(%q) = %q, want %q", tag, got, want)
		}
	}
}

func TestCodexBoardLanguageNormalizesOnlyLanguageTags(t *testing.T) {
	cases := map[string]string{
		"zh_TW.UTF-8":    "zh-TW",
		"en-US":          "en-US",
		"auto":           "",
		"C":              "",
		"not a language": "",
		"":               "",
	}
	for tag, want := range cases {
		if got := CodexBoardLanguage(tag); got != want {
			t.Errorf("CodexBoardLanguage(%q) = %q, want %q", tag, got, want)
		}
	}
}

func TestClaudeSetsLanguageReadsOnlyTheKey(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := []struct {
		name string
		path string
		want bool
	}{
		{"missing file", filepath.Join(dir, "absent.json"), false},
		{"no key", write("theme.json", `{"theme":"dark"}`), false},
		{"empty key", write("empty.json", `{"language":"  "}`), false},
		{"named", write("named.json", `{"language":"japanese"}`), true},
		{"unparseable", write("broken.json", `{"language":`), true},
	}
	for _, c := range cases {
		if got := ClaudeSetsLanguage(c.path); got != c.want {
			t.Errorf("%s: ClaudeSetsLanguage = %v, want %v", c.name, got, c.want)
		}
	}
}

// The language travels as JSON in a line a shell reads, so its exact spelling
// is pinned, and anything outside the closed list never reaches the line.
func TestLaunchCarriesTheResponseLanguage(t *testing.T) {
	l, err := Admit(LaunchRequest{ProjectRoot: "/p", Assistant: AssistantClaude, Model: "opus",
		Resume: "1a000000-0000-4000-8000-000000000001", Language: "Traditional Chinese (繁體中文)"})
	if err != nil {
		t.Fatal(err)
	}
	want := `claude --resume 1a000000-0000-4000-8000-000000000001 --model opus ` +
		`--settings '{"language":"Traditional Chinese (繁體中文)"}'`
	if got := l.ShellCommand(); got[len(got)-len(want):] != want {
		t.Fatalf("ShellCommand() = %q, want it to end %q", got, want)
	}

	codex, err := Admit(LaunchRequest{ProjectRoot: "/p", Assistant: AssistantCodex, Language: "zh-TW"})
	if err != nil {
		t.Fatal(err)
	}
	if got := codex.ShellCommand(); !strings.Contains(got,
		`developer_instructions="Write every Clawdline Board item title, description, and step you author in the language identified by BCP 47 tag \"zh-TW\".`) || !strings.Contains(got, "When you need the person to choose between concrete options") {
		t.Fatalf("Codex language instruction is absent from %q", got)
	}

	for _, req := range []LaunchRequest{
		{ProjectRoot: "/p", Assistant: AssistantClaude, Language: `x"}' ; rm -rf ~ ; '`},
		{ProjectRoot: "/p", Assistant: AssistantClaude, Language: "english"},
		{ProjectRoot: "/p", Assistant: AssistantCodex, Language: "not a language"},
	} {
		if _, err := Admit(req); !errors.Is(err, ErrInvalidLaunch) {
			t.Errorf("Admit(%q, %q) = %v, want invalid_launch", req.Assistant, req.Language, err)
		}
	}
}
