package projectassistantacp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type noopNativeTools struct{}

func (noopNativeTools) SendMessage(context.Context, string, string) error { return nil }
func (noopNativeTools) Dispatch(context.Context, string, string, string, []string) (pa.WorkLink, error) {
	return pa.WorkLink{}, nil
}
func (noopNativeTools) Status(context.Context, string) (pa.WorkLink, error) {
	return pa.WorkLink{}, nil
}
func (noopNativeTools) Memory(context.Context) ([]pa.MemoryEntry, error) { return nil, nil }
func (noopNativeTools) EditMemory(context.Context, string, app.MemoryEdit) error {
	return refusal(pa.Disabled, "native_memory")
}

type sessionConfigTeamTools struct {
	noopNativeTools
	enabled atomic.Bool
}

func (t *sessionConfigTeamTools) TeamAvailable(context.Context) error {
	if !t.enabled.Load() {
		return refusal(pa.ScopeDenied, "manage_team")
	}
	return nil
}
func (*sessionConfigTeamTools) Team(context.Context, string, json.RawMessage) (any, error) {
	return nil, nil
}

func configuredProvider(t *testing.T, agent pa.Agent, mode string) (*Provider, app.OpenRequest, string) {
	t.Helper()
	if runtime.GOOS == "windows" || inventoryUnavailable() {
		t.Skip("native supervisor unavailable")
	}
	fence := testFence()
	q := app.OpenRequest{Bot: pa.Bot{Key: fence.Key, Project: fence.Project, Agent: agent, ConversationID: fence.ConversationID, Instructions: pa.InstructionSnapshot{Revision: 7, Text: "Answer within this Project's fixed role."}}, Binding: pa.ExecutionBinding{Fence: fence, Agent: agent, InstructionRevision: 7}, Directory: t.TempDir(), Tools: noopNativeTools{}}
	path := filepath.Join(t.TempDir(), "session-request.json")
	cfg := peerConfiguration(t, mode)
	cfg.Environment = append(cfg.Environment, "CLAWDLINE_ACP_PARAMS_FILE="+path)
	limits, native := testLimits(), nativeLimits()
	// Exercise the real supervisor at its installed census cadence and cleanup
	// budget. Tests that inject deadline faults supply their own bounds.
	limits.DescendantPoll = native.DescendantPoll
	limits.CleanupTimeout = native.CleanupTimeout
	p, err := NewProvider(ProviderOptions{Limits: limits, Configurations: map[pa.Agent]Configuration{agent: cfg}, Verify: func(context.Context, pa.Bot, Configuration) (pa.Capabilities, error) {
		return pa.Capabilities{Key: fence.Key, Project: fence.Project, Agent: agent, CLIVersion: "scripted", AdapterVersion: "scripted", Evidence: "scripted only; no native readiness", ReadOnlyEnforced: true, NativeMemory: pa.NativeMemoryDisabled, NativeMemoryVerified: true, Resume: true, SendMessage: true}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	return p, q, path
}
func TestProviderPassesCapturedInstructionsAndOwnedMCPOnNewAndLoad(t *testing.T) {
	for _, agent := range []pa.Agent{pa.ClaudeCode, pa.Codex} {
		for _, resume := range []bool{false, true} {
			t.Run(string(agent)+map[bool]string{false: "-new", true: "-load"}[resume], func(t *testing.T) {
				mode := "configure-codex"
				if agent == pa.ClaudeCode {
					mode = "configure-claude"
				}
				p, q, path := configuredProvider(t, agent, mode)
				q.Resume = resume
				q.ScratchDir = t.TempDir()
				if agent == pa.ClaudeCode && resume {
					tools := &sessionConfigTeamTools{}
					tools.enabled.Store(true)
					q.Bot.Lead, q.Tools = true, tools
				}
				if resume {
					q.Binding.NativeSessionID = "scripted-session"
				}
				if _, err := p.Capabilities(context.Background(), q.Bot); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("metadata read started process", err)
				}
				session, err := p.Open(context.Background(), q, func(context.Context, app.ProtocolEvent) error { return nil })
				if err != nil {
					t.Fatal(err)
				}
				defer session.Close(context.Background())
				request, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var wire struct {
					Method string                     `json:"method"`
					Params map[string]json.RawMessage `json:"params"`
				}
				if err = json.Unmarshal(request, &wire); err != nil {
					t.Fatal(err)
				}
				if wire.Method != map[bool]string{false: "session/new", true: "session/load"}[resume] {
					t.Fatal(wire.Method)
				}
				var scratch []string
				if err := json.Unmarshal(wire.Params["additionalDirectories"], &scratch); err != nil ||
					len(scratch) != 1 || scratch[0] != q.ScratchDir {
					t.Fatalf("additional directories = %q, %v", scratch, err)
				}
				var servers []struct {
					Type, Name, URL string
					Headers         []struct{ Name, Value string }
				}
				if err = json.Unmarshal(wire.Params["mcpServers"], &servers); err != nil || len(servers) != 1 {
					t.Fatal("owned MCP missing", err, string(request))
				}
				if servers[0].Type != "http" || servers[0].Name != "clawdline" || !strings.HasPrefix(servers[0].URL, "http://127.0.0.1:") || len(servers[0].Headers) != 1 || servers[0].Headers[0].Name != "Authorization" {
					t.Fatal("wrong MCP wire", servers)
				}
				if !strings.Contains(string(request), q.Bot.Instructions.Text) {
					t.Fatal("fixed instructions missing")
				}
				for _, want := range []string{"To supplement a request you sent", "reply_to_exchange_id", "Retry uncertain calls with the same key and arguments"} {
					if !strings.Contains(string(request), want) {
						t.Fatalf("Bot collaboration guidance is missing %q", want)
					}
				}
				if agent == pa.Codex {
					var prompt struct {
						Mode    string
						Content []struct{ Type, Text string }
					}
					if json.Unmarshal(wire.Params["systemPrompt"], &prompt) != nil || prompt.Mode != "append" || len(prompt.Content) != 1 || !framed(prompt.Content[0].Text, q.Bot.Instructions.Text) {
						t.Fatal("Codex system prompt", string(request))
					}
					guidance := prompt.Content[0].Text
					gmail := strings.Index(guidance, "use the connected Codex Gmail tools first")
					browser := strings.Index(guidance, "\nBrowser: ")
					if gmail < 0 || browser < gmail || !strings.Contains(guidance[gmail:browser], "Honor access denials and approval decisions on both routes") {
						t.Fatal("Codex did not receive Gmail-first guidance with the browser permission boundary")
					}
				}
				// As Codync: the adapter's setting sources, MCP servers and hooks
				// stay; native memory and dreaming are off; the Host tools allowed.
				if agent == pa.ClaudeCode {
					var meta struct {
						SystemPrompt struct {
							Append                 string
							ExcludeDynamicSections bool
						}
						ClaudeCode struct {
							Options struct {
								Tools, SettingSources, AllowedTools                       []string
								StrictMcpConfig, AllowDangerouslySkipPermissions          bool
								PersistSession, PromptSuggestions, AgentProgressSummaries *bool
								Settings                                                  struct {
									AutoMemoryEnabled, AutoDreamEnabled, DisableAllHooks bool
									Env                                                  map[string]string
								}
							}
						}
					}
					if err = json.Unmarshal(wire.Params["_meta"], &meta); err != nil {
						t.Fatal(err)
					}
					if strings.Contains(meta.SystemPrompt.Append, "Codex Gmail tools") {
						t.Fatal("Claude received Codex Gmail guidance")
					}
					teamHint := strings.Contains(meta.SystemPrompt.Append, "create_bot") && strings.Contains(meta.SystemPrompt.Append, "folder") &&
						strings.Contains(meta.SystemPrompt.Append, "registered Project")
					if teamHint != q.Bot.Lead {
						t.Fatal("Claude session did not receive the expected team tool scope")
					}
					o := meta.ClaudeCode.Options
					if o.Settings.Env["CLAUDE_CODE_DISABLE_BACKGROUND_TASKS"] != "1" {
						t.Fatal("Claude Bot still advertises Bash background work that cannot survive session cleanup")
					}
					// Claude Code checks the schema before any hook runs, so
					// its own validation error is what the model receives; the
					// prompt must say what that error means and what to do.
					for _, want := range []string{"An unexpected parameter `run_in_background` was provided", "nothing ran", `clawdline callback --title "<short title>" -- <command>`, "without run_in_background"} {
						if !strings.Contains(meta.SystemPrompt.Append, want) {
							t.Fatalf("Claude Bot cannot replace a refused background call: prompt lacks %q", want)
						}
					}
					for _, value := range []*bool{o.PersistSession, o.PromptSuggestions, o.AgentProgressSummaries} {
						if value == nil || *value {
							t.Fatal("native persistence or background models enabled")
						}
					}
					if !framed(meta.SystemPrompt.Append, q.Bot.Instructions.Text) || !meta.SystemPrompt.ExcludeDynamicSections || o.Tools != nil || strings.Join(o.AllowedTools, ",") != "mcp__clawdline__send_message,mcp__clawdline__dispatch_work,mcp__clawdline__work_status,mcp__clawdline__message_work,mcp__clawdline__read_memory,mcp__clawdline__search_memory,mcp__clawdline__edit_memory,mcp__clawdline__read_webhook_guide,mcp__clawdline__routine_webhook_status,mcp__clawdline__ask_person,mcp__clawdline__notify_person,mcp__clawdline__list_questions,mcp__clawdline__withdraw_question,mcp__clawdline__request_secret" || o.SettingSources != nil || o.StrictMcpConfig || o.AllowDangerouslySkipPermissions || o.Settings.AutoMemoryEnabled || o.Settings.AutoDreamEnabled || o.Settings.DisableAllHooks {
						t.Fatal("Claude owned preset", string(request))
					}
				}
				if err = session.Close(context.Background()); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
func TestProviderRejectsChangedAdapterBeforeSessionCreation(t *testing.T) {
	p, q, path := configuredProvider(t, pa.Codex, "configure-codex-wrong-version")
	session, err := p.Open(context.Background(), q, func(context.Context, app.ProtocolEvent) error { return nil })
	if session != nil || pa.Code(err) != pa.ProviderVersionUnsupported {
		t.Fatal(session, err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("session created before adapter verification")
	}
}
func TestProviderPreservesPartialCleanupHandleAndSealsToolsFirst(t *testing.T) {
	p, q, _ := configuredProvider(t, pa.Codex, "configure-codex-wrong-version")
	var attempts atomic.Int32
	p.o.OpenMCP = func(context.Context, app.OpenRequest) (OwnedMCP, error) {
		return OwnedMCP{Fence: testFence(), URL: "http://127.0.0.1:12345/mcp", BearerToken: "owned", Revoke: func(context.Context) error {
			if attempts.Add(1) == 1 {
				return errors.New("injected cleanup uncertainty")
			}
			return nil
		}}, nil
	}
	session, err := p.Open(context.Background(), q, func(context.Context, app.ProtocolEvent) error { return nil })
	if session == nil || pa.Code(err) != pa.ExecutionEffectUnknown || attempts.Load() != 1 {
		t.Fatal("cleanup handle dropped", session, err, attempts.Load())
	}
	if err = session.Close(context.Background()); err != nil || attempts.Load() != 2 {
		t.Fatal("explicit cleanup retry", err, attempts.Load())
	}
}
func TestProviderOpenMCPFailureClosesProcessWithoutOwnedCleanupLock(t *testing.T) {
	p, q, _ := configuredProvider(t, pa.ClaudeCode, "configure-claude")
	p.o.OpenMCP = func(context.Context, app.OpenRequest) (OwnedMCP, error) {
		return OwnedMCP{}, refusal(pa.AuthRequired, "connector_credential")
	}
	session, err := p.Open(context.Background(), q, func(context.Context, app.ProtocolEvent) error { return nil })
	var notStarted *app.OpenNotStarted
	var failed *pa.Failure
	if session != nil || !errors.As(err, &notStarted) || !errors.As(err, &failed) || failed.Code != pa.AuthRequired || failed.Field != "connector_credential" {
		t.Fatalf("OpenMCP refusal: session=%v err=%v", session, err)
	}
}
func TestProviderRefusesUnownedOrRevokedToolsBeforeLaunching(t *testing.T) {
	for _, mutate := range []func(*app.OpenRequest){func(q *app.OpenRequest) { q.Tools = nil }, func(q *app.OpenRequest) { q.Binding.Revoked = true }, func(q *app.OpenRequest) { q.Binding.InstructionRevision++ }, func(q *app.OpenRequest) { q.Binding.Agent = pa.ClaudeCode }} {
		p, q, path := configuredProvider(t, pa.Codex, "configure-codex")
		mutate(&q)
		session, err := p.Open(context.Background(), q, func(context.Context, app.ProtocolEvent) error { return nil })
		if err == nil || session != nil {
			t.Fatal("unowned Open admitted")
		}
		if _, err = os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("unowned session started")
		}
	}
}

// framed is the Codync frame followed by the person's instructions: who the
// Bot is, how replies reach the user, that its Project grants nothing, and
// that its browser is its own tools, not the Session-only clawdline browser.
func framed(prompt, instructions string) bool {
	return strings.HasPrefix(prompt, "Agent profile:") && strings.HasSuffix(prompt, "\n"+instructions) &&
		strings.Contains(prompt, "use list_routines and save_routine") && strings.Contains(prompt, "message_bot with create_routine:true") &&
		strings.Contains(prompt, "save_routine with a webhook trigger and enabled:true") && strings.Contains(prompt, "routine_webhook_status") && strings.Contains(prompt, "send_message") && strings.Contains(prompt, "dispatch_work") && strings.Contains(prompt, "not a sandbox or a grant of access") &&
		strings.Contains(prompt, "browser_command") && strings.Contains(prompt, "session_unresolved") && strings.Contains(prompt, "Don't release it")
}

func TestDiscoveryCleanupUncertaintyKeepsTheManagedProfileHold(t *testing.T) {
	p, q, _ := configuredProvider(t, pa.Codex, "configure-codex")
	config, caps, e := p.admit(context.Background(), q.Bot)
	if e != nil {
		t.Fatal(e)
	}
	_, e = probeConfiguration(context.Background(), config, caps, p.o.Limits, q.Bot, q.Directory, "", func(c *Client) { c.p.setCleanupError(refusal(pa.ExecutionEffectUnknown, "synthetic_census_failure")) })
	var unknown *configurationCleanupFailure
	if !errors.As(e, &unknown) {
		t.Fatal("discovery cleanup was not retained", e)
	}
	released := false
	releaseConfiguration(func() { released = true }, e)
	if released {
		t.Fatal("uncertain discovery released the account")
	}
	releaseConfiguration(func() { released = true }, refusal(pa.Unsupported, "model"))
	if !released {
		t.Fatal("known clean refusal leaked its hold")
	}
}

func TestEveryAgentAcknowledgesDirectUserTasksBeforeWork(t *testing.T) {
	for _, agent := range []pa.Agent{pa.ClaudeCode, pa.Codex, pa.Grok, pa.Gemini} {
		t.Run(string(agent), func(t *testing.T) {
			prompt, _ := openedInstructions(t, agent)
			_, messages, found := strings.Cut(prompt, "\nMessages: ")
			if !found {
				t.Fatal("missing Messages guidance")
			}
			messages, _, _ = strings.Cut(messages, "\n")
			for _, rule := range []string{
				"When a turn starts with the user's own task instruction",
				"call send_message before starting or delegating work",
				"one short sentence restating what you understood and what you'll do next",
				"ask one clarifying question first",
				"Do it for another Bot's task request too.",
				"Skip it for quick questions, Bot replies, routines, or work-review turns",
				"Continue from a decision-card answer within its scope and skip this acknowledgement unless the user also gives a new task.",
				"For later messages, lead with the result",
				"Skip progress narration and repeated messages",
			} {
				if !strings.Contains(messages, rule) {
					t.Errorf("Messages guidance is missing %q", rule)
				}
			}
			if strings.Contains(messages, "Bot-to-Bot turns") {
				t.Error("Messages guidance still exempts Bot requests from the acknowledgement")
			}
			if strings.Contains(messages, "Don't send just to acknowledge") {
				t.Error("Messages guidance still discourages the first acknowledgement")
			}
			t.Log(messages)
		})
	}
}

func TestOnlyDesignatedLeadReceivesCoordinatorContext(t *testing.T) {
	q := app.OpenRequest{Bot: pa.Bot{Name: "Synthetic assistant", Agent: pa.Codex}, Directory: t.TempDir()}
	if strings.Contains(systemPrompt(q), "You are the lead assistant") {
		t.Fatal("ordinary Bot received lead role")
	}
	q.Bot.Lead = true
	prompt := systemPrompt(q)
	for _, fact := range []string{"You are the lead assistant", "list_bots", "message_bot", "correlated reply"} {
		if !strings.Contains(prompt, fact) {
			t.Fatalf("lead prompt does not mention %q", fact)
		}
	}
}

func TestEveryAgentSystemPromptAssignsWorkCloseOutOwnership(t *testing.T) {
	for _, agent := range []pa.Agent{pa.ClaudeCode, pa.Codex, pa.Grok, pa.Gemini} {
		t.Run(string(agent), func(t *testing.T) {
			prompt, _ := openedInstructions(t, agent)
			for _, want := range []string{
				`mode "root"`,
				"You own close-out",
				"message_work with close:true",
				"omitted close decisions",
			} {
				if !strings.Contains(prompt, want) {
					t.Errorf("systemPrompt for %s missing %q", agent, want)
				}
			}
		})
	}
}
