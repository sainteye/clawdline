package voicecopilot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func voiceSettingsCall(t *testing.T, f *fixture, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	return f.call(method, "/v1/settings/voice", body, f.sender, "")
}

// The route a paired phone reaches: the voice keys and what the machine
// offers for them, and never another setting.
func TestVoiceSettingsAnswersOnlyTheVoiceCards(t *testing.T) {
	was := voiceProjectNames
	voiceProjectNames = func(*Service) []string { return []string{"orchard-api"} }
	t.Cleanup(func() { voiceProjectNames = was })
	s := newFixture(t, Runtime{})

	rec := voiceSettingsCall(t, s, http.MethodPost, `{"voice_polish":true,"voice_vocabulary":["Tailscale"],"voice_polish_level":"punctuation"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("write: %d %s", rec.Code, rec.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []string{"voice_transcription", "openai_key_set", "voice_polish", "voice_polish_assistant", "voice_polish_level", "voice_vocabulary",
		"voice_vocabulary_projects", "polish_assistants", "vocabulary_builtin", "vocabulary_projects", "machine"}
	if len(got) != len(want) {
		t.Fatalf("answered %d keys: %v", len(got), got)
	}
	for _, key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("no %s in %v", key, got)
		}
	}
	if got["voice_transcription"] != "whisper" || got["openai_key_set"] != false || got["voice_polish"] != true || got["voice_polish_level"] != "punctuation" || got["voice_polish_assistant"] != nil {
		t.Fatalf("values %v", got)
	}
	if list, _ := got["voice_vocabulary"].([]any); len(list) != 1 || list[0] != "Tailscale" {
		t.Fatalf("vocabulary %v", got["voice_vocabulary"])
	}
	if name, _ := got["machine"].(string); name == "" {
		t.Errorf("no machine name: %v", got["machine"])
	}
	if list, _ := got["vocabulary_projects"].([]any); len(list) != 1 || list[0] != "orchard-api" {
		t.Fatalf("projects %v", got["vocabulary_projects"])
	}

	// Read back through the full settings route: the same file.
	read := voiceSettingsCall(t, s, http.MethodGet, "")
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"voice_polish":true`) {
		t.Fatalf("read: %d %s", read.Code, read.Body)
	}
}

func TestVoiceSettingsRefusesEveryOtherSetting(t *testing.T) {
	s := newFixture(t, Runtime{})
	for _, body := range []string{`{"hotkey":"cmd+k"}`, `{"voice_polish":true,"remote":true}`, `{"voice_language":"en"}`} {
		if rec := voiceSettingsCall(t, s, http.MethodPost, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := voiceSettingsCall(t, s, http.MethodPost, `{"voice_vocabulary":["a","A"]}`); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "invalid_voice_vocabulary") {
		t.Errorf("duplicate terms: %d %s", rec.Code, rec.Body)
	}
}

func TestVoiceSettingsAndRealtimeDictationKeepTheirGatePolicies(t *testing.T) {
	f := newFixture(t, Runtime{})
	for _, tc := range []struct {
		path, body string
		allowed    int
	}{
		{"/v1/settings/voice", `{}`, http.StatusOK},
		{"/v1/voice/live-transcription", `{}`, http.StatusConflict},
		{"/v1/voice/copilot-session", `{}`, http.StatusConflict},
	} {
		t.Run(tc.path, func(t *testing.T) {
			if rec := f.call(http.MethodPost, tc.path, tc.body, f.readOnly, ""); rec.Code != http.StatusForbidden {
				t.Fatalf("read-only write: %d %s", rec.Code, rec.Body)
			}
			for _, token := range []string{f.sender, f.local} {
				if rec := f.call(http.MethodPost, tc.path, tc.body, token, ""); rec.Code != tc.allowed {
					t.Fatalf("authorized write: %d %s", rec.Code, rec.Body)
				}
			}
		})
	}
	if rec := f.call(http.MethodGet, "/v1/settings/voice", "", f.readOnly, ""); rec.Code != http.StatusOK {
		t.Fatalf("read-only settings read: %d %s", rec.Code, rec.Body)
	}
}
