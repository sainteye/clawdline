package outboxsvc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

// noticeBody is the `clawdline.notice` object, whose key set is closed and
// whose encoding must be one physical line: a newline inside it would split the
// message into two things the far side cannot parse.
//
// **Version 3 carries what a machine reads and nothing the sentence or the
// command already says** (2026-10-02). Version 2 also named the result path,
// the ACK route, an audience that was always "root" and the timeout flag
// twice; measured over 14 days a completion notice was a median 967
// characters, and every copy of it was re-read on each later call of the
// root's conversation. The result is what `clawdline task show` prints, and
// printing it sends the ACK, so neither path is typed any more.
type NoticeBody struct {
	Protocol string     `json:"protocol"`
	Version  int        `json:"version"`
	Kind     string     `json:"kind"`
	Task     NoticeTask `json:"task"`
	State    string     `json:"state"`
	NoticeID string     `json:"notice_id"`
	// Outstand is how many other tasks of the root being told are still
	// running. It is the Swift app's field (`Orchestrator.swift:8661`:
	// `liveTasks(under: [parentTaskId]).count`), whose parent is a task
	// where this daemon's is a root session, and until now nothing here
	// wrote it — so every completion notice this broker had ever sent said
	// `"outstanding": 0`, which reads as "nothing else of yours is running"
	// and meant "nobody counted" (work-system-review §2.2). It counts the
	// live rows this broker can decode; a row it cannot decode is named as
	// unreadable wherever tasks are listed and is not counted here. Since
	// version 3 it is left out when it is 0, which is now a count.
	Outstand int `json:"outstanding,omitempty"`
	// Leftovers is how many things this delivery says it did not do. The list
	// itself is in result.json and on the task, which the root is being told
	// to read; what belongs in one line typed at a session is the number and
	// the fact that nothing happens to them until somebody acts.
	Leftovers int `json:"leftovers,omitempty"`
	// Released is present only when a timeout released the task's claims,
	// which is also when its tab may still be writing: version 2 said the one
	// fact as two flags.
	Released bool   `json:"claims_released,omitempty"`
	Body     string `json:"body"`
}

// reminderBody is what is typed instead of the notice once the notice itself
// has reached the root's screen: the ids, and one sentence naming the command.
//
// Every rung of the acknowledgement ladder used to type the whole notice
// again. Measured over 14 days, 30% of completion events reached their root
// two or more times, and every extra arrival was a whole copy. A root that has
// the notice on its screen does not need it again; it needs to be told it has
// not answered it. A notice that never reached the screen — the terminal
// refused it, the root was not there — is still typed whole: that is the first
// time the root reads it.
type ReminderBody struct {
	Protocol string `json:"protocol"`
	Version  int    `json:"version"`
	Kind     string `json:"kind"`
	TaskID   string `json:"task_id"`
	NoticeID string `json:"notice_id"`
	Body     string `json:"body"`
}

type NoticeTask struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// ShowCommand is the one command a completion notice and its reminder name:
// the compact view of the task, whose printing closes the notice when there
// is one (cmd/clawdline closeNotice).
func ShowCommand(id, noticeID string) string {
	line := "clawdline task show " + id
	if noticeID != "" {
		line += "; that closes this notice"
	}
	return line
}

// CarriedByHand is how a root records a committed delivery it carried by
// something other than a merge, which the completion notice leaves to
// `clawdline task show`.
func CarriedByHand(id string) string {
	return "a cherry-pick is recorded with " + LandCommand(id, model.LandingLanded)
}

// LandCommand is the `clawdline task land` line that records one landing
// state by hand, with the placeholders a root fills in. It is exported for
// the command's own test, which runs every line a notice names.
func LandCommand(id string, state model.LandingState) string {
	line := "clawdline task land " + id + " " + string(state)
	if state == model.LandingLanded {
		line += " --target <branch> --commit <commit>"
	}
	return line
}

