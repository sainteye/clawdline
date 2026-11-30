package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/sainteye/clawdline/internal/domain/session"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func syntheticAntigravityPermission(selected int) string {
	var b strings.Builder
	b.WriteString("Command\n────────────────────────\nRequesting permission for:\n   printf SAMPLE\n\nRun this command?\n")
	for i, label := range []string{"Yes, run command", "Yes, and always allow in this conversation for commands that start with 'printf'", "Yes, and always allow for commands that start with 'printf' (Persist to settings.json)", "No, cancel"} {
		prefix := "  "
		if i+1 == selected {
			prefix = "> "
		}
		b.WriteString(prefix + string(rune('1'+i)) + ". " + label + "\n")
	}
	b.WriteString("\n  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command\nesc to cancel                     Gemini 3.8 Flash · high")
	return b.String()
}

func TestAntigravityMenuUsesCurrentArrowSelection(t *testing.T) {
	for _, option := range []int{1, 2, 3, 4} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		selected := 1
		var keys []string
		read := func(context.Context) (string, error) { return syntheticAntigravityPermission(selected), nil }
		key := func(_ context.Context, k string) error {
			keys = append(keys, k)
			if k == "Down" {
				selected++
			}
			if k == "Up" {
				selected--
			}
			return nil
		}
		revision := session.ReadAntigravityScreen(syntheticAntigravityPermission(1), false).Revision
		if err := SubmitAntigravityMenu(ctx, read, key, revision, option); err != nil {
			t.Fatal(err)
		}
		if selected != option || len(keys) != option || keys[len(keys)-1] != "Enter" {
			t.Fatal(keys, selected)
		}
		cancel()
	}
}

func TestAntigravityMenuRejectsChangesAndUncertainKeys(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	before := syntheticAntigravityPermission(1)
	revision := session.ReadAntigravityScreen(before, false).Revision
	for _, changeAt := range []int{1, 2} {
		reads, keys := 0, 0
		err := SubmitAntigravityMenu(ctx, func(context.Context) (string, error) {
			reads++
			if reads >= changeAt {
				return strings.ReplaceAll(before, "SAMPLE", "OTHER"), nil
			}
			return before, nil
		}, func(context.Context, string) error { keys++; return nil }, revision, 1)
		if !errors.Is(err, ErrAntigravityMenuChanged) || keys != 0 {
			t.Fatal(err, keys)
		}
	}
	keys := 0
	sentinel := errors.New("uncertain write")
	err := SubmitAntigravityMenu(ctx, func(context.Context) (string, error) { return before, nil }, func(context.Context, string) error { keys++; return sentinel }, revision, 4)
	if !errors.Is(err, sentinel) || keys != 1 {
		t.Fatal("retried uncertain key", err, keys)
	}
	if err := SubmitAntigravityMenu(context.Background(), nil, nil, revision, 1); !errors.Is(err, ErrAntigravityMenuUnavailable) {
		t.Fatal(err)
	}
}

func TestAntigravityTextPreservesDraftAndChecksBeforeEnter(t *testing.T) {
	frame := strings.Repeat("─", 60)
	compose := func(text string) string {
		return "Antigravity CLI 1.4.5\n" + frame + "\n> " + text + "\n" + frame + "\n? for shortcuts                  Gemini 3.8 Flash · high"
	}
	for _, scenario := range []string{"sent", "draft", "slash", "menu after paste", "uncertain Enter", "cancelled"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			reads, pastes, keys := 0, 0, 0
			current := compose("")
			text := "SYNTHETIC_MESSAGE"
			if scenario == "draft" {
				current = compose("keep this")
			}
			if scenario == "slash" {
				text = "/usage"
			}
			if scenario == "cancelled" {
				cancel()
			}
			read := func(context.Context) (string, error) {
				reads++
				if scenario == "menu after paste" && reads > 2 {
					return syntheticAntigravityPermission(1), nil
				}
				return current, nil
			}
			paste := func(_ context.Context, text string) error { pastes++; current = compose(text); return nil }
			uncertain := errors.New("unknown key outcome")
			key := func(context.Context, string) error {
				keys++
				if scenario == "uncertain Enter" {
					return uncertain
				}
				return nil
			}
			err := SubmitAntigravityText(ctx, read, paste, key, text, false, time.Millisecond)
			switch scenario {
			case "sent":
				if err != nil || pastes != 1 || keys != 1 {
					t.Fatal(err, pastes, keys)
				}
			case "uncertain Enter":
				if !errors.Is(err, uncertain) || keys != 1 {
					t.Fatal(err, keys)
				}
			default:
				if err == nil || keys != 0 {
					t.Fatal(err, pastes, keys)
				}
			}
		})
	}
}

