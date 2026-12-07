package daemon

import (
	"bytes"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
)

func TestProductEnglishDefaultLeavesAgentAndVoiceSettingsIndependent(t *testing.T) {
	s := intSessNew(t)
	dir := s.cfg.Dir
	t.Setenv("CLAWDLINE_NEXT_WEB", filepath.Join("..", "..", "web", "console", "public"))
	rec := intCoreCall{method: http.MethodGet, path: "/v1/strings"}.do(s.Handler())
	en := intCoreCall{method: http.MethodGet, path: "/v1/strings?lang=en"}.do(s.Handler())
	if rec.Code != http.StatusOK || en.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), en.Body.Bytes()) ||
		daemonports.AgentLanguage(dir) != "zh-Hant" {
		t.Fatalf("default catalog HTTP %d, explicit English HTTP %d, same catalog=%v, agent=%q",
			rec.Code, en.Code, bytes.Equal(rec.Body.Bytes(), en.Body.Bytes()), daemonports.AgentLanguage(dir))
	}
	if _, err := nextconfig.Open(dir).Set(map[string]any{"language": "ja", "voice_language": "ko", "product_language": "de"}); err != nil {
		t.Fatal(err)
	}
	if got := daemonports.AgentLanguage(dir); got != "ja" {
		t.Fatalf("agent language changed: %q", got)
	}
	values, err := nextconfig.Open(dir).Read()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := values.String("voice_language"); got != "ko" {
		t.Fatalf("voice language changed: %q", got)
	}
}
