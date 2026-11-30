package capacity

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The voice copilot's console bounds are constants in TypeScript; each must
// stay the number its registration says. A constant is found by its one
// definition under the voice directories, not by a file name, so moving it
// between modules needs no edit here.
func TestTheVoiceCopilotConsoleBoundsMatchTheirRegistrations(t *testing.T) {
	sources := voiceConsoleSources(t)
	for _, c := range []struct{ constant, name string }{
		{"WORK_EXECUTION_MS", "voice.work_execution_milliseconds"},
		{"WORK_REQUEST_MS", "voice.work_request_milliseconds"},
		{"WORK_POLL_MS", "voice.work_poll_milliseconds"},
		{"WORK_HEARTBEAT_MS", "voice.work_heartbeat_milliseconds"},
		{"WORK_TEXT_RUNES", "voice.work_text_characters"},
		{"SESSION_REPORT_BATCH", "console.copilot_session_report_batch"},
		{"SESSION_REPORT_REFS", "console.copilot_session_report_refs"},
		{"SESSION_REPORT_SESSIONS", "console.copilot_session_report_sessions"},
		{"LIST_LATEST_READS", "console.copilot_list_transcript_reads"},
		{"RECAP_PAGES", "console.copilot_recap_pages"},
		{"RECENT_IDLE_SECONDS", "console.copilot_recent_idle_seconds"},
		{"KEPT_RECAP_SECONDS", "console.copilot_kept_recap_seconds"},
		{"FRESH_RECAP_SECONDS", "console.copilot_fresh_recap_seconds"},
		{"LIVE_NOTE_CHARS", "console.copilot_live_note_characters"},
		{"LIVE_UPDATE_CHARS", "console.copilot_live_update_characters"},
		{"LIVE_APPEND_TOKENS", "console.copilot_live_append_tokens"},
		{"LIVE_OPENING_WAIT_MS", "console.copilot_live_opening_wait_milliseconds"},
		{"LIVE_CLOSE_WAIT_MS", "console.copilot_live_close_wait_milliseconds"},
		{"IDLE_FALLBACK_SECONDS", "console.copilot_idle_fallback_seconds"},
		{"HELP_SECTIONS", "console.copilot_help_sections"},
		{"HELP_SECTION_CHARS", "console.copilot_help_section_characters"},
		{"SCREEN_READ_ATTEMPTS", "console.copilot_screen_reads"},
		{"RECENT_REPLIES", "console.copilot_recent_replies"},
		{"REPLY_CHARS", "console.copilot_reply_characters"},
		{"SMART_RENAME_SESSIONS", "console.copilot_smart_rename_sessions"},
		{"UPDATE_PAGES", "console.copilot_update_pages"},
		{"UPDATE_MARKS", "console.copilot_update_marks"},
		{"ORB_MAX_FPS", "console.copilot_orb_frames_per_second"},
		{"ORB_MAX_PIXEL_RATIO", "console.copilot_orb_pixel_ratio"},
	} {
		definition := regexp.MustCompile(`export const ` + c.constant + ` = ([0-9]+)`)
		var match [][]byte
		file := ""
		for path, raw := range sources {
			if m := definition.FindSubmatch(raw); m != nil {
				if match != nil {
					t.Fatalf("%s is defined in both %s and %s", c.constant, file, path)
				}
				match, file = m, path
			}
		}
		if match == nil {
			t.Fatalf("%s is not defined under web/console/src/realtime or voice-work", c.constant)
		}
		limit, _ := strconv.ParseInt(string(match[1]), 10, 64)
		found := false
		for _, e := range Register() {
			if e.Name == c.name {
				found = true
				if e.Limit != limit {
					t.Errorf("%s is %d in %s and %d in its registration", c.constant, limit, file, e.Limit)
				}
			}
		}
		if !found {
			t.Errorf("%s has no registration %s", c.constant, c.name)
		}
	}
}

// voiceConsoleSources reads the production TypeScript of the voice copilot.
func voiceConsoleSources(t *testing.T) map[string][]byte {
	t.Helper()
	sources := map[string][]byte{}
	for _, dir := range []string{"realtime", "voice-work"} {
		root := filepath.Join(moduleRoot(t), "web", "console", "src", dir)
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".test.ts") || strings.HasSuffix(name, ".d.ts") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(root, name))
			if err != nil {
				t.Fatal(err)
			}
			sources[dir+"/"+name] = raw
		}
	}
	if len(sources) < 10 {
		t.Fatalf("read %d voice console files; the directories moved", len(sources))
	}
	return sources
}