// fakeInput is a session whose screen is scripted look by look, and which
// records every paste, Enter and look in the order they happened.
type fakeInput struct {
	screens  []string // what each look answers; the last one repeats
	pasteErr error
	events   []string
	looks    int
}

func (f *fakeInput) paste(ctx context.Context, text string) error {
	if f.pasteErr != nil {
		return f.pasteErr
	}
	f.events = append(f.events, "paste")
	return nil
}

func (f *fakeInput) enter(ctx context.Context) error {
	f.events = append(f.events, "enter")
	return nil
}

func (f *fakeInput) screen(ctx context.Context) (string, bool) {
	i := min(f.looks, len(f.screens)-1)
	f.looks++
	f.events = append(f.events, "look:"+f.screens[i])
	return f.screens[i], true
}

const rule = "────────────────────────────────────────"

func composerScreen(line string) string {
	return strings.Join([]string{"❯ earlier message", "", rule, "❯ " + line, rule, "  ? for shortcuts"}, "\n")
}

// shellModeScreen is Claude Code in shell mode, as tmux captured it: the
// composer's caret is "!" and its status lines give way to one footer.
func shellModeScreen(line string) string {
	return strings.Join([]string{"❯ earlier message", "", rule, "!  " + line, rule, "  ! for shell mode"}, "\n")
}

// fastSubmit shortens every wait, so a test that waits out a window is quick.
func fastSubmit(t *testing.T) {
	t.Helper()
	pauses, nudges := submitPauses, nudgePauses
	t.Cleanup(func() { submitPauses, nudgePauses = pauses, nudges })
	submitPauses = []time.Duration{time.Millisecond}
	nudgePauses = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
}

func TestLaunchPasteConfirmsTheLineAndPressesEnterOnce(t *testing.T) {
	line := "exec synthetic-assistant"
	empty, shown := composerScreen(""), composerScreen(line)
	in := &fakeInput{screens: []string{empty, shown}}
	if _, err := pasteAndEnter(context.Background(), in, line, time.Second); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(in.events, "\n"), strings.Join([]string{"look:" + empty, "paste", "look:" + shown, "enter"}, "\n"); got != want {
		t.Fatalf("launch did not stop after the single confirmed Enter: %v", in.events)
	}
}

// The Enter comes after the first look that shows the paste, never before,
// however many looks that takes.
func TestSubmitPressesEnterOnlyAfterTheScreenShowsThePaste(t *testing.T) {
	fastSubmit(t)
	text := "please read the briefing 0123456789abcdef0123456789abcdef"
	empty, shown, sent := composerScreen(""), composerScreen(text), composerScreen("")
	in := &fakeInput{screens: []string{empty, empty, empty, empty, shown, sent}}
	if err := submit(context.Background(), in, text, time.Second); err != nil {
		t.Fatal(err)
	}
	enter := -1
	for i, e := range in.events {
		if e == "enter" {
			if enter >= 0 {
				t.Fatalf("a second Enter into a composer that let go: %v", in.events)
			}
			enter = i
		}
	}
	if enter < 0 {
		t.Fatalf("no Enter at all: %v", in.events)
	}
	if in.events[enter-1] != "look:"+shown {
		t.Fatalf("the Enter did not follow the look that showed the paste: %v", in.events)
	}
	for _, e := range in.events[:enter-1] {
		if e == "look:"+shown {
			t.Fatalf("the paste was shown earlier and Enter waited: %v", in.events)
		}
	}
}

// A screen that never shows the paste gets no Enter, and the answer is
// Unsubmitted — not Unsent, because the text went in.
func TestSubmitThatNeverSeesThePasteIsUnsubmitted(t *testing.T) {
	fastSubmit(t)
	in := &fakeInput{screens: []string{composerScreen("")}}
	err := submit(context.Background(), in, "a line nobody reads", 30*time.Millisecond)
	var unsubmitted Unsubmitted
	var unsent Unsent
	if !errors.As(err, &unsubmitted) || errors.As(err, &unsent) {
		t.Fatalf("answered %T %v, want Unsubmitted", err, err)
	}
	for _, e := range in.events {
		if e == "enter" {
			t.Fatalf("an Enter reached a screen that never showed the paste: %v", in.events)
		}
	}
}

