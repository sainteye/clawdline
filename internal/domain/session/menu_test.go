package session

import (
	"os"
	"strings"
	"testing"
)

// The screens under testdata/ were captured with `tmux capture-pane -p -J` from
// a disposable Claude Code v2.1.274 session on 2026-09-17, while the Swift app
// (7717) was reading the same pane. Where a test states a whole menu, it is the
// menu that app published for that screen.
//
// `menu-ask-live`, `menu-composer-list` and `menu-echo-list` were captured the
// same way from Claude Code v2.1.278 on 2026-09-20, and `menu-codex-*` from
// codex-cli 0.155.1 the same day. Their words are this test's own; nothing here
// is anybody's message.

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func labels(m Menu) string {
	var out []string
	for _, o := range m.Options {
		out = append(out, o.Label)
	}
	return strings.Join(out, "|")
}

// AskUserQuestion draws its selected row flush left, which is also where the
// composer's caret is: only a registry saying "waiting" makes it a selection.
func TestAskUserQuestionNeedsTheGate(t *testing.T) {
	screen := fixture(t, "menu-ask-single.txt")
	if _, ok := ReadMenu(screen, AssistantClaude, false); ok {
		t.Fatal("a flush-left caret was read as a menu with the gate shut")
	}
	m, ok := ReadMenu(screen, AssistantClaude, true)
	if !ok {
		t.Fatal("no menu behind an open gate")
	}
	if got := labels(m); got != "Tea|Water|Coffee|Type something.|Chat about this" {
		t.Fatalf("labels %q", got)
	}
	if m.Question != "下午想喝什麼？" || m.Selected == nil || *m.Selected != 1 || !m.Numbered || m.Submit != nil {
		t.Fatalf("menu %+v", m)
	}
	if m.Options[1].Detail != "清爽解渴，清淨無味" || m.Options[3].Detail != "" {
		t.Fatalf("details %q %q", m.Options[1].Detail, m.Options[3].Detail)
	}
	if len(m.Steps) != 2 || m.Steps[0] != (MenuStep{Label: "飲料"}) || m.Steps[1] != (MenuStep{Label: "點心"}) {
		t.Fatalf("steps %+v", m.Steps)
	}
	// The Swift app's revision for this screen, as it published it in `line`.
	want := "下午想喝什麼？\x1e\x1e1\x1fTea\x1f1\x1e2\x1fWater\x1f0\x1e3\x1fCoffee\x1f0\x1e4\x1fType something.\x1f0\x1e5\x1fChat about this\x1f0\x1e飲料\x1f0\x1f\x1e點心\x1f0\x1f"
	if got := MenuRevision(m); got != want {
		t.Fatalf("revision %q", got)
	}
}

// A multi-select's rows tick, its descriptions sit left of the labels, and the
// line under them is the button — not the last row's description.
func TestMultiSelectReadsBoxesAndItsButton(t *testing.T) {
	m, ok := ReadMenu(fixture(t, "menu-ask-multi.txt"), AssistantClaude, true)
	if !ok {
		t.Fatal("no menu")
	}
	if got := labels(m); got != "Cookie|Cake|Fruit|Type something|Chat about this" {
		t.Fatalf("labels %q", got)
	}
	for i, o := range m.Options[:4] {
		if o.Checked == nil || *o.Checked {
			t.Fatalf("row %d checked %v", i, o.Checked)
		}
	}
	if m.Options[4].Checked != nil {
		t.Fatal("a row without a box reads as ticked or unticked")
	}
	if m.Options[3].Detail != "" || m.Options[0].Detail != "脆餅乾，香酥可口" {
		t.Fatalf("details %q %q", m.Options[0].Detail, m.Options[3].Detail)
	}
	if m.Submit == nil || m.Submit.Label != "Submit" || m.Submit.Selected {
		t.Fatalf("submit %+v", m.Submit)
	}
	if len(m.Steps) != 2 || !m.Steps[0].Answered || m.Steps[1].Answered {
		t.Fatalf("steps %+v", m.Steps)
	}
}

