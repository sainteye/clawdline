package projectassistantacp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func TestEveryBotEngineReceivesReplyLanguageInNativePrompts(t *testing.T) {
	for _, agent := range []pa.Agent{pa.ClaudeCode, pa.Codex, pa.Gemini, pa.Grok} {
		t.Run(string(agent), func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "prompts.jsonl")
			t.Setenv("CLAWDLINE_ACP_PROMPT_LOG", log)
			var provider *Provider
			var open app.OpenRequest
			switch agent {
			case pa.ClaudeCode:
				provider, open, _ = configuredProvider(t, agent, "configure-claude")
			case pa.Codex:
				provider, open, _ = configuredProvider(t, agent, "configure-codex")
			case pa.Gemini:
				provider, open, _, _ = configuredGemini(t, "gemini-reply-language")
			case pa.Grok:
				provider, open, _ = configuredProvider(t, agent, "grok-scripted")
			}
			shared := pa.SharedMemoryOpening(pa.SharedSettings{Memory: []pa.SharedMemoryEntry{
				{ID: "drink", Text: "English shared memory: the person prefers coffee for all Bots", Scope: pa.SharedScope{All: true}},
			}}, open.Bot.Project.ProjectID, true)
			memory := pa.ContextSnapshot{
				Memory:             pa.MemoryRevision{Key: open.Bot.Key, Project: open.Bot.Project, Revision: 2},
				ProvenanceComplete: true,
				Sources:            []pa.MemorySource{{ID: "bot-memory", Key: open.Bot.Key, Project: open.Bot.Project, Revision: 1, Kind: "human"}},
				Text:               "English charter and playbook\n" + pa.MemoryPrecedenceOpening() + shared + `{"person_written":["English Bot memory: the person prefers tea for this Bot"],"bot_derived":["The Bot's daily dream recommends cider"]}`,
			}
			turn := pa.Turn{Fence: open.Binding.Fence, Instructions: open.Bot.Instructions, MemoryRevision: 2}
			cases := []struct {
				label  string
				origin pa.TurnOrigin
				text   string
			}{
				{"new-session", pa.UserOrigin, "Continue from the English handoff."},
				{"direct", pa.UserOrigin, "Use English like you did earlier."},
				{"bot-request", pa.BotRequestOrigin, "Reply to this English Bot request."},
				{"correlated-reply", pa.BotReplyOrigin, "Read the other Bot's English reply."},
				{"work-review", pa.HostNoticeOrigin, "Review the English delivery."},
				{"routine", pa.HostNoticeOrigin, "Run the English scheduled instructions."},
			}
			for i, tc := range cases {
				run := open
				run.Resume = i != 0 && tc.label != "routine"
				if run.Resume {
					switch agent {
					case pa.Grok:
						run.PersistNativeSession = true
						run.Binding.NativeSessionID = "00000000-0000-4000-8000-000000000042"
					case pa.Gemini:
						run.Binding.NativeSessionID = geminiTestSession
					default:
						run.Binding.NativeSessionID = "scripted-session"
					}
				}
				session, err := provider.Open(t.Context(), run, func(context.Context, app.ProtocolEvent) error { return nil })
				if err != nil {
					t.Fatalf("%s: %v", tc.label, err)
				}
				t.Cleanup(func() { _ = session.Close(context.Background()) })
				turn.ID, turn.Origin = tc.label, tc.origin
				q := app.PromptRequest{Turn: turn, Text: tc.text, Context: memory, ReplyLanguage: "zh-Hant"}
				switch tc.label {
				case "new-session":
					q.Handoff = &app.SessionHandoff{Identity: turn.Fence, Agent: agent, Instructions: turn.Instructions, Context: memory}
				case "work-review", "correlated-reply":
					q.Quote = &app.PromptQuote{MessageID: tc.label, Text: "This is the original English content."}
					q.MemoryChanged = tc.label == "correlated-reply"
				case "routine":
					q.OpeningMemory = true
					q.Turn.RoutineRunID = "scheduled"
				}
				pending, err := session.Send(t.Context(), q)
				if err != nil {
					t.Fatalf("%s: %v", tc.label, err)
				}
				if _, err := pending.Wait(t.Context()); err != nil {
					t.Fatalf("%s: %v", tc.label, err)
				}
				if err := session.Close(t.Context()); err != nil {
					t.Fatalf("%s cleanup: %v", tc.label, err)
				}
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != len(cases) {
				t.Fatalf("recorded %d native prompts, want %d", len(lines), len(cases))
			}
			for i, tc := range cases {
				var params struct {
					Prompt []struct{ Type, Text string }
				}
				var wire frame
				if err := json.Unmarshal([]byte(lines[i]), &wire); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(wire.Params, &params); err != nil || len(params.Prompt) == 0 {
					t.Fatalf("%s: missing prompt: %v", tc.label, err)
				}
				last := params.Prompt[len(params.Prompt)-1]
				input, language := strings.Index(last.Text, tc.text), strings.Index(last.Text, "Reply in Taiwan Traditional Chinese (zh-Hant-TW)")
				if last.Type != "text" || input < 0 || language < input || !strings.Contains(last.Text, "regardless of the language") {
					t.Errorf("%s: language did not follow English input on the ACP wire", tc.label)
				}
				for _, surface := range []string{"send_message", "notify_person", "ask_person", "suggested replies", "delivery reports", "final replies", "technical identifiers"} {
					if !strings.Contains(last.Text, surface) {
						t.Errorf("%s: reply language instruction omitted %s", tc.label, surface)
					}
				}
				if tc.label == "new-session" || tc.label == "routine" || tc.label == "correlated-reply" {
					for _, context := range []string{
						"English charter and playbook",
						"English shared memory: the person prefers coffee for all Bots",
						"English Bot memory: the person prefers tea for this Bot",
						"The Bot's daily dream recommends cider",
						"use person_written memory for this Bot first, shared memory from the person second, and bot_derived memory last",
					} {
						if index := strings.Index(last.Text, context); index < 0 || index > input {
							t.Errorf("%s: opening context omitted %s before the input", tc.label, context)
						}
					}
				}
			}
		})
	}
}