// A paste refused before its first byte is Unsent, and nothing follows it.
func TestSubmitWhosePasteWasRefusedTypesNothingMore(t *testing.T) {
	fastSubmit(t)
	in := &fakeInput{screens: []string{composerScreen("")}, pasteErr: Unsent{Why: "can't find pane: %9"}}
	err := submit(context.Background(), in, "hello", time.Second)
	var unsent Unsent
	if !errors.As(err, &unsent) {
		t.Fatalf("answered %T %v, want Unsent", err, err)
	}
	for _, e := range in.events {
		if e == "enter" {
			t.Fatalf("an Enter after a refused paste: %v", in.events)
		}
	}
}

// A framed composer that still shows exactly what was confirmed after the
// Enter gets another; a shell whose line stays on screen as the command it
// ran does not — that Enter would go to the command.
func TestSubmitNudgesOnlyAFramedComposerThatKeptThePaste(t *testing.T) {
	fastSubmit(t)
	text := "please read the briefing 0123456789abcdef0123456789abcdef"
	kept := composerScreen(text)
	in := &fakeInput{screens: []string{composerScreen(""), kept, kept, composerScreen("")}}
	if err := submit(context.Background(), in, text, time.Second); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(in.events, "|"), "enter"); n != 2 {
		t.Fatalf("a composer that kept the paste once got %d Enter(s): %v", n, in.events)
	}

	command := "claude --permission-mode bypassPermissions"
	shell := &fakeInput{screens: []string{"❯ ", "❯ " + command}}
	if err := submit(context.Background(), shell, command, time.Second); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(shell.events, "|"), "enter"); n != 1 {
		t.Fatalf("a shell line got %d Enter(s): %v", n, shell.events)
	}
}

// subagentsScreen is testdata/claude-subagents.txt, a tmux capture of Claude
// Code with subagents running, its composer holding composer instead of the
// draft it was captured with. Under the composer's frame Claude Code draws the
// list of agents, whose highlighted row begins "❯ ⏺ main"; the project, path,
// agents' work and the draft are this test's own words. With no argument it is
// the capture as it was.
func subagentsScreen(composer ...string) string {
	b, err := os.ReadFile("testdata/claude-subagents.txt")
	if err != nil {
		panic(err)
	}
	lines := strings.Split(string(b), "\n")
	if composer == nil {
		return string(b)
	}
	open := slices.IndexFunc(lines, isFrame)
	shut := open + 1 + slices.IndexFunc(lines[open+1:], isFrame)
	return strings.Join(slices.Concat(lines[:open+1], composer, lines[shut:]), "\n")
}

// subagentsDraft is the draft in testdata/claude-subagents.txt, as it was sent.
const subagentsDraft = "請把登入頁的錯誤訊息改清楚一點，並且在密碼錯誤時告訴我還剩幾次可以再試請把登入頁的錯誤訊息改清楚一點，並且在密碼錯誤時告訴我還剩幾次可以再試\n\n" +
	"(Clawdline to-do 00000000-0000-4000-8000-000000000001. When it is done: clawdline todo done 00000000-0000-4000-8000-000000000001)"

// ruleCase is one screen pair the rule is asked about, in Go and in
// JavaScript alike.
type ruleCase struct {
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
	Text   string `json:"text"`
	Shows  bool   `json:"shows"`
	Holds  bool   `json:"holds"`
}