// The review screen names what was chosen, and the tab bar pairs it by position.
func TestReviewScreenPairsAnswersWithSteps(t *testing.T) {
	m, ok := ReadMenu(fixture(t, "menu-ask-review.txt"), AssistantClaude, true)
	if !ok {
		t.Fatal("no menu")
	}
	if got := labels(m); got != "Submit answers|Cancel" {
		t.Fatalf("labels %q", got)
	}
	want := []MenuStep{{Label: "飲料", Answered: true, Answer: "Water"}, {Label: "點心", Answered: true, Answer: "Cake, Fruit"}}
	if len(m.Steps) != 2 || m.Steps[0] != want[0] || m.Steps[1] != want[1] {
		t.Fatalf("steps %+v", m.Steps)
	}
}

// The trust dialog prints no numbers. It is read only behind the gate and
// numbered by position, because its digits do not select.
func TestUnnumberedPickerIsGatedAndCountedByPosition(t *testing.T) {
	screen := fixture(t, "menu-trust.txt")
	if _, ok := ReadMenu(screen, AssistantClaude, false); ok {
		t.Fatal("an unnumbered picker was read with the gate shut")
	}
	m, ok := ReadMenu(screen, AssistantClaude, true)
	if !ok {
		t.Fatal("no menu")
	}
	if m.Numbered || labels(m) != "No, exit|Yes, I trust this folder" || m.Selected == nil || *m.Selected != 1 {
		t.Fatalf("menu %+v", m)
	}
}

// Once answered, the transcript's own bullets and the empty composer are not a
// question, gate or no gate.
func TestAnsweredScreenIsNotAMenu(t *testing.T) {
	if m, ok := ReadMenu(fixture(t, "menu-answered.txt"), AssistantClaude, true); ok {
		t.Fatalf("read %+v", m)
	}
}

// A message that starts with a numbered list echoes as `❯ 1. …`: unframed, it
// is text even behind the gate.
func TestEchoedNumberedListIsNotAMenu(t *testing.T) {
	screen := "⏺ done\n\n❯ 1. first thing\n  2. second thing\n"
	if m, ok := ReadMenu(screen, AssistantClaude, true); ok {
		t.Fatalf("read %+v", m)
	}
}

// A digit that answered a question of a set puts the next one up; a Return
// then would land on a question nobody read.
func TestConfirmRefusesAReturnOnceThePickerMovedOn(t *testing.T) {
	single, _ := ReadMenu(fixture(t, "menu-ask-single.txt"), AssistantClaude, true)
	multi, _ := ReadMenu(fixture(t, "menu-ask-multi.txt"), AssistantClaude, true)
	if got := Confirm(2, &single, multi); got != ConfirmMovedOn {
		t.Fatalf("moved on read as %s", got)
	}
	if got := Confirm(1, &single, single); got != ConfirmSend {
		t.Fatalf("landed read as %s", got)
	}
	if got := Confirm(2, &single, single); got != ConfirmNotYet {
		t.Fatalf("not landed read as %s", got)
	}
	if got := Confirm(1, nil, single); got != ConfirmMovedOn {
		t.Fatalf("a set with nothing read before is %s", got)
	}
	for _, tc := range []struct {
		here, want int
		key        string
		steps      int
	}{{3, 1, "\x1b[A", 2}, {1, 3, "\x1b[B", 2}, {2, 2, "\x1b[B", 0}} {
		if k, n := Walk(tc.here, tc.want); k != tc.key || n != tc.steps {
			t.Fatalf("walk %q %d", k, n)
		}
	}
}

