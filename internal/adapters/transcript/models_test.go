package transcript

import (
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestClaudeModelsFollowTheInstalledPickerCatalog(t *testing.T) {
	home := t.TempDir()
	state := `{
		"additionalModelOptionsCache":[{"value":"claude-fable-5-1[1m]","label":"Fable"}],
		"clientDataCacheSlots":{
			"opus":{"model":"claude-opus-5-5"},
			"sonnet":{"model":"claude-sonnet-5"},
			"haiku":{"model":"claude-haiku-4-5-20251001"}
		}
	}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(t.TempDir(), "claude")
	installed := "claude-opus-5-5[1m] claude-fable-5-1 claude-fable-5 " +
		"claude-sonnet-5[1m] claude-sonnet-4-6 claude-haiku-4-5-20251001 " +
		"claude-opus-5[1m] claude-opus-4-8[1m] claude-opus-4-7[1m] " +
		"claude-opus-4-6[1m] claude-opus-4-5 claude-opus-4-20250514 claude-opus-4-1"
	if err := os.WriteFile(executable, []byte(installed), 0o700); err != nil {
		t.Fatal(err)
	}

	want := []Model{
		{ID: "claude-opus-5-5", Name: "Opus 5.5", Command: "opus"},
		{ID: "claude-fable-5-1", Name: "Fable 5.1", Command: "fable"},
		{ID: "claude-sonnet-5", Name: "Sonnet 5", Command: "sonnet"},
		{ID: "claude-haiku-4-5", Name: "Haiku 4.5", Command: "haiku"},
		{ID: "claude-fable-5", Name: "Fable 5", Command: "claude-fable-5"},
		{ID: "claude-opus-5", Name: "Opus 5", Command: "opus5"},
		{ID: "claude-opus-4-8", Name: "Opus 4.8", Command: "opus48"},
		{ID: "claude-opus-4-7", Name: "Opus 4.7", Command: "opus47"},
		{ID: "claude-opus-4-6", Name: "Opus 4.6", Command: "opus46"},
		{ID: "claude-opus-4-5", Name: "Opus 4.5", Command: "opus45"},
	}
	if got := claudeModels(home, executable); !reflect.DeepEqual(got, want) {
		t.Fatalf("models:\n got %#v\nwant %#v", got, want)
	}
}

func TestClaudeModelsDoNotGuessVersionsWithoutClaudeCode(t *testing.T) {
	want := []Model{
		{Name: "Opus", Command: "opus"},
		{Name: "Fable", Command: "fable"},
		{Name: "Sonnet", Command: "sonnet"},
		{Name: "Haiku", Command: "haiku"},
	}
	if got := claudeModels(t.TempDir(), filepath.Join(t.TempDir(), "missing")); !reflect.DeepEqual(got, want) {
		t.Fatalf("fallback: %#v", got)
	}
}

func TestClaudeModelCatalogDoesNotPromoteAnInstalledButUnavailablePreview(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{
		"model":"claude-opus-5-5",
		"additionalModelOptionsCache":[{"value":"claude-fable-5-1[1m]"}],
		"projects":{"a-name":{"model":"claude-opus-6"}}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(executable, []byte(
		"claude-opus-6 claude-opus-5-5 claude-fable-6 claude-fable-5-1 "+
			"claude-sonnet-5 claude-haiku-4-5"), 0o700); err != nil {
		t.Fatal(err)
	}

	got := claudeModels(home, executable)
	for _, model := range got {
		if model.ID == "claude-opus-6" || model.ID == "claude-fable-6" {
			t.Fatalf("unavailable preview escaped the account cache: %#v", got)
		}
	}
}

func TestAntigravityModelsParsing(t *testing.T) {
	raw := "gemini-4-argon-medium\tGemini 4 Argon (Medium)\n" +
		"gemini-3.8-flash-high\tGemini 3.8 Flash (High)\n" +
		"claude-opus-5-5-low\tClaude Opus 5.5 (Low)\n" +
		"invalid model with spaces\n" +
		"-starts-with-dash\tDash\n"
	models := parseAntigravityModels([]byte(raw))
	want := []Model{
		{ID: "gemini-4-argon-medium", Name: "Gemini 4 Argon (Medium)", Command: "gemini-4-argon-medium"},
		{ID: "gemini-3.8-flash-high", Name: "Gemini 3.8 Flash (High)", Command: "gemini-3.8-flash-high"},
		{ID: "claude-opus-5-5-low", Name: "Claude Opus 5.5 (Low)", Command: "claude-opus-5-5-low"},
	}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("parseAntigravityModels:\n got: %#v\nwant: %#v", models, want)
	}
}

func TestAntigravityModelsUninstalledReturnsNil(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if got := AntigravityModels(dir); got != nil {
		t.Fatalf("expected nil when uninstalled, got: %#v", got)
	}
}

func TestCachedClaudeModelsReusesBinaryScanAcrossStateChanges(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "claude")
	if err := os.WriteFile(binPath, []byte("claude-opus-5-5 claude-opus-4-6 claude-sonnet-5 claude-haiku-4-5"), 0o700); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(statePath, []byte(`{"clientDataCacheSlots":{"opus":{"model":"claude-opus-5-5"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	var scans atomic.Int32
	var failNext atomic.Bool
	orig := claudeBinaryScanner
	claudeBinaryScanner = func(path string) (map[claudeVersion]struct{}, bool) {
		scans.Add(1)
		if failNext.Swap(false) {
			return nil, false
		}
		return orig(path)
	}
	t.Cleanup(func() {
		claudeBinaryScanner = orig
		claudeModelsMemo.Lock()
		claudeModelsMemo.models = nil
		claudeModelsMemo.key = claudeModelsKey{}
		claudeModelsMemo.Unlock()
		claudeBinaryMemo.Lock()
		claudeBinaryMemo.has = false
		claudeBinaryMemo.versions = nil
		claudeBinaryMemo.key = claudeBinaryKey{}
		claudeBinaryMemo.Unlock()
	})

	// A transient I/O scan failure must not stick in the cache; the next call retries and recovers.
	failNext.Store(true)
	_ = cachedClaudeModels(home)
	if got := scans.Load(); got != 1 {
		t.Fatalf("scans after transient failure = %d, want 1", got)
	}

	_ = cachedClaudeModels(home)
	if got := scans.Load(); got != 2 {
		t.Fatalf("scans after recovery retry = %d, want 2", got)
	}

	// Mutate ~/.claude.json (both size and mtime): binary scan must be reused.
	if err := os.WriteFile(statePath, []byte(`{"clientDataCacheSlots":{"opus":{"model":"claude-opus-5-5"},"sonnet":{"model":"claude-sonnet-5"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(statePath, future, future)

	_ = cachedClaudeModels(home)
	if got := scans.Load(); got != 2 {
		t.Fatalf("binary scans after .claude.json change = %d, want 2", got)
	}

	// Mutate the executable itself: binary scan must rerun.
	if err := os.WriteFile(binPath, []byte("claude-opus-5-5 claude-opus-4-7 claude-opus-4-6 claude-sonnet-5 claude-haiku-4-5"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(binPath, future.Add(2*time.Second), future.Add(2*time.Second))

	_ = cachedClaudeModels(home)
	if got := scans.Load(); got != 3 {
		t.Fatalf("binary scans after executable change = %d, want 3", got)
	}
}