func ruleCases() []ruleCase {
	notice := `<clawdline-notice>{"body":"` + strings.Repeat("x", 900) +
		`","ack_path":"/v1/orchestrator/tasks/0000/completion/ack"}</clawdline-notice>`
	return []ruleCase{
		{Name: "claude shows a long paste as a placeholder", Before: composerScreen(""),
			After: composerScreen("[Pasted text #5]"), Text: notice, Shows: true, Holds: true},
		{Name: "codex shows a long paste as a placeholder",
			Before: "› \n\n  ⏎ send", After: "› [Pasted Content 1045 chars]\n\n  ⏎ send", Text: notice, Shows: true},
		{Name: "codex turns a pasted image path into an attachment",
			Before: "› \n\n  ⏎ send", After: "› [Image #1]\n\n  ⏎ send",
			Text: "/tmp/clawdline-20260923-155101-000-example.png", Shows: true},
		{Name: "a placeholder already there is not this paste", Before: composerScreen("[Pasted text #4]"),
			After: composerScreen("[Pasted text #4]"), Text: notice, Holds: true},
		{Name: "a short line shows itself", Before: composerScreen(""), After: composerScreen("y"), Text: "y",
			Shows: true, Holds: true},
		{Name: "a wrapped line still matches", Before: composerScreen(""),
			After: composerScreen("please read CHILD.md 0123456789abcdef\n  0123456789abcdef"),
			Text:  "please read CHILD.md 0123456789abcdef0123456789abcdef", Shows: true, Holds: true},
		{Name: "the same message above the composer is not this paste",
			Before: strings.Join([]string{"❯ the same line again 0123456789abcdef", rule, "❯ ", rule}, "\n"),
			After:  strings.Join([]string{"❯ the same line again 0123456789abcdef", rule, "❯ ", rule}, "\n"),
			Text:   "the same line again 0123456789abcdef"},
		// Claude Code's shell mode: a line pasted with a leading "!" puts the
		// composer in shell mode, whose caret is "!", and the footer under it
		// says so. The last "❯" on the screen is then a message above the
		// composer, and reading that as the input line is how a phone's
		// "! git merge …" was typed and never submitted.
		{Name: "claude's shell mode draws its caret as !", Before: composerScreen(""),
			After: shellModeScreen("cd ~/code/clawdline && git merge --ff-only agent-phase-route"),
			Text:  "! cd ~/code/clawdline && git merge --ff-only agent-phase-route", Shows: true, Holds: true},
		{Name: "shell mode's footer is not its input line", Before: shellModeScreen(""),
			After: shellModeScreen(""), Text: "for shell mode"},
		{Name: "a line starting with ! with no frame above it is not a composer",
			Before: "! history line\n" + rule, After: "! history line\n" + rule, Text: "history line"},
		{Name: "a shell echoes the command", Before: "user@mac ~ % ",
			After: "user@mac ~ % claude --add-dir /tmp/x", Text: "claude --add-dir /tmp/x", Shows: true},
		{Name: "a shell line is never nudged", Before: "❯ ", After: "❯ claude --add-dir /tmp/x",
			Text: "claude --add-dir /tmp/x", Shows: true},
		// Claude Code with subagents running draws their list under its
		// footer, and the list's highlighted row is "❯ ⏺ main": the lowest
		// caret on the screen, more than screenLines below the composer.
		// Reading it as the input line is how a phone's message sat typed in
		// the composer, three times, with no Enter on it.
		{Name: "claude's composer above its list of subagents", Before: subagentsScreen("❯\u00a0"),
			After: subagentsScreen(), Text: subagentsDraft, Shows: true, Holds: true},
		{Name: "the list of subagents under an empty composer is not its input line",
			Before: subagentsScreen("❯\u00a0"), After: subagentsScreen("❯\u00a0"), Text: "⏺ main"},
		{Name: "a chooser is not a composer",
			Before: "❯ No, exit\n  Yes, I trust this folder\nEnter to confirm",
			After:  "❯ No, exit\n  Yes, I trust this folder\nEnter to confirm", Text: "please read CHILD.md"},
	}
}

// The rule's own cases, in Go.
func TestTheInputRuleReadsTheScreensItWasWrittenFor(t *testing.T) {
	for _, c := range ruleCases() {
		if got := showsText(c.Before, c.After, c.Text); got != c.Shows {
			t.Errorf("%s: showsText = %v, want %v", c.Name, got, c.Shows)
		}
		if got := stillHolds(c.After, c.After); got != c.Holds {
			t.Errorf("%s: stillHolds = %v, want %v", c.Name, got, c.Holds)
		}
	}
}

// iTerm2's script reads the screen with inputRuleJS, tmux with the Go. The
// two must answer the same, or the two backends are not one behaviour.
func TestTheInputRuleIsTheSameInGoAndJavaScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed; the JavaScript rule is run in node")
	}
	cases, _ := json.Marshal(ruleCases())
	harness := inputRuleJS + `
const cases = JSON.parse(require("fs").readFileSync(0, "utf8"));
process.stdout.write(JSON.stringify(cases.map(c => ({
  shows: showsText(c.before, c.after, c.text), holds: stillHolds(c.after, c.after),
}))));
`
	path := filepath.Join(t.TempDir(), "rule.js")
	if err := os.WriteFile(path, []byte(harness), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, path)
	cmd.Stdin = strings.NewReader(string(cases))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the JavaScript rule threw: %v\n%s", err, out)
	}
	var answers []struct{ Shows, Holds bool }
	if err := json.Unmarshal(out, &answers); err != nil {
		t.Fatalf("unreadable answer %q: %v", out, err)
	}
	for i, c := range ruleCases() {
		if answers[i].Shows != showsText(c.Before, c.After, c.Text) || answers[i].Holds != stillHolds(c.After, c.After) {
			t.Errorf("%s: JavaScript answered %+v, Go shows=%v holds=%v", c.Name, answers[i],
				showsText(c.Before, c.After, c.Text), stillHolds(c.After, c.After))
		}
	}
}