// Words the pane clipped come from the call, but only for the question whose
// rows the screen proves it is showing.
func TestRefillOnlyTheQuestionOnScreen(t *testing.T) {
	m, _ := ReadMenu(fixture(t, "menu-ask-multi.txt"), AssistantClaude, true)
	m.Options[1].Label = "Ca…"
	asked := []AskedQuestion{
		{Text: "下午想喝什麼？", Options: []AskedOption{{Label: "Tea"}, {Label: "Water"}, {Label: "Coffee"}}},
		{Text: "要配哪些點心？", Options: []AskedOption{{Label: "Cookie", Note: "a"}, {Label: "Cake", Note: "b"}, {Label: "Fruit", Note: "c"}}},
	}
	got := RefillMenu(m, asked)
	if labels(got) != "Cookie|Cake|Fruit|Type something|Chat about this" || got.Options[1].Detail != "b" || got.Options[4].Detail != "" {
		t.Fatalf("refilled %+v", got.Options)
	}
	if m.Options[1].Label != "Ca…" {
		t.Fatal("refill wrote through to the menu it was given")
	}
	// Two questions with the same rows and no question on screen: nothing.
	twins := []AskedQuestion{asked[1], {Text: "再選一次？", Options: asked[1].Options}}
	m.Question = ""
	if got := RefillMenu(m, twins); got.Options[1].Label != "Ca…" {
		t.Fatal("an ambiguous screen was refilled")
	}
}

// **A message that began with a number is not a question.** Somebody reported
// two things, one to a line, and the console drew them as two buttons: the
// transcript echoes such a message as `\u276f 1. \u2026` with `2. \u2026` under it, which is
// the shape AskUserQuestion draws, and the frame the reading asks for was the
// one a markdown table printed a moment earlier. Below the rows is a turn still
// being written and the composer, and above them the previous turn's own line,
// which the card then showed as the question.
func TestAMessageThatBeganWithANumberIsNotAMenu(t *testing.T) {
	screen := fixture(t, "menu-echo-list.txt")
	for _, gate := range []bool{false, true} {
		if m, ok := ReadMenu(screen, AssistantClaude, gate); ok {
			t.Fatalf("gate %v read somebody's message as %+v", gate, m.Options)
		}
	}
}

// The composer holds whatever is typed into it, between two rules of its own.
// The capture is rejected twice over: Claude Code writes a no-break space after
// the caret it takes typing at, where every picker writes an ordinary one — and
// with that written as an ordinary space, which is all that stands between this
// screen and a menu, the frame closing straight onto the rows still is not a
// question being asked.
func TestTheComposerIsNotAMenu(t *testing.T) {
	screen := fixture(t, "menu-composer-list.txt")
	if m, ok := ReadMenu(screen, AssistantClaude, true); ok {
		t.Fatalf("the composer read as %+v", m.Options)
	}
	if m, ok := ReadMenu(strings.ReplaceAll(screen, "\u00a0", " "), AssistantClaude, true); ok {
		t.Fatalf("the composer read as %+v once its caret took an ordinary space", m.Options)
	}
}

// The control: a picker really on screen, captured from the version that drew
// the message above, is still read whole.
func TestALivePickerIsStillRead(t *testing.T) {
	m, ok := ReadMenu(fixture(t, "menu-ask-live.txt"), AssistantClaude, true)
	if !ok {
		t.Fatal("no menu on a screen with a picker on it")
	}
	if got := labels(m); got != "Tea|Water|Coffee|Type something.|Chat about this" {
		t.Fatalf("labels %q", got)
	}
	if m.Question != "What would you like this afternoon?" || m.Selected == nil || *m.Selected != 1 {
		t.Fatalf("menu %+v", m)
	}
	if m.Options[1].Detail != "Pure hydration, refreshing and essential." {
		t.Fatalf("detail %q", m.Options[1].Detail)
	}
	// One question of one is not a set, so the picker's `\u2610 Drink` bar names
	// no steps (stepsInLine).
	if len(m.Steps) != 0 {
		t.Fatalf("steps %+v", m.Steps)
	}
}

// Codex has no gate in front of this reading at all, so its composer was the
// cheaper accident: type a numbered list into it and the row went to a phone
// with buttons under it. What Codex draws over a picker's rows is the question
// it is asking; over the composer, two blank rows and the transcript.
func TestCodexComposerIsNotAMenu(t *testing.T) {
	screen := fixture(t, "menu-codex-composer.txt")
	for _, gate := range []bool{false, true} {
		if m, ok := ReadMenu(screen, AssistantCodex, gate); ok {
			t.Fatalf("gate %v read the Codex composer as %+v", gate, m.Options)
		}
	}
}

