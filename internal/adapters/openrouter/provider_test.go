package openrouter

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
)

func TestSharedProtectedKeyForBotAndSession(t *testing.T) {
	dir := t.TempDir()
	if Ready(dir) {
		t.Fatal("empty state")
	}
	if _, err := BotHome(dir); !errors.Is(err, modelcatalog.ErrOpenRouterKeyMissing) {
		t.Fatal(err)
	}
	for _, key := range []string{"fixture-first-key", "fixture-next-key"} {
		if err := Save(dir, key); err != nil {
			t.Fatal(err)
		}
		home, err := BotHome(dir)
		if err != nil {
			t.Fatal(err)
		}
		cli, err := LaunchArgs(dir, modelcatalog.RouterModels[0])
		if err != nil {
			t.Fatal(err)
		}
		config, err := os.ReadFile(filepath.Join(home, "config.toml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{strings.Join(cli, " "), string(config)} {
			if strings.Contains(s, key) || !strings.Contains(s, "openrouter-auth") || !strings.Contains(s, "https://openrouter.ai/api/v1") {
				t.Fatal("unexpected provider configuration")
			}
		}
		if err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			if strings.Contains(string(b), key) {
				t.Fatal("plaintext credential on disk")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := Credential(dir, &out); err != nil || out.String() != key {
			t.Fatal("credential did not rotate")
		}
	}
	if err := Save(dir, ""); err != nil || Ready(dir) {
		t.Fatal("failed to remove key")
	}
}