// The iTerm2 script is given as many looks as the tmux send makes in the
// same window.
func TestLooksWithinCountsTheLooksAWindowHolds(t *testing.T) {
	if got := looksWithin(0); got != 1 {
		t.Fatalf("a window of nothing holds %d looks, want the first", got)
	}
	var spent time.Duration
	for i := 0; i < looksWithin(sendConfirm)-1; i++ {
		spent += submitPauses[min(i, len(submitPauses)-1)]
	}
	if spent > sendConfirm || spent+submitPauses[len(submitPauses)-1] <= sendConfirm {
		t.Fatalf("%d looks span %s of a %s window", looksWithin(sendConfirm), spent, sendConfirm)
	}
}

func TestAntigravityTextStopsWhenTheLiveReadLosesItsFence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	lost := errors.New("synthetic live authorization lost")
	reads, pastes, keys := 0, 0, 0
	read := func(context.Context) (string, error) {
		reads++
		if reads > 1 {
			return "", lost
		}
		frame := strings.Repeat("─", 60)
		return "Antigravity CLI 1.4.5\n" + frame + "\n> \n" + frame + "\n? for shortcuts                  Gemini 3.8 Flash · high", nil
	}
	err := SubmitAntigravityText(ctx, read, func(context.Context, string) error { pastes++; return nil }, func(context.Context, string) error { keys++; return nil }, "synthetic message", false, time.Second)
	if !errors.Is(err, lost) || reads != 2 || pastes != 1 || keys != 0 {
		t.Fatalf("lost fence was polled or submitted: err=%v reads=%d pastes=%d keys=%d", err, reads, pastes, keys)
	}
}

// withoutFaint keeps what a program drew and drops only what it drew faint.
// The first screen is the composer Claude Code 2.1.322 drew on this machine
// with a prompt suggestion in it (`capture-pane -e`, 2026-11-11).
func TestWithoutFaintDropsOnlyFaintText(t *testing.T) {
	for _, c := range []struct{ styled, want string }{
		{"\x1b[39m❯ \x1b[2m切了 Model 之後還是沒切過去\x1b[0m\n", "❯ \n"},
		{"❯ \x1b[2mghost\x1b[22mtyped\n", "❯ typed\n"},
		{"\x1b[38;2;2;2;2mred\x1b[0m kept", "red kept"},
		{"\x1b[38:2::2:2:2mcolon\x1b[m", "colon"},
		{"\x1b]8;;https://x\x1b\\link\x1b]8;;\x07 \x1b[2;1mfaint\nstill\x1b[0m next", "link \n next"},
		{"\x1b[1;2mfaint\x1b[0mplain", "plain"},
		// tmux -e writes a frame drawn in the line-drawing set as SO..SI;
		// a SI left at the start of the next line hid its caret.
		{"\x0eqqqq\x0f\n❯ typed\n", "qqqq\n❯ typed\n"},
	} {
		if got := withoutFaint(c.styled); got != c.want {
			t.Errorf("withoutFaint(%q) = %q, want %q", c.styled, got, c.want)
		}
	}
}

// Fault injection: the first Enter is lost while Claude Code redraws its
// composer, as it does when auto mode starts. The screen after the Enter is
// not the one that confirmed the paste — the same briefing drawn as a
// placeholder, then in full — but the briefing is still in the composer, so
// it is pressed again until the composer lets go (2026-11-24).
func TestSubmitPressesAgainWhenARedrawnComposerStillHoldsTheText(t *testing.T) {
	fastSubmit(t)
	text := "You are a Clawdline CHILD agent for task aaaaaaaa. TASK_SECRET=0123456789abcdef0123456789abcdef"
	shown, redrawn := composerScreen(text), composerScreen("[Pasted text #1]")
	in := &fakeInput{screens: []string{composerScreen(""), shown, redrawn, shown, composerScreen("")}}
	if err := submit(context.Background(), in, text, time.Second); err != nil {
		t.Fatalf("a briefing the composer let go of answered %v", err)
	}
	if n := strings.Count(strings.Join(in.events, "|"), "enter"); n != 3 {
		t.Fatalf("a redrawn composer still holding the text got %d Enter(s), want 3: %v", n, in.events)
	}
}