// The control on that side: Codex's own picker, captured from the same build.
func TestCodexPickerIsStillRead(t *testing.T) {
	m, ok := ReadMenu(fixture(t, "menu-codex-trust.txt"), AssistantCodex, false)
	if !ok {
		t.Fatal("no menu on a screen with a Codex picker on it")
	}
	if got := labels(m); got != "Yes, continue|No, quit" {
		t.Fatalf("labels %q", got)
	}
	if m.Selected == nil || *m.Selected != 1 || !m.Numbered {
		t.Fatalf("menu %+v", m)
	}
}

// Codex's command approval includes the environment and the full command
// between its question and choices. The current layout leaves two blank rows
// before those choices, so the ordinary proximity proof cannot identify the
// dialog. Its final key line is the proof that these numbered rows are the
// still-open approval picker, rather than a numbered draft in the composer.
func TestCodexCommandApprovalWithACommandBodyIsStillRead(t *testing.T) {
	m, ok := ReadMenu(fixture(t, "menu-codex-command-approval.txt"), AssistantCodex, false)
	if !ok {
		t.Fatal("no menu on a Codex command approval with a command body")
	}
	if got := labels(m); got != "Yes, proceed (y)|No, and tell Codex what to do differently (esc)" {
		t.Fatalf("labels %q", got)
	}
	if m.Selected == nil || *m.Selected != 1 || !m.Numbered {
		t.Fatalf("menu %+v", m)
	}
}

func TestCodexModelPickerNamesItsQuestion(t *testing.T) {
	screen := "  Select Model and Effort\n\n\n  1. GPT-6.1-Sol (default)\n› 2. GPT-6-Sol (current)\n  3. GPT-6-Luna\n\n  enter select · esc back\n"
	m, ok := ReadMenu(screen, AssistantCodex, false)
	if !ok || m.Question != "Select Model and Effort" || len(m.Options) != 3 {
		t.Fatalf("model picker = %+v, found %v", m, ok)
	}
}

func TestCodexReasoningPickerAfterModelSelection(t *testing.T) {
	screen := "  Model changed to gpt-6.1-sol low\n\n\n  Select Reasoning Level for GPT-6.1-Sol\n\n\n› 1. Low (default) (current)    Fast responses with lighter reasoning\n  2. Medium    Balances speed and reasoning depth for everyday tasks\n  3. High    Greater reasoning depth for complex problems\n  4. Extra high    Extra high reasoning depth for complex problems\n  5. More reasoning…    Max and Ultra consume usage limits faster\n\n  enter default · s session · esc back\n"
	m, ok := ReadMenu(screen, AssistantCodex, false)
	if !ok || m.Question != "Select Reasoning Level for GPT-6.1-Sol" || len(m.Options) != 5 {
		t.Fatalf("reasoning picker = %+v, found %v", m, ok)
	}
	if m.Selected == nil || *m.Selected != 1 || m.Options[4].Number != 5 || !m.Numbered {
		t.Fatalf("reasoning choices = %+v", m)
	}
}

// Codex's update picker on an 80-column pane wraps its first row, the one
// that spells out the install command, onto a second line indented under the
// label (2026-09-28, codex-cli 0.154.0). The wrapped line is part of that row,
// not the end of the rows: read as the end, the picker had one option, was not
// a picker, and the session read as not yet started while everything sent to
// it went into the picker.
func TestACodexPickerWithAWrappedRowIsStillRead(t *testing.T) {
	m, ok := ReadMenu(fixture(t, "menu-codex-update.txt"), AssistantCodex, false)
	if !ok {
		t.Fatal("no menu on a screen with Codex's update picker on it")
	}
	// The "|" that ended the first line goes with the right-hand wall a
	// label is trimmed of (trimTrailingWall).
	want := "Update now (runs `sh -c 'curl -fsSL https://chatgpt.com/codex/install.sh " +
		"CODEX_NON_INTERACTIVE=1 sh'`)|Skip|Skip until next version"
	if got := labels(m); got != want {
		t.Fatalf("labels %q", got)
	}
	if m.Selected == nil || *m.Selected != 1 || !m.Numbered {
		t.Fatalf("menu %+v", m)
	}
}

