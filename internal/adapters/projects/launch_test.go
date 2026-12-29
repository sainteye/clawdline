package projects

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/openrouter"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/modelcatalog"
	"github.com/sainteye/clawdline/internal/domain/project"
)

func TestLaunchClearsInheritedSquadCapabilityAndSetsOnlyItsOwn(t *testing.T) {
	t.Setenv("CLAWDLINE_SQUAD_CAPABILITY_FILE", "/stale")
	t.Setenv("CLAWDLINE_ANTIGRAVITY_CAPABILITY_FILE", "/stale-native")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, assistant := range []string{AssistantClaude, AssistantCodex} {
		launch, err := Admit(LaunchRequest{ProjectRoot: "/project", Assistant: assistant})
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name, command, want string
		}{
			{"ordinary", launch.ShellCommand(), ""},
			{"role", launch.ShellCommandWithEnv([]string{"CLAWDLINE_SQUAD_CAPABILITY_FILE='/own'"}), "/own"},
		} {
			t.Run(assistant+"/"+tc.name, func(t *testing.T) {
				end := strings.LastIndex(tc.command, " "+assistant)
				if end < 0 {
					t.Fatalf("missing assistant in %q", tc.command)
				}
				prefix := tc.command[:end]
				out, err := exec.Command("sh", "-c", prefix+" sh -c 'printf %s \"${CLAWDLINE_SQUAD_CAPABILITY_FILE-}${CLAWDLINE_ANTIGRAVITY_CAPABILITY_FILE-}\"'").Output()
				if err != nil {
					t.Fatal(err)
				}
				if string(out) != tc.want {
					t.Fatalf("capability = %q, want %q", out, tc.want)
				}
			})
		}
	}
}

