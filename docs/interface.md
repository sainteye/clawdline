> **Retired Swift-generation record (through 2026-09-19):** The product reasoning is preserved, but Swift/AppKit/iTerm implementation details, source paths, route inventory, port 7717, `/tmp/.clawdline`, and claims about the running Mac app do not describe the Go daemon. References to unavailable retired files are rendered as code instead of live links.
<!-- clawdline-doc: kind=record audience=both -->

# The bar, up close

The [README](../README.md) says what each part is for. This page is the rest of it: how the bar
picks the session it types into, what the session list means by each state, how the <kbd>⌘</kbd><kbd>J</kbd>
pane decides what to draw, what the project mark on the page's session header opens, what
dictation is doing while you speak, and what the notch is up to when it looks asleep.

Nothing here needs reading to use the app. It is here because most of it is a decision that could
have gone the other way, and a decision with no reason written down is one the next person deletes.

- [Which session it sends to](#which-session-it-sends-to)
- [Starting the first Session](#starting-the-first-session)
- [Running under `tmux -CC`](#running-under-tmux--cc)
- [When there is no tmux server yet](#when-there-is-no-tmux-server-yet)
- [Bots conversation controls](#bots-conversation-controls)
- [Which session wants you](#which-session-wants-you)
- [Reading a session back](#reading-a-session-back)
- [The mark in a session's header](#the-mark-in-a-sessions-header)
- [Talk instead of type](#talk-instead-of-type)
- [Dropping in a file or an image](#dropping-in-a-file-or-an-image)
- [The notch](#the-notch)
- [Browsing mascots](#browsing-mascots)

## Bots conversation controls

In the current Console, choose the identity in a Bot or group conversation to open its inspector.
The desktop reserves space next to the conversation while the inspector moves. The mobile inspector
uses the existing full-width cover, and closing it returns focus to the identity. The desktop roster
remains available during the transition. Reduced motion removes these transitions.

The group inspector shows the current members and offers additions from the same source and Project.
The roster's Add menu opens the group form. The selection determines the avatar and supplies a
default name. An entered name takes precedence. The source may return an existing group with the
same membership.

New message bubbles enter when the reader follows the end. Opening a conversation and loading older
messages establish their displayed position without replaying those entrances. A confirmed send
replaces the outgoing indicator, and a definite failure returns the draft for a manual send.
Uncertain results follow the existing source recovery. The working indicator reports observed
turn activity. Provider narration remains in the processing steps, where updates retain their
step identity. Only source-published messages appear as completed replies.

Processing steps use the source's turn identity to attach them to the triggering message. The
count covers the steps loaded for that turn. A plus sign indicates that more steps may be available
through the source's history pagination. The room source currently supplies activity state and
published lines, so group rooms can display the waiting member and the reply when it is published.

An empty composer offers Stop while the appropriate conversation is working. A draft or attachment
exposes Send. The direct conversation's stop request names the active turn and uses the source's
existing active-and-queued scope. Group Stop uses the room route. Pending permission cards load
their content on entry. Opening a card reads details. Passing a decision still requires a separate
action on the source's current option.

## Starting the first Session

An authoritative empty Session list offers a Start button. Start reads the selected machine's
Projects and available assistants. The Add Project picker browses existing folders on that
machine and registers the chosen folder only after confirmation. It does not create folders.
This route works in the local and hosted console; a hosted browser does not show the local Mac
App setup link.

If Projects cannot be read, Start shows a retry instead of claiming that there are none. If
there is no available AI tool, it explains the missing dependency. On a local Mac, the App can
guide Codex installation or sign-in; on other systems the console names the machine where the
tool needs attention. A start request rejects only a proven signed-out assistant, with a reason
to sign in and retry; an older CLI without a supported status command proceeds to the ordinary
start path. The Session appears in the list after the assistant starts.

## Which session it sends to

Clawdline lists every iTerm2 session and tmux pane, checks each one's TTY against `ps`, and keeps
the ones actually running `claude`. It defaults to the session you were last looking at.

The bar always names its target along the bottom edge. **It never sends blind** — a prompt box
that will not tell you where the text goes is worse than no prompt box.

**And the terminal follows.** Move through the list and iTerm2 moves with you: the tab in front of
you is the session the bar is pointed at, by construction. Selecting a tab is not the same as
bringing the terminal to the front and only the first one happens — otherwise every press of
<kbd>Tab</kbd> would hand iTerm2 your keyboard, which is the one thing this application exists to
avoid doing. `"follow_target": false` if you keep a terminal tab open to read from while you work
somewhere else.

The line along the bottom leads with the repository rather than the tab title, because a tab title
is the *task* — "investigate the webhook" reads much like another project's "investigate the
webhook":

    ▣ sample-project  investigate the webhook  ⎇ main *3   9/10

The mark, the colour, the deploy in flight and the backlog come from small JSON files that anything
can write; `project-status.md` is the format. Without them the footer simply has
less to say — the branch and the uncommitted count still come from one
`git status --porcelain=v2 --branch`, and the colour is derived from the path, which is stable from
one launch to the next.

## Running under `tmux -CC`

iTerm2 can speak tmux's control-mode protocol, and then a tmux window is not something inside a
tab — it *is* a tab, drawn natively, with its own title bar and its own ⌘-number. It is a nice way
to work and it used to break this app completely.

What Clawdline sees is the reason. Ask iTerm2 for its sessions and one row comes back per tmux
window with an identity, a name, and **no tty at all**, because the pty belongs to tmux; `tmux
list-panes` holds the real `/dev/ttys009` that iTerm2 never mentions. A row with no tty cannot be
matched against `ps`, cannot be checked for identity before a keystroke, and cannot safely refresh
an older row — so it used to be counted as a session that could not be read, which cost the whole
inventory its confidence. **And an inventory without confidence closes nothing**: one tmux window
open, anywhere, and no session on the Mac could be closed at all, with nothing on screen saying
why.

Those rows belong to the tmux backend, which already lists them properly — with the pty tmux
really has, the pane's own title, and everything else the pane can answer for. So they are
attributed rather than dropped, and the iTerm2 half of the list stops claiming them.

**The attribution needs a second source, and tmux is it.** A row that says nothing about itself
cannot also be the evidence for what it is, so a pty-less row is only read as a tmux window when
tmux independently agrees — when `tmux list-clients` reports a client whose flags carry
`control-mode`. Nothing else is taken as agreement: a tmux that is not installed, cannot be found
on this Mac, has no server, or does not answer in time has not agreed, and a pty-less row with
nothing to explain it is still exactly the unreadable row this guard was written for. It still
lowers the inventory's confidence, and now it says which of those happened.

**Agreement is not a headcount, and the flag is not a name.** `control-mode` says a protocol is
being spoken over a pty; anything can speak it, and `tmux -C attach` from a script carries the
identical flag. So two more things have to hold before a row is attributed to tmux, and both come
out of the same `list-clients` reading:

- **The client has to be iTerm2's.** Its `#{client_tty}` — the gateway pty — has to be the tty of
  a row in the very same iTerm2 listing. A client with no tty at all matches nothing rather than
  everything.
- **It can only account for what it draws.** A control-mode client draws one tab per window of the
  session it is attached to, so `#{session_windows}` is the ceiling; two clients watching one
  session are watching the same windows and are counted once. Pty-less rows beyond that ceiling
  are unexplained, and say so.

The attribution above still says only the coarse, true thing — tmux is drawing windows here —
and not which row is which pane. It does not need to: for the one place that question matters,
there is a real answer.

### Jumping to a pane lands on its tab

**This used to land on the wrong tab, and the reason is worth writing down because the wrong
belief is an easy one to hold.** Under `tmux -CC` it looks as though iTerm2 must be following
tmux: the tabs appear and disappear as tmux windows come and go, so surely selecting a tmux
window selects the tab. It does not. Measured on this Mac against tmux 3.6a: `tmux select-window`
moved tmux's active window from 8 to 4 and iTerm2's current session id did not change — not after
two minutes, and not when iTerm2 was brought frontmost first in case that was the condition. tmux
is not withholding anything either; a control-mode client attached to a throwaway session was
sent `%session-window-changed` for exactly those calls. iTerm2 receives that notification and
does not move its selection for it. So "the window comes forward and stays on the tab you were
last looking at" was the whole of what a jump did.

**The mapping to fix it does exist, one level below where it was looked for.** iTerm2's `session`
class carries no tmux property — that part of the old note was right — but the same scripting
dictionary carries a `variable` command, and the tmux facts live there:

| variable | on a mirrored tmux window | on the gateway | on an ordinary session |
| --- | --- | --- | --- |
| `session.tmuxRole` | `client` | `gateway` | nothing |
| `session.tmuxWindowPane` | the tmux pane id without its `%` | nothing | nothing |

The name says window and the value is a pane. On most Macs those cannot be told apart — open one
pane per window and tmux's two id counters advance in step, so `@65` and `%65` carry the same
number — so it was settled by splitting one: tmux window `@85` holding panes `%85` and `%86` came
back as a single iTerm2 tab with two sessions, reporting `85` and `86`.

So a jump now selects the tab and brings iTerm2 forward with it, and falls back to bringing
iTerm2 forward alone when the mirroring row cannot be found — a window in front of the wrong tab
being closer to what somebody asked for than a press that does nothing.

**Both locks stay in front of it.** The tab is only selected once tmux's client list has said a
control-mode client is attached to that pane's session *and* that client's gateway pty is a row in
iTerm2's own listing; and then `iterm.js` refuses a second time on any row whose `tmuxRole` is not
`client`. Selecting the wrong tab takes somebody's keyboard away from what they were typing into
just as surely as raising the wrong application does, so the step that was added is behind the
guard rather than beside it.

### The bar's walk moves the tab too

*"The terminal shows whatever the bar is aimed at"* is a setting, it is on by default, and under
`tmux -CC` it did nothing at all — the walk selected a tmux window with `activate: false` and
stopped there, which is the one thing the measurement above says iTerm2 will not act on. So the
tab underneath followed the bar on the iTerm2 backend and sat still on the tmux one, for the same
press, with the same switch on.

It follows on both now, and **the second lock is not in front of this one**, which is a deliberate
asymmetry rather than an oversight. What that lock is on is raising the *application*: `activate`
names no tab, so before it takes somebody's keyboard it has to prove from iTerm2's own listing
that the thing speaking control mode really is iTerm2. This path raises nothing and names a tab,
and the naming is iTerm2's own answer — `revealtmux` will only select a row that reports this pane
in `session.tmuxWindowPane` with `tmuxRole` of `client`, which is a stronger statement about what
iTerm2 is drawing than the client list can make. It is also the same standard the iTerm2 backend's
own follow meets, where a session id goes in with no gate in front of it at all.

**The first lock stays, and stops being a permission.** Asking iTerm2 for a tab it is not drawing
is not dangerous, it is merely a subprocess spent to be told "no such tab" — so tmux's client list
is still read, now to decide whether the Apple Event is worth spending. That keeps a tmux running
under Ghostty or Terminal.app from paying for one on every arrow key. Which way it fails changes
with what it is for: `shouldActivateITerm` reads a tmux it could not ask as a no, and this one
reads it as a yes, because the cost of being wrong is one wasted subprocess rather than somebody's
keyboard, and refusing would switch the follow off for good on a Mac where `tmuxPath` is unset.

What is left is affordable on every arrow key, which was the objection when this was left undone:
two tmux calls at `real 0.01` together and one `revealtmux` at `real 0.11` — the same as the
`reveal` the iTerm2 backend has always spent on every press, three runs each on this Mac. There is
no fallback either: a jump answers a missing mirroring row by raising iTerm2 anyway, because
somebody pressed a button and wants their terminal, and nobody pressed anything here.

The tmux gateway — the session you typed `tmux -CC` into, usually named something like
`Default (tmux)` — is an ordinary iTerm2 row with a real tty and behaves exactly as it always did.
It is also what makes the attribution work at all: the client tmux reports is speaking over that
row's pty, which is how Clawdline knows the emulator on the other end is iTerm2 and not something
else that speaks the same protocol.

**Clawdline only ever asks tmux's default socket.** Every `tmux` it runs is invoked with no `-L`
and no `-S`, so a control-mode session started as `tmux -L work -CC` or with `TMUX_TMPDIR` set to
somewhere else is invisible here: `list-clients` answers "no server running", which is a complete
and honest *no*, and the pty-less rows that session draws stay unexplained. The inventory is then
incomplete, and an incomplete inventory refuses every close — the same silence this section is
about, for a case that is not fixed. Nothing here guesses at other sockets: enumerating them means
reading whatever is in `$TMUX_TMPDIR` or `/tmp/tmux-$UID` and attaching meaning to it, and a wrong
guess about which server is drawing your tabs is worse than a refusal that says so. `tmuxPath` in
the config names the binary; there is deliberately no socket setting yet, and adding one is a
decision about what Clawdline is willing to assume rather than a missing line of code.

## Which terminal a session opens in

**Settings → Sessions and access → New Sessions open in** sets the terminal for new sessions on
the selected machine, in both the local console and Clawdline Cloud. The local console also
shows this choice under **General**. Until
2026-09-02 it was the same value: `scope_app` said where <kbd>⌥</kbd><kbd>Space</kbd> is live *and*
which backend a session was started with, so somebody who wanted the chord bound to iTerm2 had no
way to ask for sessions in tmux, and somebody who changed it for the terminal lost the binding they
had. Two questions, one answer, and no spelling for half the combinations.

| | what a start does |
| --- | --- |
| **Auto** | iTerm2 when integration is enabled and iTerm2 is open, otherwise tmux when available. The order every terminal operation in this app has always taken, and what a config that never said otherwise means. With tmux installed, "iTerm2" is a viewer tab on a tmux session — the section below. |
| **iTerm2** | an iTerm2 tab, and a refusal naming iTerm2 when it is shut. Named, so a tmux server running beside it is deliberately *not* an answer — picking iTerm2 over auto asks for the tab you can see rather than a pane you cannot. With tmux installed, the tab is a viewer on a tmux session, as for auto. |
| **iTerm2 (native tab)** | `iterm_native`: the session runs in the iTerm2 tab itself, read and typed into through iTerm2's Apple Events — what **iTerm2** meant before 2026-10-02, kept as the way back. Refused like **iTerm2** when iTerm2 is shut. |
| **tmux** | a tmux pane, running iTerm2 or no running iTerm2. With tmux installed and no server, Clawdline starts one detached — the section below. A release carries a tmux of its own, used when the machine has none new enough (D72). With no tmux at all — neither the machine's nor a carried one, as in a checkout's build — the start is refused, `terminal_unsupported`. That refusal has no application to name — tmux is not one — so unlike `terminal_closed` the phone does not write a sentence around a name; it draws a sentence of its own saying that Settings asks for tmux, that this Mac has none, and that the answers are to install it or to choose another terminal here. |

The key is `terminal` in `config.json`, and its values are `auto`, `iterm`, `iterm_native` and
`tmux`. It is read at the moment a session starts rather than when the app launches, so the next
session goes where this now says and nothing has to be restarted.

## An iTerm2 tab that only shows a tmux session

Since 2026-10-02, a session Clawdline itself opens on a Mac with iTerm2 open and tmux installed —
from the start route, a squad launch, a dispatched child, or a hand-over — runs in tmux, and the
iTerm2 tab you see only shows it. iTerm2's Apple Events stall in episodes of 3 to 18 minutes
(eleven of them between 2026-09-23 and 2026-10-02 in one daemon's log): a screen read is killed at
its limit, a send answers "iTerm2 did not answer in time.", and a session that lives in an iTerm2
tab can be neither read nor typed into until the episode passes. Reading the same screen with
`tmux capture-pane` took about 4 ms, with no lock and no Apple Event.

What happens, in order:

1. `tmux new-session -d -s <name>` on your default tmux server — or, when the daemon runs the tmux
   a release carries, on that tmux's own socket (`-S <CLAWDLINE_NEXT_DIR>/tmux/sessions.sock`,
   D72), never the default server — starting one if none is running, with the assistant's line
   typed at a login shell as for any tmux start. A child's session is `clawdline-task-<id8>` and a
   hand-over's `clawdline-<kind>-<id8>`, as they always were; a start or a squad launch gets
   `clawdline-session-<8 random hex>` (`tmuxview.SessionName`). tmux refuses a name it already has,
   so a session is never shared with somebody else's.
2. `set-option -t '=<name>:' mouse on`, on that session alone, so the mouse wheel scrolls tmux's
   history inside the tab. Nothing global and no other session is changed. If it cannot be set,
   that is logged and the session goes on without it.
3. One iTerm2 tab, typed `exec '<absolute tmux>' attach -t '=<name>'` (with `-S <socket>` after the
   tmux when it is the carried one). `=` makes tmux match the name exactly rather than as a prefix,
   and `exec` means that when the session ends the tab's shell ends with it and the tab closes.
   Steps 2 and 3 run after the start has already answered with the pane, in the background, one
   viewer at a time and for at most 20 seconds (`viewerOpenLimit`); a start that arrives while
   another viewer is still opening gets no tab, only a log line.

**The session is the tmux pane.** It is recorded with backend `tmux` and its pane id, so the list,
the screen, a briefing, every line and key, an interrupt and a close all go through tmux. Opening
the tab is the only Apple Event left. The tab's own iTerm2 row runs `tmux attach` and no assistant,
so it is not listed as a second session. **Reveal** finds the tab through the tty of the tmux
client that is attached to the session, and selects it.

**When only half of it works.** If the tmux session could not be started, nothing is opened and the
start fails as it always did. If the session started but the tab did not open — iTerm2 in one of
its stalls, say — the work has still started and is not started again: the start has already
answered with the tmux pane, which the console reads and types into, and the daemon's log says why
there is no tab. To see it at the Mac yourself, `tmux attach -t '=<name>'` (`clawdline tmux attach
…` when the daemon runs the carried tmux).

Tabs you open by hand are not affected: they are still read and typed into through iTerm2. To have
Clawdline open native tabs again, choose **iTerm2 (native tab)**. Without tmux installed, iTerm2
and auto open native tabs as they always did.

**A value the daemon cannot read is treated as `auto`**, and so is an absent key
(`projects.ParseTerminalChoice`); nothing is logged. Saving a value other than `auto`, `iterm`,
`iterm_native` or `tmux` through Settings is refused with `invalid_terminal`, so only a hand edit
such as `"terminal": "ghostty"` can put one there.

**The hotkey's scope is not consulted.** The retired app filled a missing `terminal` in once from
`scope_app` (a scope naming another terminal read as **tmux**); the Go daemon has no such migration,
and a `config.json` without the key starts sessions as **auto**.

## Turning iTerm2 scanning off

**Website Settings → Sessions and access → Enable iTerm2 integration** (`iterm_integration` in `config.json`)
is available in the Cloud and local browser console and is off by default for both new and existing installations. The macOS App settings surface is sunset; it is not the configuration entry point. Only an explicit
`true` enables access. An old `iterm_scan` value, an iTerm2 terminal preference,
and an existing macOS Automation grant do not count as consent. Unreadable
settings leave integration off at startup.

While off, Clawdline does not detect iTerm2, enumerate its tabs, read its screens,
or send it Apple Events. Sends, keys, interrupts, closes, Reveal, broker notices,
tmux viewer tabs, child cleanup and stall probes obey the same boundary, including
requests marked `ports.Asked`. Turning it off leaves existing tabs open; remote
iTerm2 operations stop. An already executing Apple Event may still complete.
Clawdline does not revoke an existing macOS permission grant.

To keep iTerm2 integration without opening iTerm2 tabs for new Sessions, set **New Sessions open in**
to **tmux**. This does not change iTerm2 consent. An explicit iTerm2 terminal
choice remains unavailable until integration is enabled; missing tmux produces
the existing capability explanation rather than controlling another terminal.
The first machine workspace can start from a complete enabled-source inventory;
an observed workspace or an enabled-source read failure still blocks duplicates.
Disabled iTerm2 inventory remains a disabled source, not evidence of a closed
Session, and does not block publishing complete enabled-source readings to Cloud.

A newer console connected to an older daemon shows an upgrade explanation instead
of a misleading off switch: support is identified by the nullable
`iterm_integration` snapshot key in the narrow workflow settings response, which old daemons omit.

The switch explains that enabling allows listing tabs, reading screens, typing,
and opening, showing or closing tabs. The first such operation may request macOS
Automation permission. The optional legacy `iterm_scan` preference still controls
polling *inside* the enabled integration (absent means on); requested actions may
bypass that polling preference but never integration consent.

**The numbers.** Every iTerm2 osascript run is counted by kind (`list`, `capture`, `send`, `type`,
`key`, `close`, `find`, `open`, `reveal…`, `probe`), with its failures, summed time and longest
run. `/v1/diagnostics` has them under `terminals.osascript`, since the daemon started and since
the last hourly line, and `daemon.log` gets one line an hour:

```text
osascript: hour iterm_scan=on seconds=3600 runs=1203 failures=2 total_ms=281455 max_ms=10012 kinds=capture=3/0/412/180,list=1200/2/281043/10012
```

Each kind is `runs/failures/total_ms/max_ms`; `kinds=-` is an hour without one. A week is 168
lines, comparable with `grep 'osascript: hour' daemon.log`; D71 says which numbers decide it.

## When there is no tmux server yet

With **tmux** chosen above — which is how Ghostty, Terminal.app, Warp and everything else Clawdline
cannot drive directly is reached — that used to mean *a tmux server that was already running*.
Close your last tmux window and asking for a session from a phone came back with "run tmux there",
which is an instruction a phone cannot carry out.

So Clawdline starts one. With tmux installed and no server up, a start creates the server itself,
in a session called **`clawdline`**, with nothing attached to it:

```sh
tmux attach -t clawdline
```

When the daemon runs the tmux a release carries, the server is on that tmux's own socket and the
line is `clawdline tmux attach -t clawdline` instead.

**Nothing is attached, and that is the trade.** The pane is real from the moment it exists —
Clawdline lists it, reads it, types into it and closes it, exactly like any other tmux pane,
because `list-panes -a` counts detached sessions on purpose. What it is *not* is drawn anywhere:
at the Mac you see nothing until you run the line above. It is offered where the alternative is a
refusal you cannot act on, and withheld where there is something better: with iTerm2 named in
Settings and merely shut, Clawdline still asks you to open iTerm2, because that is one click and
puts the session where you are already looking. With no tmux at all, the refusal stands and now
says the true thing — install tmux.

**The line is typed at a login shell rather than handed to tmux as the pane's command.** A pane
started as `new-window 'claude …'` is run by `sh -c` with the tmux *server's* environment, and a
server Clawdline started inherits the app's — which, for anything launched from Finder, has no
login shell behind it and so no `PATH` worth reading. Measured on macOS with tmux 3.6a: that
spelling draws `zsh:1: command not found: claude`, and so does every later window on the same
server. A pane created with no command at all gets an interactive login shell, which reads the
file your `PATH` is actually set in — so Clawdline makes the pane, then types the line into it,
the same two steps the iTerm2 backend has always taken.

**The pane is made with a UTF-8 `LANG` and an empty `LC_ALL`.** A daemon launchd or systemd
started has no `LANG`, and runs tmux under `LC_ALL=C`; when it is the first to run tmux, that is
the new server's environment and every pane's. The shell then draws `中` as unknown bytes, so a
launch line carrying your language setting never shows on the pane as it was typed, and the start
failed `terminal_io_failed` (measured on macOS 15 with tmux 3.6a, 2026-10-07). The `LANG` is the
one an owned terminal's shell gets; your profile, read next, still has the last word.

**The line is pasted, and Enter waits until the shell shows it.** tmux telling Clawdline the
keystrokes were delivered says nothing about whether your shell read them: a startup file that
flushes pending input — `tcsetattr(0, TCSAFLUSH, …)`, which is what some `stty` lines and a few
framework rc files do — throws the line away while tmux reports success. So the line is pasted,
looked for on the pane for up to 15 seconds (`openConfirm`), and only then is Enter pressed. If it
never shows, the pane is closed and the start fails: "tmux typed the line, but the shell in the new
pane never showed it, so it was not run." Whether the assistant then started is still the next
reading's to say.

**Each new pane is marked and cleaned first.** It gets the pane option `@clawdline_managed`, and
assistant identity variables (`CLAUDECODE`, `CLAUDE_CODE_*`, `CODEX_THREAD_ID` and the like) are
removed from tmux's global environment and `unset` at the front of the typed line when the pane's
environment still holds any. A pane that cannot be marked or
inspected is closed and the start fails.

**A new window may take a warm shell.** With the `warm_shells` setting on (the default), the daemon
keeps a login shell already started in up to three recently used Project directories, in a tmux
session of its own, `clawdline-warm`. A `new-window` start in such a directory takes that shell
instead of waiting for your rc files, then the line is pasted and confirmed as above, and a
replacement is started a few seconds later. A directory with no warm shell gets a cold pane as
before.

## Which session wants you

Not looking at the terminal works for one session. With four, you are back to going round the tabs
to find out who finished — so the thing that made the bar worth having stops working at exactly the
point you start needing it.

<kbd>⌘</kbd><kbd>K</kbd> answers it instead:

<div align="center">
<img src="assets/sessions.gif" width="820" alt="Five sessions changing state while you watch: one running with the line Claude Code draws for itself, one waiting for an answer in the accent colour, three quiet — then the one that was waiting is answered and goes quiet, the long job finishes, and a session that had said nothing starts asking. Each row wears its project's own pixel mark, and the line underneath names whichever one the selection has walked to.">
</div>

- **Working** carries the line Claude Code draws for itself — *Crystallizing… (13m 46s)* — in grey.
  Quiet on purpose: four rows calling for attention at once is the same as none of them calling.
- **Waiting for you** is the loud one, and the only one. A question on screen with nobody answering
  it is the single state that costs you something for every second it goes unnoticed.
- **Quiet** says nothing at all, and so does a session whose screen could not be read — because
  drawing "no idea" as "idle" would be a confident wrong answer about somebody's work.

Each row wears its project's own pixel mark, from the same registry the footer and your terminal
status line use. A tab title is the *task*, and two projects can be working on tasks that read
alike; the mark is the part you do not have to read.

The complete row vocabulary—including 🙋, 📥, ⏳, 🔜, 📭, the one/two check marks, 🔒, 🗝 and
🔓—is in [Session states](session-states.md). It also explains why project marks, assistant logos
and the Clawdfather crown are identity, not status, and why "work complete" and "safe to close"
are deliberately separate answers.

**The menu bar carries it too.** The ✳ was a fixed character that opened a menu — permanently
visible and permanently saying nothing. It has a count on it now, and a mark when something is
waiting.

**None of this is installed into Claude Code.** No hooks, no settings file of yours is edited,
nothing to set up: it is each session's own screen, read the same way the <kbd>⌘</kbd><kbd>J</kbd>
pane reads it, about once a second while the bar is up and once every twenty seconds while it is
not. That last number is the one thing looking cannot fix, and it is what the optional
`hooks` are for.

## Reading a session back

Claude Code Remote Control conversations appear in the Session list on macOS and Linux when
external Session discovery is enabled. An interactive `claude --remote-control` or `/remote-control`
session keeps its existing terminal controls. A server-spawned worker has a **Remote Control** marker
and supports text, images, one-time tool permission answers, interruption and closing here.
General files and structured question answers still use Claude. The launcher itself is not a conversation and is not listed as one. Pinned list fallbacks
retain the backend so a missing signed-status replay does not remove the worker controls.

Discovery requires the native print-mode SDK transport to `https://api.anthropic.com/v1/code/sessions/…`,
a matching remote session argument, and a live kernel process generation. Standard versioned native
installations are recognized as well as executables named `claude`. A registry entry can enrich the
worker with a local conversation UUID and status, but is not required: native 2.1.312 workers can
have neither registry nor JSONL after a quota refusal. Workers never borrow the launcher's tty or
tmux identity. An interactive terminal with the same proven local UUID remains the displayed row.

Text, image and control submissions use Anthropic's **undocumented controller API**, not peer messaging or a new resumed
Claude process. The daemon rereads process birth and transport immediately before submission,
keeps existing write authorization and per-Session/machine lanes, and sends one UUID-tagged event.
The HTTP response says `accepted`, which proves server acceptance only. Worker receipt, execution,
and a quota failure are separate evidence. A lost or incompatible acknowledgement is not retried;
the existing durable request-key receipt prevents another POST under the same key. Only the person
can decide whether to submit again after checking the conversation. Unsupported device-attestation
feedback fails closed and requires the native Claude client.

Images use normalized native base64 image content blocks, without a pasteboard or terminal.
Permission inspection is explicit: it asks the live worker to initialize, waits for its matching
response, and offers the first pending tool request. Routine Session information reads do not
post controls. Cloud carries this explicit read as `info.remote-permission`, separately from
`info.full` and `info.summary`, with the same pinned execution and read authority. An answer rereads the live request and matches a fingerprint of the bridge,
process birth, request ID, tool name and complete input. Allow sends that same input once;
deny refuses the request. Permanent approval, permission-mode changes, input editing and
structured `AskUserQuestion` answers are not implemented. Structured questions offer deny only.
A permission answer says `accepted`, not executed; refresh to learn whether the worker still asks.

Interrupt waits for a matching worker success response. Close retains the existing obligation,
fresh-process and explicit-force checks, archives only the selected bridge, and proves that the
original worker exited before reporting success. It never signals the launcher or sibling workers.
Controls share the existing write lanes and request-key receipts. Unknown outcomes are not retried.

The daemon reads the current CLI OAuth credentials on demand, using the default macOS Keychain or
its configured credential file and organization. It does not refresh or rewrite credentials, copy
them to the browser, use API keys, or accept a caller-supplied API origin. Expired/unavailable sign-in
requires signing in through Claude Code. Custom config roots use their own credential file; custom
Keychain-service discovery is not implemented. The controller platform header follows the native
human-controller envelope; this path is for a person's submitted message, not peer-agent approval.

RC transcript reads use bounded persisted controller events, including quota errors when there is
no local transcript. Reads make one request without polling, retries or an unbounded cache. Native
sequence cursors are scoped to bridge identity and process generation; assistant events require a
worker source, and private reasoning uses the same projection as local JSONL. A provider API change
can make this integration unavailable; native Claude remains the fallback.

Project history includes SDK-origin conversations with a `bridge-session` record or a bridge ID on
the user record, within the existing bounded opening scan. Unrelated SDK jobs and Clawdline child
briefings remain excluded. Local history uses the daemon's absolute `CLAUDE_CONFIG_DIR`, otherwise
`~/.claude`; separate process-specific stores and custom project-directory names are not searched.
Local UUIDs and remote bridge IDs remain distinct; a saved transcript does not prove a live worker.

The opt-in `TestNativeRemoteControl` acceptance test requires an exact worker PID and bridge ID.
A send additionally requires a one-use attempt marker and explicit authorization; it checks that
extra usage is disabled before submitting. Ordinary tests never contact a real Claude account.
The native October 28 verification on 2.1.312 observed two accepted test prompts and worker quota
refusals, including one through `Actions.Send`. A separately authorized image test observed one
image event through `Actions.SendWithPictures`, followed by the same worker's quota refusal
(`total_cost_usd=0`, `duration_api_ms=0`); further model tests stopped. No successful image answer
or real tool-permission round trip was verified. Protocol-only native tests confirmed initialize,
idle interrupt, and archive followed by worker exit while the launcher remained alive. Fixture
and browser tests cover permission approval, stale requests and duplicate clicks; active-turn
interruption remains unverified until quota is available.

The controller envelope is also described in the independent [claude-rc-api protocol reference](https://github.com/ThatCrispyToast/claude-rc-api/blob/main/API_REFERENCE.md).

See [Claude's Remote Control documentation](https://code.claude.com/docs/en/remote-control) and
[session storage documentation](https://code.claude.com/docs/en/sessions#where-transcripts-are-stored).

<kbd>⌘</kbd><kbd>J</kbd> opens a pane below the input showing what that session currently says,
refreshed about once a second and following <kbd>Tab</kbd> as you switch. The rest of the screen
blurs behind it, because reading a transcript is a different mode from firing off one line. The
text is selectable — copying an error out of it is most of the point.

It only auto-scrolls when you were already parked at the end where new lines land; being yanked
away while reading something further up is worse than not following at all. And an unchanged
terminal produces an identical capture, which is skipped entirely rather than relaid out under your
eyes.

Where it can, the pane shows the **conversation** rather than the screen. Claude Code writes each
session to `~/.claude/projects/<project>/<session>.jsonl` as it goes, and that file has the
structure the screen only implies: who spoke, what they said, which tools ran. Reading it means
real message boundaries, full history rather than one viewport, and typography instead of a
screenshot — speakers get a label, prose gets a proportional face, tool calls recede into monospace
at the edge of the page.

<kbd>⌘</kbd><kbd>F</kbd> makes it the size of the screen — not macOS's full screen, which moves the
window to a Space of its own and is the opposite of what a panel you summon over your work is for.
It is a resize, animated, and the mascot has a routine for it.

Switching to another app puts the panel away, and coming back to the terminal takes it out again —
at whatever size it was. Leaving a panel you had open is "I need to see something for a moment";
<kbd>Esc</kbd> is how you say "I am done", and something you closed on purpose stays closed. Set
`"reopen_on_return": false` if you would rather every appearance be one you asked for.

<div align="center">
<img src="assets/fullscreen.png" width="860" alt="⌘F: the same pane filling the screen, with finished runs of tool calls folded to one line each.">
</div>

<kbd>⌘</kbd><kbd>R</kbd> turns the whole thing round, newest message at the top. It follows
whichever end the newest message is at — auto-scrolling to the top rather than the bottom — and it
is remembered. Only the transcript flips: a terminal capture is a picture of a grid, and reversing
its lines would have a wrapped sentence reading upwards.

While the session is working, the pane carries a line saying what it is doing —
`Finagling… (5m 52s · ↓ 18.6k tokens)`. That one is scraped from the terminal even when everything
else comes from the file, because it is never written to the file: the transcript records messages
once they exist, and this is a spinner painted on the screen and erased again.

**Runs of tool calls fold.** A single answer can sit under thirty lines of paths and shell, and the
shell is not what you came back to read — so each finished run collapses to one line saying how
many steps it took and which tools ran, and clicking it opens the run back up. The run still going
never folds: that one is the part that is changing.

What Claude writes is Markdown, so the pane renders it: headings, lists, tables with real borders,
quotes, emphasis, and code. Leaving a table's pipes in and setting it in monospace does not work —
a CJK glyph comes from a fallback face whose advance is not reliably twice the monospace one, so
pipes that line up in the source land somewhere different on every row. Anything unrecognised falls
through as plain text, which is the one failure mode that matters: a stray asterisk on screen is a
blemish, a sentence swallowed by a parser is a bug.

Finding the right file takes three steps, because no record carries a tty: the session's working
directory gives the project folder, the tab title matches the `aiTitle` the transcript recorded, and
the most recent file breaks any tie. **The format is undocumented and can change**, so every field
is optional on the way in and anything unrecognised is skipped — see
`compatibility.md`.

When there is no transcript — a plain shell, a non-Claude pane — it falls back to scraping the
terminal. iTerm2 hands over the **visible screen** and no more, since its scripting has no
scrollback; tmux gives the visible pane plus 200 lines of history. Set `output_mode` to `terminal`
or `transcript` to pin it either way.

**The card is frosted glass, and glass takes the colour of what is behind it.** A screen of green
diff or a bright page tints the whole thing and drags the text with it, so a dark layer sits between
the material and everything drawn on it. `card_opacity` is how much of it: 0 is pure glass, 1 is
opaque. Raise it if you work over bright or strongly coloured windows.

**On that fallback path, colour only survives through tmux.** `capture-pane -e` keeps the escape
sequences, which get parsed into real colour. iTerm2's scripting returns a plain string: it will
tell you which red it uses for ANSI red, but not which characters are red, so that path arrives as
plain text. None of this touches the transcript, which is coloured by what the text means rather
than by what the terminal drew.

Set `output_font` to whatever your terminal uses. The default is Menlo; a status line built out of
box-drawing characters comes out at the wrong widths in anything with different metrics, which is
what makes it look broken.

## The mark in a session's header

This one is on the page rather than in the bar — the browser or phone from
[remote.md](remote.md), where a session's header carries the project's pixel mark, its name and
its path. **The mark is a button of its own now, and it opens that project's snippets**: the
pieces of text you wrote once and press instead of typing again. It used to be a picture inside
the identity block, so pressing anywhere on that block opened Session info; the block is two
buttons now, the mark and everything beside it, and neither press has to guess which of the two
you meant. `⋯` → **Snippets** opens the same sheet, and it is the discoverable entrance rather than
the fallback one: **a project the icon registry has never seen gets a mark of its own anyway**,
drawn from the project's path, so two unregistered projects look like two projects instead of like
two blanks. A registered icon always wins over it.

Pressing a row **puts its text in the composer and closes the sheet. It does not send.** Sending is
the second press, on the button that already sends — so a mis-tap on a phone in a pocket cannot
run `commit, push, deploy` in the wrong session, and *snippet plus one more sentence* needs no
separate feature. Clawdline never reads what a snippet says: the words go in the box the way
dictation's do, and what they mean is the assistant's business.

The sheet groups **this project** above **every project**, and the Mac decides which project that
is by the mark's own rule — the icon registry first, then the repository a worktree was cut from,
so a child session in an isolated checkout sees the snippets of the project it came from rather
than an empty list of its own. A device the Mac granted `read` and not `send` still sees the list,
with the insert disabled and the reason on screen, because the composer it would insert into is
disabled too. [snippets.md](snippets.md) is the whole feature; the routes are in
`api.md`.

## Talk instead of type

The microphone beside the **session-list filter** is the other use of dictation: say what work to
start or which Board item to add, instead of first choosing a project. Stopping the recording only
puts the transcript in an editable box. The first **Start** press then asks an installed Claude
Code CLI, with Codex as its fallback, to draft the action; both run without tools. A session draft
fills the project, assistant, model and first message. A Board-item draft opens the ordinary
creation form with its project, kind, title and description filled in, and creates nothing until
the person reviews that form and presses **Create**. The project answer is a number from the list
the daemon supplied, never a path the model invented.

A confident session draft that names a listed project is revealed and then opened; a doubtful one
leaves the project unselected and asks the person to pick before pressing **Start** again. A repeating
request is handed to the schedule form and is never saved automatically. Opening the sheet,
recording, transcribing and editing do not spend a planner turn—the first **Start** press is the
one point that does. On the hosted console, both transcription and this following planner request
go to the voice-input machine chosen under **Devices**.

<kbd>⌘</kbd><kbd>L</kbd>, or the microphone at the right of the box, turns your voice into text in
it.

The phone button in the Session list's toolbar, between the filter field (whose menu switches
between the Session and terminal lists) and the microphone, opens the voice copilot: a voice call that reports on the Sessions, answers what one
of them completed, and can shrink to a draggable bubble while you read a Session. Its key, model,
patience and extra instructions are under Settings › Voice copilot; [voice.md](voice.md#voice-copilot)
has the whole of it.

**It stops on its own when you are done talking** — a pause of a couple of seconds fixes a
sentence, a longer silence ends the session, so a paragraph said in one go needs one keystroke
rather than two. Pausing does not stop it: the recogniser settles a sentence at every pause and
starts the next from nothing, so the sentences are stitched back together on this side rather than
the second one replacing the first. The rings around the microphone follow the same audio being
transcribed, so a ring that will not move means the microphone is hearing nothing — a failure you
would otherwise find out about by reading an empty box afterwards.

Words still being worked on are drawn **faded**, and come up to full when they settle. An underline
is what macOS input methods use, and it was the first thing tried here — but it only speaks to
people who already know that convention, and a line under a sentence competes with the sentence.
Fading reads as "not all the way here" to anybody, and it puts the emphasis the right way round: the
words that have settled are the ones that look normal.

**Dictation starts at the caret**, so you can go back and say a sentence into the middle of what you
have written. You can also stop, fix a word by hand, and carry on talking: an edit anywhere in the
box ends the current run, and the next thing you say starts after the caret rather than being
written into the middle of the sentence you were correcting.

Pressing <kbd>Enter</kbd> while still talking means "that was the end of it": the microphone closes,
the last stretch is read back, and then it sends — you do not have to stop it first.

**The two timings.** Every pause of about two seconds fixes what you have said so far, so earlier
sentences stop moving while you carry on — `voice_settle_seconds` sets the pause, 0 turns it off.
A pause means quiet *compared to the last few seconds*, not quiet compared to a number: an ordinary
room measures a third of the way up the scale, so a fixed threshold would be one room and nobody
else's. Four seconds of it ends the session altogether (`voice_stop_seconds`), and a sentence that
broke off mid-clause is given longer than one that arrived with a full stop on it — being late costs
an open microphone in a quiet room, being early costs the keystroke this is here to remove.

**Mixed-language speech is not a switch Apple can offer you.** Neither of its speech APIs changes
language mid-sentence: one recogniser, one locale. What is available is a hundred phrases of bias,
and Clawdline spends them on your own prompt history — the words you have typed at Claude Code are
the words you would say to it, so `webhook`, `rebase` and the name of your repo survive being said
inside a Chinese sentence. It needs no word list to maintain, and a list you have to curate is one
that goes stale the week you write it. `voice_vocabulary` is there for names even that cannot be
expected to know.

Recognition runs on this Mac for the dictation languages you have downloaded, and goes to Apple for
the ones you have not. The bar says which, for as long as it is listening — see
[Permissions and privacy](../README.md#permissions-and-privacy).

If you do speak two languages in one sentence, **[Whisper](whisper.md) is an optional second pass
that handles it** — a `brew install` and a model file, after which Clawdline uses it without being
told to. It does not replace the live text: Apple's recogniser keeps writing as you speak, and when
you stop, Whisper reads the same recording and replaces the run with its version. The feedback of
one, the sentence of the other. That page also has the comparison with Claude Code's own `/voice`,
with the date it was checked, and a prompt you can paste into Claude Code to have it installed for
you.

## Dropping in a file or an image

Drag a file anywhere onto the window, or paste an image, and it appears in the box as a thumbnail —
the picture you dropped, not forty characters of directory.

**An image arrives as `[Image #3]`**, the same as if you had pasted it into Claude Code yourself:
in the message, numbered, and something you can point at in the sentence you are writing. That is
not a string anything can type — Claude Code produces it when it reads an image off the system
pasteboard on a Ctrl-V — so the send is split around the images, each one is lent to the pasteboard
for the keystroke, and the pasteboard is handed back exactly as it was.

Only into a Claude Code session, because Ctrl-V in a shell means something else entirely; and only
when the image loads, otherwise it falls back to the path. Anything that is **not** an image — a
PDF, a folder — goes as a path on purpose: Claude Code reads files itself, so a path is the whole
handoff and is the same thing you would have typed. `send_images_as_paste: false` sends everything
the old way.

What is on screen is for you; what goes down the wire is for Claude Code, and the moment those are
the same string one of them is being made worse to suit the other.

An image off the clipboard has no path yet, so one is written under
`~/Library/Caches/com.tsunamiworks.clawdline/drops/` and that path is inserted. Those files are the only
thing this leaves behind, so the most recent few are kept and the rest are removed.

## The notch

This one is play, and it says so in the source. It tells you nothing the menu bar mark does not —
it is the same reading, wearing a costume.

<div align="center">
<img src="assets/island.gif" width="820" alt="A menu bar and the notch cut into it, nothing else: the shape grows sideways out of the hole — first the mascot on its own while one session runs, then a count beside it when three do, then a task name and an accent dot when a session starts waiting, and last a green dot and the mascot dancing when a long job finishes.">
</div>

Your mascot lives in the menu bar band beside the camera housing. It leans out while something is
running — **how hard it looks like it is working is how much you have running** — names the session
that wants you when one does, and dances when a long job finishes.

**When nothing is running it is still there, asleep.** Just the character, breathing slowly with its
eyes shut: no ear, no name, no number. That is the state your machine is in for most of the day, so
it is built to be forgotten rather than read — and when work starts it stretches, and gets on with
it.

- **Click the character** and the bar opens, already pointed at the session it was talking about.
- **Click the words** and you land in that terminal tab.
- **When the number stands for more than one session** it offers a menu rather than guessing, with
  a way through to the whole list.

Nothing is ever covered except menu bar space: the shape sits in the menu bar's own band and grows
sideways, because the notch is a hole with a camera behind it and pixels drawn there are drawn on
the back of a camera. On a display without a notch it becomes a pill under the menu bar, on
whichever screen your pointer is on — and there it does not sleep. A pill is fine for the minute a
job takes and quite another thing parked over your menu bar all day, so a screen with no camera
housing behaves exactly as it did before: it shows up when there is something to say and goes away
again.

```jsonc
{ "notch": false }   // and none of it is created — no window, no observer, nothing drawn
```

## Browsing mascots

<div align="center">
<img src="assets/picker-live.gif" width="620" alt="The mascot picker: the arrow keys walk the list and the character on the bar changes with them, so you pick by looking.">
</div>

<kbd>⌘</kbd><kbd>M</kbd> lists every pack you have. Arrow keys **preview as you move** — the
character on the bar changes while the list is still open, so you pick by looking rather than by
reading names. <kbd>⌘</kbd><kbd>1</kbd>–<kbd>⌘</kbd><kbd>9</kbd> jumps straight to one, and the menu
bar ✳ has the same list.

Two ship with the app. [**gallery.md**](gallery.md) is where more get posted, and
[**mascots.md**](mascots.md) is the format — including `clawdline://snapshot`, which renders a frame
of any routine to a PNG so an agent drawing one can see what it drew.

<div align="center">
<img src="assets/dance.gif" width="420" alt="clawd">
<img src="assets/mochi-dance.gif" width="420" alt="mochi">
</div>

### Operations language and trace coverage

The hosted operations sidebar includes the same browser UI language control as Settings.
The choice is shared across the console and operations pages on that origin, independent of
the machine's agent/voice language. A selected language reloads the page; automatic selection
uses the browser's preferred supported language. English and Taiwan Traditional Chinese use
the same shipped catalogs.

A single-operation trace does not infer missing records from producer sequence jumps: the
producer assigns sequences across all operations. Source-wide coverage remains the authority
for stored sequence gaps.

The hosted main Console shows an Admin dashboard link in its own **Administrator** sidebar group, after Manage, only after
the cookie session explicitly reports `operations_access: true`. Missing/false values and session
revocation hide it. The link opens `/admin/health` directly, including on mobile. Local-only
Consoles do not show it; operations endpoints independently recheck the superuser binding.


## Prompt suggestions in the message box

The composer keeps suggestions separate from its persisted text draft. Its existing
placeholder layer draws the suggestion without increasing the editor height; only Space or Tab
in a genuinely empty editor inserts it through the normal editor operation. The send path remains
separate. The keyboard and native beforeinput handlers exclude input-method composition, modified
shortcuts and nonempty drafts. The input's accessible label stays stable, with an English or
Traditional Chinese completion instruction in its description.

The initial read renews the existing bounded screen lease. tmux pipe signals drive later reads;
only a native suggestion change wakes Cloud publication immediately, using a fresh authenticated
Session row instead of waiting for the five-second snapshot tick. Text travels in the encrypted
full s/ row, never the content-free ss/ feed. The Cloud reader joins it only to the matching live
execution. Process start, conversation and watch identity fence captures; stale native versions
cannot replace newer ones. A temporary disconnect hides the reading, while an accepted or
dismissed native ID stays dismissed if it is replayed.

The terminal adapter requires the lowest complete native composer frame and SGR dim evidence.
A focused Claude 2.1.314 reverses its first glyph and dims the rest; an accepted draft loses the
dim attribute. Loopback-provider captures cover these native transitions without a paid request.
No-color captures, ellipsis-truncated suggestions, unframed choices and ambiguous multiline input
are withheld. This adapter does not attach to the SDK event stream of an already-running TUI,
and it does not claim suggestions for plain iTerm2 or Remote Control workers. Generation latency
belongs to Claude; native-ready-to-render latency must be measured separately from it.

Generated suggestions use the same composer with their own source and completed-turn identity.
Settings → Session → Suggested next messages is a per-machine opt-in for Codex and the owned
Gemini and Grok Sessions. The Host recognizes a successful native turn, then a visible, empty
composer requests that exact turn with the current execution and an operate grant. A regular screen read and the
Session list perform no inference. The model receives up to 4 KiB of the latest user message and
final reply as quoted JSON. The existing ephemeral, tool-less Codex runner uses GPT-6 Luna at low
effort under the signed-in Codex account for all three assistants. Gemini and Grok use the
accepted user entry and assistant text recorded by the owned ACP host at a successful native
`end_turn`. Replayed history, interrupted prompts and native background turns do not offer
suggestions.

The Host allows up to two invocations at a time, with a 12-second model deadline and one attempt
per retained turn. A turn stays eligible for five minutes. The Host verifies the native completion
and process again before publishing a result. Turning off the switch cancels pending jobs and
clears held text. Exhausted Codex quota, other generation failures and empty predictions leave
the composer with its ordinary placeholder. The same turn is not retried. Local events
carry only an invalidation. Cloud can read the result on the encrypted, execution-scoped Session
content path or the rich Session row.