// ReminderWire is the line typed instead of the notice once the notice has
// reached the root's screen (reminderBody).
func ReminderWire(id string, notice *model.Notice) (string, error) {
	if notice == nil {
		return "", fmt.Errorf("this task has no completion envelope")
	}
	short := id
	if len(short) > 8 {
		short = short[:8]
	}
	return WrapNotice(ReminderBody{
		Protocol: model.NoticeProtocol,
		Version:  model.CompletionNoticeVersion,
		Kind:     model.ReminderKind,
		TaskID:   id,
		NoticeID: notice.ID,
		Body:     "task " + short + " is not acknowledged — run " + ShowCommand(id, notice.ID),
	})
}

// wrapNotice encodes one notice object as the one physical line it is typed as.
//
// Without the HTML escaping json.Marshal does by default: every `<branch>` a
// landing clause names cost eleven characters more as `\u003cbranch\u003e`, in
// a line no browser parses. The one sequence that matters here, a `</` that
// could read as the end of the wrapper, is still escaped, as `<\/`.
func WrapNotice(body any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		return "", err
	}
	encoded := strings.ReplaceAll(strings.TrimSuffix(buf.String(), "\n"), "</", `<\/`)
	if strings.ContainsAny(encoded, "\n\r") {
		return "", fmt.Errorf("the notice could not be encoded safely")
	}
	return "<clawdline-notice>" + encoded + "</clawdline-notice>", nil
}

// FinishedTask is the delivery evidence included in the line for a root.
type FinishedTask struct {
	ID, Verdict, PendingLanding   string
	State                         model.State
	Claims, Stalled, EmptyLanding bool
	Leftovers                     int
}

// FinishedLine is the sentence a person reads in the root's tab.
//
// It is a pointer, not a manual. It used to spell out the result path, the
// proposal route with its JSON, the whole landing argument and the ACK route
// — about 1 KB typed into every root on every completion, and measured on
// 2026-09-26 at 0.5–0.8% of a root's cost, before the root then read the
// whole result.json anyway (2.1%). Now it says which task, how it ended, the
// facts that are this delivery's alone — a stall, released claims, the state
// of its branch, how many leftovers — and the one command, `clawdline task
// show` (or `task wait`), whose reading closes the notice. It used to name
// `clawdline task ack` as a second step too; roots read that as "when I have
// integrated it" and put it off, so since 2026-10-02 the read is the ACK
// (cmd/clawdline closeNotice). What to do about a leftover or a landing is
// the guide's §5 and §6, read once per session rather than typed once per
// child.
func FinishedLine(r FinishedTask, noticeID string) string {
	short := r.ID
	if len(short) > 8 {
		short = short[:8]
	}
	line := fmt.Sprintf("task %s finished: %s", short, r.State)
	if r.State == model.StateTimeout && r.Claims {
		line += "; claims released, its tab may still be writing"
	}
	// A cancel names who decided it and why: the verdict is that sentence,
	// and its tab was closed by the cancellation itself.
	if r.State == model.StateCancelled {
		if r.Verdict != "" {
			line += " (" + r.Verdict + ")"
		}
		line += "; its tab was stopped"
		if r.Claims {
			line += " and its claims released"
		}
	}
	if r.Stalled {
		line += "; it stalled before signing — respawn it or dispatch again"
	}
	if r.PendingLanding != "" {
		line += "; " + r.PendingLanding
	}
	if r.EmptyLanding {
		line += "; it wrote nothing, and the broker recorded nothing_to_land"
	}
	// The moment this whole path exists for: a root integrating a child has
	// just been told there is something it did not do. The count is here; the
	// list is in `task show`, and what raising one costs is in the guide.
	if n := r.Leftovers; n > 0 {
		line += fmt.Sprintf("; %d leftover(s)", n)
	}
	return line + " — run " + ShowCommand(r.ID, noticeID)
}