// The line a new terminal is typed is the one thing on the start route a
// person's machine executes, so its exact spelling is pinned here.
func TestLaunchLineIsTheSwiftAppsLine(t *testing.T) {
	state := t.TempDir()
	t.Setenv("CLAWDLINE_NEXT_DIR", state)
	pathEnv := "PATH='" + filepath.Join(state, "bin") + "'" + string(os.PathListSeparator) + `"$PATH"`
	l, err := Admit(LaunchRequest{ProjectRoot: "/tmp/it's here", Assistant: AssistantClaude})
	if err != nil {
		t.Fatal(err)
	}
	want := "cd '/tmp/it'\\''s here' && env -u CLAUDECODE -u CLAUDE_CODE_SESSION_ID -u CLAUDE_CODE_CHILD_SESSION " +
		"-u CLAUDE_PID -u CLAUDE_CODE_MESSAGING_SOCKET -u CLAUDE_CODE_MESSAGING_TOKEN " +
		"-u CLAUDE_CODE_BRIDGE_SESSION_ID -u CLAUDE_EFFORT -u AI_AGENT -u CLAWDLINE_SQUAD_CAPABILITY_FILE -u CLAWDLINE_ANTIGRAVITY_CAPABILITY_FILE " + pathEnv + " claude"
	if got := l.ShellLine(); got != want {
		t.Fatalf("line\n got %q\nwant %q", got, want)
	}
	r, err := Admit(LaunchRequest{ProjectRoot: "/p", Assistant: AssistantCodex, Model: "opus",
		Resume: "0f1e0000-0000-4000-8000-000000000001"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := r.ShellCommand(), "env -u CODEX_THREAD_ID -u CODEX_SESSION_ID -u CODEX_SANDBOX "+
		"-u CODEX_SANDBOX_NETWORK_DISABLED -u CLAWDLINE_SQUAD_CAPABILITY_FILE -u CLAWDLINE_ANTIGRAVITY_CAPABILITY_FILE "+
		"PATH='"+filepath.Join(state, "bin")+`':"$(dirname "$(command -v codex)")":"$PATH"`+
		" codex resume 0f1e0000-0000-4000-8000-000000000001 --model opus"; got != want {
		t.Fatalf("resume first\n got %q\nwant %q", got, want)
	}
}

func TestCodexLaunchUsesNodeBesideCodex(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAWDLINE_NEXT_DIR", filepath.Join(root, "state"))
	wrong := filepath.Join(root, "project-bin")
	installed := filepath.Join(root, "installed-bin")
	for _, dir := range []string{wrong, installed} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		filepath.Join(wrong, "node"):      "#!/bin/sh\necho wrong-node\n",
		filepath.Join(installed, "node"):  "#!/bin/sh\necho installed-node\n",
		filepath.Join(installed, "codex"): "#!/usr/bin/env node\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	l, err := Admit(LaunchRequest{ProjectRoot: root, Assistant: AssistantCodex})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", l.ShellCommand())
	cmd.Env = append(os.Environ(), "PATH="+strings.Join([]string{wrong, installed, "/usr/bin", "/bin"}, string(os.PathListSeparator)))
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "installed-node" {
		t.Fatalf("codex used wrong Node: output %q, error %v", out, err)
	}
}

func TestStartedAssistantCanFindClawdlineOnPATH(t *testing.T) {
	state := t.TempDir()
	t.Setenv("CLAWDLINE_NEXT_DIR", state)
	l, err := Admit(LaunchRequest{ProjectRoot: "/project", Assistant: AssistantCodex})
	if err != nil {
		t.Fatal(err)
	}
	want := "PATH='" + filepath.Join(state, "bin") + "'" + string(os.PathListSeparator)
	if got := l.ShellCommand(); !strings.Contains(got, want) {
		t.Fatalf("started assistant cannot find Clawdline: %q lacks %q", got, want)
	}
}

func TestLaunchRefusesWhatIsNotAName(t *testing.T) {
	for _, req := range []LaunchRequest{
		{ProjectRoot: "relative", Assistant: AssistantClaude},
		{ProjectRoot: "/a\nb", Assistant: AssistantClaude},
		{ProjectRoot: "/a", Assistant: "sh"},
		{ProjectRoot: "/a", Assistant: AssistantClaude, Model: "opus; rm -rf ~"},
		{ProjectRoot: "/a", Assistant: AssistantClaude, Resume: "0F1E0000-0000-4000-8000-000000000001"},
		{ProjectRoot: "/a", Assistant: AssistantClaude, Resume: "--dangerously"},
	} {
		if _, err := Admit(req); err == nil {
			t.Errorf("admitted %+v", req)
		}
	}
}

func TestSquadSnapshotPromptReplacesMutablePersonaFile(t *testing.T) {
	path := "/private/state/squad/launches/abcdefghijklmnopqrstuv/personas/architect.md"
	for _, assistant := range []string{AssistantClaude, AssistantCodex} {
		launch, err := Admit(LaunchRequest{ProjectRoot: "/project", Assistant: assistant,
			Persona: "architect", SquadPromptPath: path})
		if err != nil {
			t.Fatal(err)
		}
		command := launch.ShellCommand()
		if !strings.Contains(command, path) || strings.Contains(command, "/personas/architect.md /personas/architect.md") {
			t.Fatalf("snapshot prompt missing or duplicated: %s", command)
		}
	}
	if _, err := Admit(LaunchRequest{ProjectRoot: "/project", Assistant: AssistantClaude,
		Persona: "community.example.persona.editor", SquadPromptPath: "/private/state/squad/prompt.md"}); err != nil {
		t.Fatalf("resolved custom persona refused: %v", err)
	}
	if _, err := Admit(LaunchRequest{ProjectRoot: "/project", Assistant: AssistantClaude,
		SquadPromptPath: "relative/prompt.md"}); err == nil {
		t.Fatal("relative snapshot prompt admitted")
	}
}

func TestPlanTable(t *testing.T) {
	cases := []struct {
		choice TerminalChoice
		iterm  bool
		tmux   TmuxReach
		want   PlanKind
	}{
		// iTerm2 open and tmux installed, running or not: a tmux session with
		// an iTerm2 tab as its viewer.
		{TerminalAuto, true, TmuxRunning, PlanITermTmux},
		{TerminalAuto, true, TmuxInstalled, PlanITermTmux},
		{TerminalITerm, true, TmuxRunning, PlanITermTmux},
		{TerminalITerm, true, TmuxInstalled, PlanITermTmux},
		// Without tmux, exactly the native tab it always was.
		{TerminalAuto, true, TmuxAbsent, PlanITerm},
		{TerminalITerm, true, TmuxAbsent, PlanITerm},
		// The escape hatch is the native tab whatever tmux there is.
		{TerminalITermNative, true, TmuxRunning, PlanITerm},
		{TerminalITermNative, true, TmuxInstalled, PlanITerm},
		{TerminalITermNative, true, TmuxAbsent, PlanITerm},
		{TerminalITermNative, false, TmuxRunning, PlanNotRunning},
		{ParseTerminalChoice("iterm_native"), true, TmuxRunning, PlanITerm},
		{TerminalAuto, false, TmuxRunning, PlanTmux},
		{TerminalAuto, false, TmuxInstalled, PlanTmuxDetached},
		{TerminalAuto, false, TmuxAbsent, PlanNotRunning},
		{TerminalITerm, false, TmuxRunning, PlanNotRunning},
		{TerminalTmux, true, TmuxRunning, PlanTmux},
		{TerminalTmux, true, TmuxInstalled, PlanTmuxDetached},
		{TerminalTmux, true, TmuxAbsent, PlanNoTmux},
		{ParseTerminalChoice("ghostty"), false, TmuxRunning, PlanTmux},
	}
	for _, c := range cases {
		if got := ChoosePlan(c.choice, c.iterm, c.tmux); got != c.want {
			t.Errorf("%v %v %v: got %v want %v", c.choice, c.iterm, c.tmux, got, c.want)
		}
	}
}

// The attach line a person is given names the session exactly and survives
// zsh, which reads a bare word opening with `=` as a command to look up.
func TestTmuxAttachSessionCommandQuotesTheExactTarget(t *testing.T) {
	if got, want := TmuxAttachSessionCommand("clawdline-task-aaaaaaaa"),
		"tmux attach -t '=clawdline-task-aaaaaaaa'"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A dispatched child and a `-p` probe are not conversations anybody had.
func TestClaudePastKeepsOnlyConversations(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	place := Place{ID: "x", Path: "/work/app"}
	dir := filepath.Join(home, ".claude", "projects", Slug(place.Path))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(id, body string) {
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("11111111-1111-4111-8111-111111111111",
		`{"type":"file-history-snapshot","x":"\"type\":\"user\""}`+"\n"+
			`{"type":"user","message":{"content":"fix the login page\nmore"}}`+"\n")
	write("22222222-2222-4222-8222-222222222222",
		`{"type":"user","message":{"content":[{"type":"text","text":"You are a Clawdline CHILD agent for task 1"}]}}`+"\n")
	write("33333333-3333-4333-8333-333333333333",
		`{"type":"user","entrypoint":"sdk-cli","message":{"content":"what is 2+2"}}`+"\n")
	write("not-a-uuid", `{"type":"user","message":{"content":"hi"}}`+"\n")
	got := ClaudePast(place, nil, PastTitles{}, 10, 10)
	if len(got) != 1 || got[0].Title != "fix the login page" {
		t.Fatalf("got %+v", got)
	}
}

func TestCodexListedDropsChildrenAndOtherDirectories(t *testing.T) {
	body := []byte(`{"id":1,"result":{"data":[
		{"id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","cwd":"/p","updatedAt":20,"preview":"first line\nsecond","name":null},
		{"id":"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb","cwd":"/p","updatedAt":30,"preview":"x","name":" Named "},
		{"id":"cccccccc-cccc-4ccc-8ccc-cccccccccccc","cwd":"/p","updatedAt":40,"preview":"You are a Clawdline CHILD agent for task 9"},
		{"id":"dddddddd-dddd-4ddd-8ddd-dddddddddddd","cwd":"/q","updatedAt":50,"preview":"elsewhere"}
	]}}`)
	got := codexListed(body, "/p", map[string]bool{"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa": true}, PastTitles{})
	if len(got) != 2 || got[0].Title != "Named" || got[1].Title != "first line" || !got[1].Live {
		t.Fatalf("got %+v", got)
	}
}

// A Board item that opened a Feature Root already gave the session its real
// name. The assistant's generated name or the briefing's first line must not
// hide it in the list used to resume earlier conversations.
func TestPastRootAssignmentTitleWinsBelowAManualTitle(t *testing.T) {
	titles := PastTitles{
		Recorded:     func(string) (string, string) { return "Read root assignment", "" },
		Manual:       func(id, custom string) string { return "" },
		Orchestrator: func(string) string { return "Fix the Session title" },
	}
	if got := displayedTitle("p", "session-a", front{opening: "Read root assignment"}, titles); got != "Fix the Session title" {
		t.Fatalf("Claude title: %q", got)
	}
	body := []byte(`{"id":1,"result":{"data":[
		{"id":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","cwd":"/p","updatedAt":20,"preview":"Read root assignment","name":"Implement assigned feature"}
	]}}`)
	got := codexListed(body, "/p", nil, titles)
	if len(got) != 1 || got[0].Title != "Fix the Session title" {
		t.Fatalf("Codex title: %+v", got)
	}
	titles.Manual = func(id, custom string) string { return "Person's title" }
	if got := displayedTitle("p", "session-a", front{opening: "Read root assignment"}, titles); got != "Person's title" {
		t.Fatalf("manual title: %q", got)
	}
	got = codexListed(body, "/p", nil, titles)
	if len(got) != 1 || got[0].Title != "Person's title" {
		t.Fatalf("Codex manual title: %+v", got)
	}
	titles.Manual = func(id, custom string) string { return "" }
	titles.AgentNamed = func(string) bool { return true }
	titles.Recorded = func(string) (string, string) { return "Person's /rename", "Person's /rename" }
	if got := displayedTitle("p", "session-a", front{opening: "Read root assignment"}, titles); got != "Person's /rename" {
		t.Fatalf("explicit /rename: %q", got)
	}
}

// A title Claude Code wrote from nothing but pasted images gives way to the
// fallback name; one a person typed never does.
func TestWeakTitleStepsAsideOnlyForAFallback(t *testing.T) {
	images := front{opening: "[Image #1] [Image #2]", said: "[Image #1] [Image #2]"}
	titles := func(custom, fallback string) PastTitles {
		return PastTitles{
			Recorded:  func(string) (string, string) { return "Image review", custom },
			Automatic: func(string) string { return fallback },
		}
	}
	if got := displayedTitle("p", "id", images, titles("", "檢視點滴素材")); got != "檢視點滴素材" {
		t.Fatalf("weak title kept: %q", got)
	}
	if got := displayedTitle("p", "id", images, titles("", "")); got != "Image review" {
		t.Fatalf("no fallback, title must stay: %q", got)
	}
	if !titleIsWeak("Ship today", "", "ship today!", true) || titleIsWeak("Fix the parser bug", "", "fix the bug", true) {
		t.Fatal("restatement is one-way containment")
	}
	if titleIsWeak("Image review", "Image review", "[Image #1]", true) {
		t.Fatal("a /rename is never weak")
	}
}

// Codex's reasoning effort reaches the command line as `--config
// model_reasoning_effort=…`, after the model, which is where the Swift app's
// measured line has it.
func TestLaunchCarriesTheCodexReasoningEffort(t *testing.T) {
	state := t.TempDir()
	t.Setenv("CLAWDLINE_NEXT_DIR", state)
	pathEnv := project.AssistantPathEnv(AssistantCodex, filepath.Join(config.Dir(), "bin"))
	l, err := Admit(LaunchRequest{ProjectRoot: "/p", Assistant: AssistantCodex,
		Model: "gpt-5.6-sol", ReasoningEffort: "xhigh"})
	if err != nil {
		t.Fatal(err)
	}
	want := "env -u CODEX_THREAD_ID -u CODEX_SESSION_ID -u CODEX_SANDBOX " +
		"-u CODEX_SANDBOX_NETWORK_DISABLED -u CLAWDLINE_SQUAD_CAPABILITY_FILE -u CLAWDLINE_ANTIGRAVITY_CAPABILITY_FILE " + pathEnv + " codex --model gpt-5.6-sol --config model_reasoning_effort=xhigh"
	if got := l.ShellCommand(); got != want {
		t.Fatalf("line\n got %q\nwant %q", got, want)
	}
	// With no model of its own it is still the only extra flag.
	l, err = Admit(LaunchRequest{ProjectRoot: "/p", Assistant: AssistantCodex, ReasoningEffort: "high"})
	if err != nil || strings.Join(l.Arguments, " ") != "--config model_reasoning_effort=high" {
		t.Fatalf("arguments %v (%v)", l.Arguments, err)
	}
	// And an unnamed one adds nothing at all.
	l, err = Admit(LaunchRequest{ProjectRoot: "/p", Assistant: AssistantCodex})
	if err != nil || len(l.Arguments) != 0 {
		t.Fatalf("arguments %v (%v)", l.Arguments, err)
	}
}

// The last gate before a command line is a closed list, and it refuses what
// the brief's own check would have: a value that is not one of the two names,
// and the setting on the assistant that has no such flag.
func TestLaunchRefusesAReasoningEffortItCannotType(t *testing.T) {
	for _, req := range []LaunchRequest{
		{ProjectRoot: "/p", Assistant: AssistantCodex, ReasoningEffort: "medium"},
		{ProjectRoot: "/p", Assistant: AssistantCodex, ReasoningEffort: "high; rm -rf ~"},
		{ProjectRoot: "/p", Assistant: AssistantClaude, ReasoningEffort: "high"},
	} {
		if _, err := Admit(req); err == nil {
			t.Errorf("admitted %+v", req)
		}
	}
}

func TestOnlyCodexIsToldToSkipItsUpdateCheck(t *testing.T) {
	if got := UpdateCheckArgs(AssistantClaude); got != nil {
		t.Fatalf("Claude Code was given %v", got)
	}
	if got := strings.Join(UpdateCheckArgs(AssistantCodex), " "); got != "-c check_for_update_on_startup=false" {
		t.Fatalf("Codex was given %q", got)
	}
}

// Execute the exact admitted standalone command against an owned inert script;
// no vendor binary, account, network or model is involved.
func TestAntigravityLaunchClearsParentCapabilitiesBeforeSettingItsOwn(t *testing.T) {
	t.Setenv("CLAWDLINE_SQUAD_CAPABILITY_FILE", "/stale-role")
	t.Setenv("CLAWDLINE_ANTIGRAVITY_CAPABILITY_FILE", "/stale-native")
	path := filepath.Join(t.TempDir(), "synthetic agy")
	body := "#!/bin/sh\nprintf '%s|%s' \"${CLAWDLINE_SQUAD_CAPABILITY_FILE-}\" \"${CLAWDLINE_ANTIGRAVITY_CAPABILITY_FILE-}\"\n"
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := PrepareAntigravityContext("", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	launch, err := Admit(LaunchRequest{ProjectRoot: filepath.Dir(path), Assistant: AssistantAntigravity,
		Executable: path, PermissionMode: "plan", AntigravityContext: &c})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		{"ordinary", nil, "|"},
		{"native", []string{"CLAWDLINE_ANTIGRAVITY_CAPABILITY_FILE='/own-native'"}, "|/own-native"},
		{"role", []string{"CLAWDLINE_ANTIGRAVITY_CAPABILITY_FILE='/own-native'", "CLAWDLINE_SQUAD_CAPABILITY_FILE='/own-role'"}, "/own-role|/own-native"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := exec.Command("sh", "-c", launch.ShellCommandWithEnv(tc.env)).CombinedOutput()
			if err != nil || string(out) != tc.want {
				t.Fatalf("capability environment = %q, %v", out, err)
			}
		})
	}
}

func TestRouterLaunchAndResumeUseTheSameProviderWithoutExposingKey(t *testing.T) {
	state, homeDir := t.TempDir(), t.TempDir()
	t.Setenv("CLAWDLINE_NEXT_DIR", state)
	t.Setenv("HOME", homeDir)
	const key = "test-router-credential"
	const id = "0f1e0000-0000-4000-8000-000000000001"
	req := LaunchRequest{ProjectRoot: homeDir, Assistant: AssistantCodex, Model: "openrouter-glm-5.4"}
	if _, err := Admit(req); err != modelcatalog.ErrOpenRouterKeyMissing {
		t.Fatalf("missing key: %v", err)
	}
	if err := openrouter.Save(state, key); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(homeDir, ".codex", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-"+id+".jsonl"), []byte(`{"type":"turn_context","payload":{"model":"z-ai/glm-5.4"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, resume := range []string{"", id} {
		req.Resume = resume
		if resume != "" {
			req.Model = CodexResumeModel(id)
		}
		launch, err := Admit(req)
		if err != nil {
			t.Fatal(err)
		}
		line := launch.ShellCommand()
		if !strings.Contains(line, "--model z-ai/glm-5.4") || !strings.Contains(line, "https://openrouter.ai/api/v1") || strings.Contains(line, key) {
			t.Fatal("missing provider or exposed key")
		}
	}
}