// Fault injection: every Enter is lost. The presses stop at their bound, and
// the send is not reported as submitted: it answers HeldAfterEnter, which is
// also Unsubmitted, so no caller types the words a second time.
func TestSubmitWhoseComposerNeverLetsGoIsHeldAfterEnter(t *testing.T) {
	fastSubmit(t)
	text := "You are a Clawdline CHILD agent for task aaaaaaaa. TASK_SECRET=0123456789abcdef0123456789abcdef"
	in := &fakeInput{screens: []string{composerScreen(""), composerScreen(text)}}
	err := submit(context.Background(), in, text, time.Second)
	var held HeldAfterEnter
	var unsubmitted Unsubmitted
	if !errors.As(err, &held) || !errors.As(err, &unsubmitted) {
		t.Fatalf("a composer that kept the text through every Enter answered %T %v, want HeldAfterEnter", err, err)
	}
	if want := 1 + len(nudgePauses); held.Enters != want || strings.Count(strings.Join(in.events, "|"), "enter") != want {
		t.Fatalf("pressed %d Enter(s) (reported %d), want the bound %d: %v",
			strings.Count(strings.Join(in.events, "|"), "enter"), held.Enters, want, in.events)
	}
}

// A screen that is not a composer holding the text is never pressed again:
// a chooser that came up, or a composer holding other words.
func TestSubmitDoesNotPressAScreenThatNoLongerHoldsTheText(t *testing.T) {
	fastSubmit(t)
	text := "You are a Clawdline CHILD agent for task aaaaaaaa. TASK_SECRET=0123456789abcdef0123456789abcdef"
	for name, after := range map[string]string{
		"a chooser":         "❯ No, exit\n  Yes, I trust this folder\nEnter to confirm",
		"other words":       composerScreen("something the person is typing"),
		"an unframed caret": "❯ " + text,
	} {
		in := &fakeInput{screens: []string{composerScreen(""), composerScreen(text), after}}
		if err := submit(context.Background(), in, text, time.Second); err != nil {
			t.Errorf("%s: answered %v", name, err)
		}
		if n := strings.Count(strings.Join(in.events, "|"), "enter"); n != 1 {
			t.Errorf("%s: got %d Enter(s), want only the first: %v", name, n, in.events)
		}
	}
}

// When the composer clears promptly after Enter, submit returns on the early
// check instead of sleeping the full 250 ms nudge window.
func TestSubmitReturnsEarlyOnceComposerClears(t *testing.T) {
	text := "hello world prompt"
	in := &fakeInput{screens: []string{composerScreen(""), composerScreen(text), composerScreen("")}}
	start := time.Now()
	if err := submit(context.Background(), in, text, time.Second); err != nil {
		t.Fatalf("submit failed: %v", err)
	}
	if took := time.Since(start); took >= 180*time.Millisecond {
		t.Fatalf("submit waited %v after composer cleared, want < 180ms", took)
	}
	if n := strings.Count(strings.Join(in.events, "|"), "enter"); n != 1 {
		t.Fatalf("got %d Enter(s), want 1: %v", n, in.events)
	}
}

// Even with early-clear checks, a composer still holding the text waits the
// full first nudge pause before a second Enter is pressed.
func TestSubmitWaitsFullNudgePauseBeforeSecondEnter(t *testing.T) {
	text := "hello world prompt"
	// 1 before + 1 confirmed + 3 checks inside first 250ms pause + 1 cleared after 2nd Enter.
	in := &fakeInput{screens: []string{
		composerScreen(""),
		composerScreen(text),
		composerScreen(text),
		composerScreen(text),
		composerScreen(text),
		composerScreen(""),
	}}
	start := time.Now()
	if err := submit(context.Background(), in, text, time.Second); err != nil {
		t.Fatalf("submit failed: %v", err)
	}
	if took := time.Since(start); took < nudgePauses[0] {
		t.Fatalf("second Enter fired too early at %v, want >= %v", took, nudgePauses[0])
	}
	if n := strings.Count(strings.Join(in.events, "|"), "enter"); n != 2 {
		t.Fatalf("got %d Enter(s), want 2: %v", n, in.events)
	}
}