// A picker taller than its pane is drawn with its top cut off: on an 80×24
// tmux pane — what a session started on a Linux machine with nobody attached
// gets — the tab bar and the rule above the question are gone, and the screen
// starts in the middle of the question. The frame this file asks for before it
// trusts a flush-left caret is not there to be found, and on 2026-09-26 a
// session sat on such a picker with a phone saying the menu could not be read
// and no way to answer it (`menu-ask-clipped`, drawn in the shape of that
// screen, in this test's own words).
//
// The picker's own key line stands in for the frame: "Enter to select … Esc to
// cancel" is drawn by the picker and by nothing else, as the last line of the
// screen.
func TestAPickerWithItsTopCutOffIsStillRead(t *testing.T) {
	screen := fixture(t, "menu-ask-clipped.txt")
	m, ok := ReadMenu(screen, AssistantClaude, true)
	if !ok {
		t.Fatal("no menu on a screen whose picker lost its frame off the top")
	}
	if got := labels(m); got != "Tea and biscuits (Recommended)|Coffee only|Fruit|Type something.|Chat about this" {
		t.Fatalf("labels %q", got)
	}
	if m.Selected == nil || *m.Selected != 1 || !m.Numbered || m.Submit != nil {
		t.Fatalf("menu %+v", m)
	}
	if !strings.HasPrefix(m.Options[1].Detail, "A cafetière for six.") {
		t.Fatalf("detail %q", m.Options[1].Detail)
	}
}

// A picker that lost its frame off the top still has its question on screen,
// and the question is what the phone shows above the rows. On 2026-10-18 an
// 80×24 pane drew a two-line multi-select question under one blank row with
// its tab bar gone; the rows were read but the question was not, because
// nothing above it closed it off, and the phone asked "which?" with no "what".
// The transcript could not stand in: Claude Code 2.1.302 had not written the
// call to disk while it waited. The screen's top edge closes the question when
// the key line has already stood in for the frame; a question whose first
// line is the top of the screen may have lost words above it, and says so.
func TestACutOffPickerKeepsItsQuestion(t *testing.T) {
	m, ok := ReadMenu(fixture(t, "menu-ask-clipped-multi.txt"), AssistantClaude, true)
	if !ok {
		t.Fatal("no menu on a cut-off multi-select")
	}
	want := "Which rooms should be booked for Friday? (Pick any; only the hall is booked now, and it was full both times it was tried)"
	if m.Question != want {
		t.Fatalf("question %q", m.Question)
	}
	if m.Options[0].Checked == nil || m.Submit == nil {
		t.Fatalf("menu %+v", m)
	}
	m, ok = ReadMenu(fixture(t, "menu-ask-clipped.txt"), AssistantClaude, true)
	if !ok || !strings.HasPrefix(m.Question, "… The afternoon order goes out at three") || !strings.HasSuffix(m.Question, "meeting room?") {
		t.Fatalf("question %q", m.Question)
	}
}

// What the key line is standing in for is still required: the gate, the key
// line itself, and nothing of the session's own between the top of the screen
// and the rows.
func TestACutOffPickerNeedsItsKeyLineAndTheGate(t *testing.T) {
	screen := fixture(t, "menu-ask-clipped.txt")
	if _, ok := ReadMenu(screen, AssistantClaude, false); ok {
		t.Fatal("a cut-off picker was read with the gate shut")
	}
	footer := "Enter to select · ↑/↓ to navigate · Esc to cancel"
	if !strings.Contains(screen, footer) {
		t.Fatal("fixture lost its key line")
	}
	if m, ok := ReadMenu(strings.Replace(screen, footer, "", 1), AssistantClaude, true); ok {
		t.Fatalf("rows with no key line under them read as %+v", m.Options)
	}
	// A turn of the session's above the rows: this is scrollback of a list it
	// printed, and the key line belongs to something else.
	marked := strings.Replace(screen, "│ room?", "⏺ room?", 1)
	if m, ok := ReadMenu(marked, AssistantClaude, true); ok {
		t.Fatalf("rows under a turn marker read as %+v", m.Options)
	}
}

