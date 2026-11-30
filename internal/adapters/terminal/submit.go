package terminal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/sainteye/clawdline/internal/domain/session"
)

var ErrAntigravityMenuChanged = errors.New("antigravity_menu_changed")
var ErrAntigravityMenuUnavailable = errors.New("antigravity_menu_unavailable")

var ErrAntigravityInputUnavailable = errors.New("antigravity_input_unavailable")

// SendConfirmationWindow is the existing, registered paste-observation budget.
func SendConfirmationWindow() time.Duration { return sendConfirm }

// SubmitAntigravityText shares paste observation and the caller's send lane,
// while requiring the native current surface before paste and before Enter.
// It presses Enter at most once: subsequent delivery is reconciled by the
// caller's existing uncertain-send receipt, never by another automatic Enter.
// fullyIdle is eligible only from P2's verified, fresh, nonfailed Stop.
func SubmitAntigravityText(ctx context.Context, read func(context.Context) (string, error), paste func(context.Context, string) error, key func(context.Context, string) error, text string, fullyIdle bool, window time.Duration) error {
	if _, bounded := ctx.Deadline(); !bounded || read == nil || paste == nil || key == nil || window <= 0 {
		return ErrAntigravityInputUnavailable
	}
	before, err := read(ctx)
	if err != nil {
		return err
	}
	if !session.AntigravitySendReady(before, text, fullyIdle) {
		return ErrAntigravityInputUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := paste(ctx, text); err != nil {
		return err
	}
	// A lost live fence is not a screen that may become ready on a later
	// poll. Stop observation immediately and retain the original typed error.
	observe, stop := context.WithCancel(ctx)
	defer stop()
	var readErr error
	in := antigravityInput{read: func(c context.Context) (string, error) {
		screen, err := read(c)
		if err != nil {
			readErr = err
			stop()
		}
		return screen, err
	}}
	confirmed, err := awaitShown(observe, in, before, text, window)
	if readErr != nil {
		return readErr
	}
	if err != nil {
		return err
	}
	current, err := read(ctx)
	if err != nil {
		return Unsubmitted{Why: "the pasted Antigravity input could not be reread; Enter was not pressed"}
	}
	was, now := session.ReadAntigravityScreen(confirmed, false), session.ReadAntigravityScreen(current, false)
	if was.Kind != session.AntigravityDraft || now.Kind != session.AntigravityDraft || was.Draft != now.Draft ||
		!HoldsTyped(current, text) {
		return Unsubmitted{Why: "the Antigravity composer changed after paste; Enter was not pressed"}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return key(ctx, "Enter")
}

type antigravityInput struct {
	read func(context.Context) (string, error)
}

func (a antigravityInput) paste(context.Context, string) error { return ErrAntigravityInputUnavailable }
func (a antigravityInput) enter(context.Context) error         { return ErrAntigravityInputUnavailable }
func (a antigravityInput) screen(ctx context.Context) (string, bool) {
	s, err := a.read(ctx)
	if err != nil {
		return "", false
	}
	return s, session.ReadAntigravityScreen(s, false).Kind == session.AntigravityDraft
}

// SubmitAntigravityMenu runs inside the existing per-terminal send lane. The
// callbacks must fence the exact process birth/conversation before every read
// and key and honor ctx. No text/digit is pasted into the native arrow picker.
// A key error may mean written bytes; callers retain their uncertain receipt
// and must not automatically replay this operation.
func SubmitAntigravityMenu(ctx context.Context, read func(context.Context) (string, error), key func(context.Context, string) error, revision string, option int) error {
	if _, bounded := ctx.Deadline(); !bounded || read == nil || key == nil {
		return ErrAntigravityMenuUnavailable
	}
	screen, err := read(ctx)
	if err != nil {
		return err
	}
	facts := session.ReadAntigravityScreen(screen, false)
	if facts.Kind != session.AntigravityMenu || revision == "" || facts.Revision != revision || option < 1 || option > len(facts.Menu.Options) {
		return ErrAntigravityMenuChanged
	}
	original := facts.Menu
	selected := *facts.Menu.Selected
	for selected != option {
		direction, next := "Down", selected+1
		if option < selected {
			direction, next = "Up", selected-1
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := key(ctx, direction); err != nil {
			return err
		}
		screen, err = read(ctx)
		if err != nil {
			return err
		}
		facts = session.ReadAntigravityScreen(screen, false)
		if facts.Kind != session.AntigravityMenu || !sameAntigravityChoices(original, facts.Menu) || *facts.Menu.Selected != next {
			return ErrAntigravityMenuChanged
		}
		selected = next
	}
	// Reread even when the offered selection was already on the desired row.
	screen, err = read(ctx)
	if err != nil {
		return err
	}
	current := session.ReadAntigravityScreen(screen, false)
	if current.Kind != session.AntigravityMenu || current.Revision != facts.Revision {
		return ErrAntigravityMenuChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return key(ctx, "Enter")
}

func sameAntigravityChoices(a, b session.Menu) bool {
	if a.Question != b.Question || len(a.Options) != len(b.Options) {
		return false
	}
	for i := range a.Options {
		if a.Options[i].Number != b.Options[i].Number || a.Options[i].Label != b.Options[i].Label {
			return false
		}
	}
	return true
}

// How a line is put into the program in a terminal and submitted — on tmux
// here, on iTerm2 in itermSendScript — and how either knows it went.
//
// **Typed text and its Enter are one byte stream, and the program does not
// read it as one.** The pty hands a reader at most 1022 bytes per read on this
// Mac. Claude Code takes a read longer than 800 bytes that is not inside a
// bracketed paste for a paste of its own, and that text never reached the
// message: a 1045-byte completion notice typed with `send-keys -l` and then
// Enter was submitted as its last 23 bytes, `ck"}</clawdline-notice>`, eight
// times in ten minutes, and the root it was for could never acknowledge it.
//
// So every send is the same four steps, on every backend:
//
//  1. The text goes in as one bracketed paste. A program that asked for
//     bracketed paste reads the whole of it as one paste however the pty cuts
//     it, and knows where it ends.
//  2. **The program's own screen is read until it shows the text arriving**:
//     the end of the text in its input line, or a paste placeholder that was
//     not there before ("[Pasted text #3]", "[Pasted Content 1045 chars]").
//     That is the program having read the paste, which is the only evidence a
//     terminal can give that it did — tmux and iTerm2 answering "written" say
//     only that the bytes were queued.
//  3. **Only then Enter.** A screen that never shows the text gets no Enter
//     at all, and the send answers Unsubmitted: a Return into a program that
//     is not reading its input, or that put a dialog up meanwhile, answers
//     whatever that program shows next.
//  4. After the Enter, the input line is looked at again, and another Enter
//     is sent only while it is a framed composer still showing exactly what
//     step 2 confirmed, or still holding the end of the text after a redraw
//     (heldInComposer). One look follows the last of those Enters; a composer
//     holding the text even then answers HeldAfterEnter, never success.

// needleRunes is how much of the end of the text is looked for on screen,
// with whitespace removed so a wrapped line still matches. A briefing ends in
// a 64-character secret and a notice in its own ids, so it is specific.
const needleRunes = 24

// screenLines is how far up from the bottom the input line is looked for.
const screenLines = 12

// inputCarets are the glyphs each CLI starts its input line with: ">" and
// Codex's "›", and Claude Code's "❯" (composerCarets in the orchestrator).
var inputCarets = []string{">", "›", "❯"}

// framedCarets start an input line only inside a frame, a rule directly above
// and one somewhere below: Claude Code's shell mode draws its composer's caret
// as "!", and a "!" anywhere else is a shell's history or that mode's own
// footer. Without it the last caret on a shell-mode screen is a message above
// the composer, and a line pasted with a leading "!" is never seen arriving.
var framedCarets = []string{"!"}

// pastePlaceholders are what a CLI draws in its input line after consuming a
// paste instead of showing its bytes: Claude Code's "[Pasted text #3]",
// Codex's "[Pasted Content 1045 chars]", and Codex's "[Image #1]" after it
// recognises a pasted local image path. All three were read off the programs
// installed on this machine.
var pastePlaceholders = []string{"[Pasted text #", "[Pasted Content ", "[Image #"}

// submitPauses are the waits between looks at the screen for step 2: short
// first, because a program that is reading shows a paste in a few
// milliseconds, then no faster than a person would notice.
var submitPauses = []time.Duration{
	20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond, 160 * time.Millisecond,
	250 * time.Millisecond, 400 * time.Millisecond,
}

// nudgePauses are the waits before each look after the Enter (step 4). They
// are iTerm2's, from before this file existed.
var nudgePauses = []time.Duration{250 * time.Millisecond, 400 * time.Millisecond, 400 * time.Millisecond}

// looksWithin is how many looks submitPauses fits into window, counting the
// first, which does not wait. The iTerm2 script is given this count as well
// as the window: in the model the tests run it in, time does not pass.
func looksWithin(window time.Duration) int {
	looks, spent := 1, time.Duration(0)
	for {
		pause := submitPauses[min(looks-1, len(submitPauses)-1)]
		if spent+pause > window {
			return looks
		}
		spent += pause
		looks++
	}
}

// seconds is a list of pauses as the iTerm2 script's delay() takes them.
func seconds(pauses []time.Duration) string {
	parts := make([]string, len(pauses))
	for i, p := range pauses {
		parts[i] = fmt.Sprintf("%g", p.Seconds())
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// squeeze removes every whitespace character.
func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// needle is the end of the text as it is looked for on screen.
func needle(text string) string {
	r := []rune(squeeze(text))
	if len(r) > needleRunes {
		r = r[len(r)-needleRunes:]
	}
	return string(r)
}

// shownInput is what a screen shows in its input line.
type shownInput struct {
	// text is what the input line holds after its caret, whitespace removed.
	text string
	// found is whether a line starting with a caret was found at all.
	found bool
	// framed is whether a rule is drawn under it: a composer, as Claude Code
	// draws one, rather than a shell prompt or a chooser's highlighted row.
	framed bool
	// caret is the glyph the input line starts with, when one was found.
	caret string
}

// inputLine is what a screen shows in its input line.
//
// The input line starts at the last line within screenLines of the bottom
// that begins with a caret — past any box verticals — and runs down to the
// first rule under it, which is the frame Claude Code draws, or to the bottom.
// A screen with no caret on it, a shell's, answers its bottom screenLines
// lines, not found.
//
// **A composer framed above and below comes first, wherever it is.** While
// subagents run, Claude Code draws a list of them under its footer, and the
// list's highlighted row begins with the same "❯" ("❯ ⏺ main"). Read from the
// bottom, that row is the lowest caret, so a paste that arrived in the composer
// above it was never seen, Enter was held back, and the phone's own Enter was
// refused as input_moved. The list also pushes the composer past screenLines
// once there are more than a few agents in it. Nothing else Claude Code draws
// puts a caret directly under a rule and another rule under that.
func inputLine(screen string) shownInput {
	lines := strings.Split(strings.TrimRightFunc(screen, unicode.IsSpace), "\n")
	for i := len(lines) - 1; i > 0; i-- {
		if !isFrame(lines[i-1]) {
			continue
		}
		if in, ok := caretAt(lines, i); ok && in.framed {
			return in
		}
	}
	top := len(lines) - screenLines
	if top < 0 {
		top = 0
	}
	for i := len(lines) - 1; i >= top; i-- {
		if in, ok := caretAt(lines, i); ok {
			return in
		}
	}
	return shownInput{text: squeeze(strings.Join(lines[top:], ""))}
}

// caretAt reads line i as an input line, if it begins with a caret: what it
// holds down to the first rule under it, and whether there is one.
func caretAt(lines []string, i int) (shownInput, bool) {
	head := strings.TrimLeftFunc(lines[i], func(r rune) bool {
		return unicode.IsSpace(r) || r == '│' || r == '┃' || r == '|'
	})
	for _, caret := range append(inputCarets, framedCarets...) {
		if !strings.HasPrefix(head, caret) {
			continue
		}
		end := i + 1
		for end < len(lines) && !isFrame(lines[end]) {
			end++
		}
		framed := end < len(lines)
		if slices.Contains(framedCarets, caret) && !(framed && i > 0 && isFrame(lines[i-1])) {
			continue
		}
		typed := strings.TrimPrefix(head, caret) + strings.Join(lines[i+1:end], "")
		return shownInput{text: squeeze(typed), found: true, framed: framed, caret: caret}, true
	}
	return shownInput{}, false
}

// isFrame is a line of nothing but box-drawing, four or more: the rule a
// composer is framed by. The orchestrator's isRule, which cannot be imported
// from here.
func isFrame(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	n := 0
	for _, r := range trimmed {
		if !strings.ContainsRune("─━═╌┄┈╭╮╰╯│┌┐└┘", r) {
			return false
		}
		n++
	}
	return n >= 4
}

// showsText is whether the screen after the paste shows it arriving that the
// screen before did not: the end of the text, or a paste placeholder, more
// times in the input line than it was there before. Counting rather than
// finding is what keeps a copy already on screen — the same notice typed
// once before, the same command in a shell's history — from confirming a
// paste that has not been read.
func showsText(before, after, text string) bool {
	was, now := inputLine(before).text, inputLine(after).text
	if n := needle(text); n != "" && strings.Count(now, n) > strings.Count(was, n) {
		return true
	}
	for _, p := range pastePlaceholders {
		p = squeeze(p)
		if strings.Count(now, p) > strings.Count(was, p) {
			return true
		}
	}
	return false
}

// HoldsTyped is whether a screen's input line is an assistant's composer and
// still holds a send that was typed and never submitted: the end of typed, or
// a paste placeholder, in the input line. It is the check before an Enter
// pressed from somewhere else than the machine (Actions.SubmitTyped).
//
// The composer must be one an Enter submits to the assistant: Claude Code's,
// framed by its rules, or Codex's "›", which it draws without a frame. A
// shell's prompt is neither, even one whose prompt is "❯" — an Enter there
// runs the words as a command.
func HoldsTyped(screen, typed string) bool {
	in := inputLine(screen)
	if !in.found || in.text == "" || !(in.framed || in.caret == "›") {
		return false
	}
	if n := needle(typed); n != "" && strings.Contains(in.text, n) {
		return true
	}
	for _, p := range pastePlaceholders {
		if strings.Contains(in.text, squeeze(p)) {
			return true
		}
	}
	return false
}

// stillHolds is whether a composer still shows exactly what was confirmed in
// it before the Enter: the Enter did nothing yet.
//
// Only a framed composer is ever nudged. A shell's line — even one whose
// prompt is a caret — stays on screen after Enter as the command it ran, and
// an Enter sent at it goes to whatever that command is: to an assistant that
// is just starting, the answer to its first dialog. A screen that changed at
// all is not nudged either; it is showing something else now.
func stillHolds(confirmed, now string) bool {
	was, is := inputLine(confirmed), inputLine(now)
	return was.framed && is.framed && was.text != "" && was.text == is.text
}

// inputRuleJS is the same rule for the iTerm2 scripts, which run in
// osascript's JavaScript and cannot call the Go above. It is built from the
// same constants, and TestTheInputRuleIsTheSameInGoAndJavaScript runs both on
// the same screens.
var inputRuleJS = func() string {
	carets, _ := json.Marshal(inputCarets)
	framed, _ := json.Marshal(framedCarets)
	holders, _ := json.Marshal(pastePlaceholders)
	return fmt.Sprintf(`
const FRAMED_CARETS = %s, INPUT_CARETS = %s.concat(FRAMED_CARETS), PASTE_PLACEHOLDERS = %s;
function squeeze(s) { return String(s).replace(/\s+/g, ""); }
function needle(text) { const r = Array.from(squeeze(text)); return r.slice(Math.max(0, r.length - %d)).join(""); }
function isFrame(line) {
  const t = String(line).trim();
  if (!t) return false;
  const r = Array.from(t);
  for (let i = 0; i < r.length; i++) if ("─━═╌┄┈╭╮╰╯│┌┐└┘".indexOf(r[i]) < 0) return false;
  return r.length >= 4;
}
function caretAt(lines, i) {
  const head = lines[i].replace(/^[\s│┃|]+/, "");
  for (let c = 0; c < INPUT_CARETS.length; c++) {
    if (head.indexOf(INPUT_CARETS[c]) !== 0) continue;
    let end = i + 1;
    while (end < lines.length && !isFrame(lines[end])) end++;
    const framed = end < lines.length;
    if (FRAMED_CARETS.indexOf(INPUT_CARETS[c]) >= 0 && !(framed && i > 0 && isFrame(lines[i - 1]))) continue;
    const typed = head.slice(INPUT_CARETS[c].length) + lines.slice(i + 1, end).join("");
    return { text: squeeze(typed), found: true, framed: framed };
  }
  return null;
}
function inputLine(screen) {
  const lines = String(screen || "").replace(/\s+$/, "").split("\n");
  for (let i = lines.length - 1; i > 0; i--) {
    if (!isFrame(lines[i - 1])) continue;
    const framedIn = caretAt(lines, i);
    if (framedIn && framedIn.framed) return framedIn;
  }
  const top = Math.max(0, lines.length - %d);
  for (let i = lines.length - 1; i >= top; i--) {
    const at = caretAt(lines, i);
    if (at) return at;
  }
  return { text: squeeze(lines.slice(top).join("")), found: false, framed: false };
}
function count(hay, pin) { return pin ? hay.split(pin).length - 1 : 0; }
function showsText(before, after, text) {
  const was = inputLine(before).text, now = inputLine(after).text, n = needle(text);
  if (n && count(now, n) > count(was, n)) return true;
  for (let i = 0; i < PASTE_PLACEHOLDERS.length; i++) {
    const p = squeeze(PASTE_PLACEHOLDERS[i]);
    if (count(now, p) > count(was, p)) return true;
  }
  return false;
}
function stillHolds(confirmed, now) {
  const was = inputLine(confirmed), is = inputLine(now);
  return was.framed && is.framed && was.text !== "" && was.text === is.text;
}
`, framed, carets, holders, needleRunes, screenLines)
}()

// input is one terminal session as a send drives it.
type input interface {
	// paste puts the text in as one bracketed paste. A failure before any
	// byte was written is Unsent.
	paste(ctx context.Context, text string) error
	enter(ctx context.Context) error
	// screen is what the session shows now, and false when it could not be
	// read.
	screen(ctx context.Context) (string, bool)
}

// pasteAndEnter is the confirmed, single-Enter path used by a new pane's
// login shell. The optional nudges are for an assistant's framed composer.
func pasteAndEnter(ctx context.Context, in input, text string, window time.Duration) (string, error) {
	before, _ := in.screen(ctx)
	if err := in.paste(ctx, text); err != nil {
		return "", err
	}
	confirmed, err := awaitShown(ctx, in, before, text, window)
	if err != nil {
		return "", err
	}
	return confirmed, in.enter(ctx)
}

// submit is the four steps above against one session. window bounds step 2.
func submit(ctx context.Context, in input, text string, window time.Duration) error {
	confirmed, err := pasteAndEnter(ctx, in, text, window)
	if err != nil {
		return err
	}
	enters := 1
	for look := 0; ; look++ {
		pause := nudgePauses[min(look, len(nudgePauses)-1)]
		now, stillHeld := waitUntilClearedOrDue(ctx, in, confirmed, text, pause)
		if !stillHeld {
			return nil
		}
		if look >= len(nudgePauses) {
			// Every bounded Enter was pressed and the composer still holds the
			// text: it was not submitted, and saying nil would have the caller
			// count it delivered (2026-11-24).
			return HeldAfterEnter{Enters: enters}
		}
		// The first Enter went; a nudge that fails is only logged, because
		// reporting the send as failed would have it typed a second time.
		if err := in.enter(ctx); err != nil {
			log.Printf("terminal: a second Enter was not sent: %v", err)
			return nil
		}
		enters++
		confirmed = now
	}
}

const postEnterCheckFloor = 40 * time.Millisecond

// waitUntilClearedOrDue polls the screen at short intervals inside pause so a
// prompt that cleared right after Enter returns promptly instead of sleeping
// the entire 250 ms nudge window, while never pressing a nudge Enter before
// the full pause has elapsed.
func waitUntilClearedOrDue(ctx context.Context, in input, confirmed, text string, pause time.Duration) (string, bool) {
	if pause <= postEnterCheckFloor {
		if !rest(ctx, pause) {
			return "", false
		}
		now, ok := in.screen(ctx)
		return now, ok && (stillHolds(confirmed, now) || heldInComposer(now, text))
	}
	spent := time.Duration(0)
	for _, step := range []time.Duration{postEnterCheckFloor, 60 * time.Millisecond} {
		if spent+step >= pause {
			break
		}
		if !rest(ctx, step) {
			return "", false
		}
		spent += step
		now, ok := in.screen(ctx)
		if !ok || !(stillHolds(confirmed, now) || heldInComposer(now, text)) {
			return now, false
		}
	}
	if !rest(ctx, pause-spent) {
		return "", false
	}
	now, ok := in.screen(ctx)
	return now, ok && (stillHolds(confirmed, now) || heldInComposer(now, text))
}

// heldInComposer is whether a screen is still a framed composer — Claude
// Code's, a rule above and below — holding the end of text or a paste
// placeholder after an Enter. Unlike stillHolds it allows the composer to have
// been redrawn: Claude Code redraws it while auto mode starts, and the Enter
// that redraw swallowed was the briefing's only one. Codex's
// unframed "›" and a shell's caret keep stillHolds' rule.
func heldInComposer(screen, text string) bool {
	return inputLine(screen).framed && HoldsTyped(screen, text)
}

// awaitShown reads the screen until it shows the paste arriving, and answers
// the screen that did. A screen that never does, within window, is
// Unsubmitted: the text went in and nothing has pressed Enter on it.
func awaitShown(ctx context.Context, in input, before, text string, window time.Duration) (string, error) {
	deadline := time.Now().Add(window)
	for look := 0; ; look++ {
		if screen, ok := in.screen(ctx); ok && showsText(before, screen, text) {
			return screen, nil
		}
		pause := submitPauses[min(look, len(submitPauses)-1)]
		if time.Now().Add(pause).After(deadline) || !rest(ctx, pause) {
			return "", Unsubmitted{Why: fmt.Sprintf("the text was typed, but the terminal did not show it "+
				"arriving in its input line within %s, so Enter was not pressed", window)}
		}
	}
}

// rest waits d, and answers false if ctx ended first.
func rest(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// tmuxInput is one tmux pane as a send drives it. call runs one tmux command
// with stdin, the way its owner runs every other one.
type tmuxInput struct {
	call   func(ctx context.Context, stdin string, args ...string) (string, error)
	target string
}

// paste loads the text into a buffer of its own and pastes it with `-p`,
// which brackets it exactly when the program in the pane asked for bracketed
// paste — tmux knows, where iTerm2 does not — and `-r`, which leaves a
// newline a newline, as `send-keys -l` did. The text goes to tmux on stdin,
// never on a command line, so neither its length nor its characters are
// tmux's command syntax. `-d` deletes the buffer once pasted; a paste tmux
// refused deletes it here, so a notice is not left in `list-buffers`.
func (p tmuxInput) paste(ctx context.Context, text string) error {
	name := bufferName()
	if _, err := p.call(ctx, text, "load-buffer", "-b", name, "-"); err != nil {
		return Unsent{Why: err.Error()}
	}
	if _, err := p.call(ctx, "", "paste-buffer", "-b", name, "-d", "-p", "-r", "-t", p.target); err != nil {
		p.call(context.WithoutCancel(ctx), "", "delete-buffer", "-b", name)
		if ctx.Err() != nil {
			// Killed while tmux was answering: it may have pasted.
			return err
		}
		// tmux finds the pane before it pastes, and says so when it cannot.
		return Unsent{Why: err.Error()}
	}
	return nil
}

func (p tmuxInput) enter(ctx context.Context) error {
	_, err := p.call(ctx, "", "send-keys", "-t", p.target, "Enter")
	return err
}

// screen is the pane as its program drew it, less anything drawn faint.
//
// **Claude Code draws its prompt suggestion faint in an empty composer**, and
// `capture-pane -p` without `-e` drops the styling, so the suggestion read as
// typed text. A phone that takes the suggestion sends exactly those words: the
// input line held them once before the paste and once after, the count never
// rose, and 28 sends in five days (2026-11-07..11) answered send_unsubmitted
// with the words sitting in the composer. Faint text is a placeholder, never
// input, so it is left out of every look — before the paste, so the words do
// not count as already there, and after it, so a suggestion still on screen
// cannot confirm a paste the program has not drawn.
func (p tmuxInput) screen(ctx context.Context) (string, bool) {
	out, err := p.call(ctx, "", "capture-pane", "-p", "-J", "-e", "-t", p.target)
	return withoutFaint(out), err == nil
}

// InputScreen is a pane's screen as a send reads its input line: faint text,
// a prompt suggestion, left out (tmuxInput.screen). An Enter pressed from the
// phone at words a send left typed checks the words against this, not against
// Capture, where a faint suggestion of the same words reads as typed.
func (t *Tmux) InputScreen(ctx context.Context, s session.Session) (string, bool) {
	t, s = t.sessionTarget(s)
	if t == nil || s.Backend != session.BackendTmux || s.ID == "" {
		return "", false
	}
	return tmuxInput{call: t.call, target: s.ID}.screen(ctx)
}

// withoutFaint is a `capture-pane -e` capture as plain text with every
// character drawn faint (SGR 2) removed, and every escape sequence dropped.
func withoutFaint(styled string) string {
	var out strings.Builder
	faint := false
	for i := 0; i < len(styled); {
		c := styled[i]
		if c == 0x0e || c == 0x0f {
			// Shift Out and Shift In: tmux -e brackets what a program drew in
			// the line-drawing set with them. They are not text, and one left
			// at the start of a line would hide the caret on it.
			i++
			continue
		}
		if c != 0x1b {
			if !faint || c == '\n' {
				out.WriteByte(c)
			}
			i++
			continue
		}
		if i+1 >= len(styled) {
			break
		}
		switch styled[i+1] {
		case '[':
			end := i + 2
			for end < len(styled) && (styled[end] < 0x40 || styled[end] > 0x7e) {
				end++
			}
			if end >= len(styled) {
				return out.String()
			}
			if styled[end] == 'm' {
				faint = sgrFaint(styled[i+2:end], faint)
			}
			i = end + 1
		case ']':
			// An OSC, such as a hyperlink: up to BEL or ST.
			end := i + 2
			for end < len(styled) && styled[end] != 0x07 && !(styled[end] == 0x1b && end+1 < len(styled) && styled[end+1] == '\\') {
				end++
			}
			if end < len(styled) && styled[end] == 0x1b {
				end++
			}
			i = end + 1
		default:
			i += 2
		}
	}
	return out.String()
}

// sgrFaint is whether text is faint after one SGR's parameters: 2 turns it
// on, 22 and a reset turn it off. The arguments of an extended colour (38,
// 48, 58 with 5;n or 2;r;g;b) are skipped, so a 2 among them is a colour.
func sgrFaint(params string, faint bool) bool {
	if params == "" {
		return false
	}
	fields := strings.FieldsFunc(params, func(r rune) bool { return r == ';' })
	for j := 0; j < len(fields); j++ {
		code := fields[j]
		if k := strings.IndexByte(code, ':'); k >= 0 {
			code = code[:k] // a colon form carries its own arguments
		}
		switch code {
		case "0", "":
			faint = false
		case "2":
			faint = true
		case "22":
			faint = false
		case "38", "48", "58":
			if strings.Contains(fields[j], ":") || j+1 >= len(fields) {
				continue
			}
			if fields[j+1] == "5" {
				j += 2
			} else if fields[j+1] == "2" {
				j += 4
			}
		}
	}
	return faint
}

// bufferName is a tmux buffer name nobody else is using.
func bufferName() string {
	var b [8]byte
	rand.Read(b[:])
	return "clawdline-send-" + hex.EncodeToString(b[:])
}

// HeldAfterEnter is a send whose text was seen arriving, was pressed Enter on,
// and was still held in the assistant's composer after every bounded press.
type HeldAfterEnter struct{ Enters int }

func (h HeldAfterEnter) Error() string {
	return fmt.Sprintf("the text arrived in the composer and Enter was pressed %d times, but the composer still holds it", h.Enters)
}

// Unwrap makes it Unsubmitted as well: the words are in the input line.
func (h HeldAfterEnter) Unwrap() error { return Unsubmitted{Why: h.Error()} }