// Claude Code's /model picker (v2.1.287) draws an effort control under its
// rows, "◐ Medium effort (default) ←/→ to adjust", and the half-moon at its
// front is a glyph the spinner on a turn still being written also starts
// with. Read as a turn, it made the rows above it scrollback: the picker was
// never offered, so a phone had nothing to choose a model with.
// `menu-model-picker` is a 120×50 pane, `menu-model-picker-small` an 80×24.
func TestTheModelPickerIsRead(t *testing.T) {
	m, ok := ReadMenu(fixture(t, "menu-model-picker.txt"), AssistantClaude, false)
	if !ok {
		t.Fatal("no menu on /model's picker")
	}
	want := "Default (recommended)|Opus 5.5 ✔|Fable 5.1|Sonnet 5.5|Haiku 4.5|Sonnet 5|Opus 5|Fable 5|Opus 4.8|Opus 4.7"
	if got := labels(m); got != want {
		t.Fatalf("labels %q", got)
	}
	if m.Selected == nil || *m.Selected != 2 || !m.Numbered || m.Submit != nil {
		t.Fatalf("menu %+v", m)
	}
	// The second column is each row's description, and the list's overflow
	// note is nobody's.
	if got := m.Options[0].Detail; got != "Opus 5.5 · Best for everyday, complex tasks" {
		t.Fatalf("detail %q", got)
	}
	if got := m.Options[9].Detail; got != "Best for everyday, complex tasks" {
		t.Fatalf("last row's detail %q", got)
	}
	if m.Options[9].Answerable() {
		t.Fatal("row 10 offered, but a keystroke carries one digit")
	}
	if !strings.HasPrefix(m.Question, "Select model") {
		t.Fatalf("question %q", m.Question)
	}

	small, ok := ReadMenu(fixture(t, "menu-model-picker-small.txt"), AssistantClaude, false)
	if !ok {
		t.Fatal("no menu on /model's picker in an 80×24 pane")
	}
	if got := labels(small); got != "Default (recommended)|Opus 5.5 ✔|Fable 5.1" {
		t.Fatalf("small labels %q", got)
	}
	if got := small.Options[1].Detail; got != "For complex work and everyday tasks" {
		t.Fatalf("small detail %q", got)
	}
}

// The control is exempt for being a control, not for its glyph: the same
// half-moon heading a line of the session's own under the rows still makes
// them scrollback.
func TestASpinnerUnderTheModelRowsIsStillATurn(t *testing.T) {
	screen := fixture(t, "menu-model-picker.txt")
	control := "◐ Medium effort (default) ←/→ to adjust"
	if !strings.Contains(screen, control) {
		t.Fatal("fixture lost its effort control")
	}
	turn := strings.Replace(screen, control, "◐ Thinking… (3s · esc to interrupt)", 1)
	if m, ok := ReadMenu(turn, AssistantClaude, false); ok {
		t.Fatalf("rows over a spinner read as %+v", m.Options)
	}
}

func TestAddingDirectoryPickerHasOnlyItsTwoChoices(t *testing.T) {
	m, ok := ReadMenu(fixture(t, "menu-add-directory.txt"), AssistantClaude, true)
	if !ok || labels(m) != "No, exit|Yes, add it" {
		t.Fatalf("menu: %v %+v", ok, m)
	}
}

// AskUserQuestion wraps long quoted prose onto lines prefixed with "│ ". When
// that prose mentions a disclosure chevron such as ›, a line wrap can place ›
// right after "│ " — either attached to punctuation (`│ ›"`) or followed by a
// space (`│ › opens ...`). Neither is a prompt or menu caret; treating it as
// one caused askedAbove to reject the whole menu and questionAbove to clip it.
func TestQuotedQuestionWithCaretGlyphIsStillRead(t *testing.T) {
	punctuationAfterCaret := strings.Join([]string{
		"────────────────────────────────────────────────────────────────────────────────",
		" ☐ Handling",
		"",
		"│ The screen shows \"Sending 0:39 ›\" and \"Steps 1",
		"│ ›\" right next to each other. Clicking ›",
		"│ expands the current turn. How should we change it?",
		"",
		"❯ 1. Attach to the card (Recommended)",
		"     Place previous steps inside the card they produced.",
		"  2. Hide while running",
		"     Only show previous steps after the active turn finishes.",
		"  3. Type something.",
		"────────────────────────────────────────────────────────────────────────────────",
		"  4. Chat about this",
		"",
		"Enter to select · ↑/↓ to navigate · Esc to cancel",
	}, "\n")
	if _, ok := ReadMenu(punctuationAfterCaret, AssistantClaude, false); ok {
		t.Fatal("flush-left picker read with gate shut")
	}
	m, ok := ReadMenu(punctuationAfterCaret, AssistantClaude, true)
	if !ok {
		t.Fatal("picker with quoted ›\" line was not read")
	}
	if got := labels(m); got != "Attach to the card (Recommended)|Hide while running|Type something.|Chat about this" {
		t.Fatalf("labels %q", got)
	}
	if m.Selected == nil || *m.Selected != 1 || !m.Numbered {
		t.Fatalf("menu %+v", m)
	}
	if !strings.Contains(m.Question, "Sending 0:39 ›") || !strings.Contains(m.Question, "›\" right next to each other") || !strings.HasSuffix(m.Question, "How should we change it?") {
		t.Fatalf("question clipped or missing: %q", m.Question)
	}

	spaceAfterCaret := strings.Join([]string{
		"────────────────────────────────────────────────────────────────────────────────",
		" ☐ Handling",
		"",
		"│ Clicking the disclosure button",
		"│ › expands the current turn, while",
		"│ ❯ marks the active row. Keep both?",
		"",
		"❯ 1. Keep both",
		"  2. Hide one",
		"  3. Type something.",
		"────────────────────────────────────────────────────────────────────────────────",
		"  4. Chat about this",
		"",
		"Enter to select · ↑/↓ to navigate · Esc to cancel",
	}, "\n")
	ms, ok := ReadMenu(spaceAfterCaret, AssistantClaude, true)
	if !ok {
		t.Fatal("picker with quoted `│ › ` line was not read")
	}
	if !strings.Contains(ms.Question, "Clicking the disclosure button") || !strings.Contains(ms.Question, "› expands the current turn") || !strings.Contains(ms.Question, "❯ marks the active row") {
		t.Fatalf("quoted question clipped at caret glyph: %q", ms.Question)
	}

	// Unquoted prose whose line wraps onto a glyph followed immediately by
	// punctuation is also not a caret, whereas an unquoted user prompt line
	// (`❯ previous message`) still closes/blocks the question.
	unquotedPunctuation := strings.Join([]string{
		"────────────────────────────────────────────────────────────────────────────────",
		" ☐ Handling",
		"",
		"The label ends with \"Steps",
		"›\" on the next line. Keep it?",
		"",
		"❯ 1. Keep",
		"  2. Remove",
		"",
		"Enter to select · ↑/↓ to navigate · Esc to cancel",
	}, "\n")
	mu, ok := ReadMenu(unquotedPunctuation, AssistantClaude, true)
	if !ok || !strings.Contains(mu.Question, "The label ends with") {
		t.Fatalf("unquoted prose with ›\" failed: ok=%v question=%q", ok, mu.Question)
	}

	unquotedPromptAbove := strings.Join([]string{
		"────────────────────────────────────────────────────────────────────────────────",
		"❯ previous user message",
		"❯ 1. first",
		"  2. second",
	}, "\n")
	if got, ok := ReadMenu(unquotedPromptAbove, AssistantClaude, true); ok {
		t.Fatalf("unquoted user caret above flush-left list still read as menu: %+v", got)
	}
	if !hasCaret("│ ❯ 1. Yes │") {
		t.Fatal("boxed dialog caret row was not recognized by hasCaret")
	}
}
