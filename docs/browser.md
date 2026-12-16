# Browser use through the Clawdline Chrome extension

Agents (Claude Code, Codex, Gemini, Grok) use the selected Chrome profile through one path that Clawdline
owns, so every assistant gets the same commands, the person can watch and take over, and every
action is recorded. The design canvas and the person's decisions are recorded on the board item
"Chrome extension integration"; the measurements behind them are in
`docs/experiments/chrome-extension-probe-2026-11-12.md`.

## The path

```
clawdline browser <op>          an agent, machine token, from a live Session
        │  POST /v1/browser/commands
        ▼
daemon  internal/app/browserbridge  (tab ownership, takeover, stop, audit)
        ▲  POST /v1/browser/host/poll   (long poll, 25 s)
        │  POST /v1/browser/host/results
clawdline browser-host          started by Chrome through native messaging
        │  stdin/stdout, 4-byte length + JSON
        ▼
extension/chrome                chrome.debugger (CDP 1.3) in a separate "Clawdline" window
```

**Why native messaging and a long poll.** The daemon never accepts a WebSocket
(`internal/adapters/cloud/websocket.go` explains why), and an extension cannot read the machine
token. Chrome starts the host only for the extension id named in the host manifest's
`allowed_origins`, so no other program can pose as the extension, and the extension holds no
secret and opens no network connection. Measured on 2026-11-12: Chromium reads the host manifest
from `<user-data-dir>/NativeMessagingHosts/`, so registering it touches only that profile, and the
host inherits Chrome's environment.

`clawdline browser install-host --extension-id <id> --chrome-dir <user-data-dir>` writes that
manifest and a launcher (`<CLAWDLINE_NEXT_DIR>/browser-host.sh`, or `browser-host-user-chrome.sh`
with `--mode user_chrome`) that pins this daemon's directory
and port. `clawdline browser launch` and the console's setup guide write it for Clawdline's own
Chromium (below). The launcher runs the stable `<CLAWDLINE_NEXT_DIR>/bin/clawdline` when it
exists, because the daemon's own executable lives in a versioned release directory an update
replaces; otherwise it runs the binary that wrote it.

## Commands

`open <url>`, `tabs`, `read`, `click <label>` or `click --x N --y N`, `type <text>` or `type --stdin`,
`key <name>`, `fill`, `copy`, `cut`, `paste`, `select`, `check`, `wait`, `upload`, `scroll <down|up>`, `viewport <mobile|desktop>`, `screenshot [--out FILE]`,
`close [--tab N]`, `release`, `stop`, `audit [--limit N]` (default 50), `status`, and for setup
`prepare`, `launch` and `install-host`. `--browser <mode>` chooses an automatically allowed browser
for an action, and `--explicit` with it honours the person's explicit request for this Session
(`cmd/clawdline/browser.go`, `browserUsage`).

- `open` creates the Session's tab in the agent window; later commands go to the Session's
  current tab unless `--tab` names another tab in the conversation.
- `read` returns the page text (up to 200 KiB) and up to 300 visible elements with their labels;
  `click` takes one of those labels. Both bounds are enforced in the extension's worker
  (`TEXT_LIMIT`, `ELEMENT_LIMIT` in `extension/chrome/worker.js`), not in the capacity register.
- `type` uses `Input.insertText`, so Chinese and other scripts need no input method.
- `type --stdin` reads the text from standard input, for a Secret Handoff:
  `clawdline secret run <note> -- clawdline browser type --stdin`. It reads at most
  `browser.stdin_text_bytes` (16 KiB, `internal/domain/capacity/register_browser.go`).

### Edit a draft or fill a form

- Use the exact field label and, if it repeats, the enclosing accessible name shown as
  `within` in `read`. For example, `clawdline browser fill --within "Second draft" --label "Message body" --text "Reply"`.
  A duplicate exact label refuses the edit or click. An empty `--text ''` clears the field.
- `key SelectAll`, `Clear`, `Copy`, `Cut`, `Undo` and `Redo` act on the active editable
  control or a supplied label. Command and Ctrl editing aliases are accepted. `copy` and `cut`
  return the visible selection as text, with a 16 KiB limit. `copy --label` can also read a
  visible text element. Paste takes explicit text, and none of these operations accesses the
  system clipboard. Password, card and one-time-code fields do not return copied text.
- Check `value.verified` for the resulting field, then use `wait "Draft saved"` or
  `wait --label <element>` to check the site's actual confirmation. The wait is read-only
  and returns `matched: false` if the condition did not appear within the normal page-load
  window. A field update alone does not establish that a draft was saved.
- `select --label <field> <option>` chooses one native dropdown option by its visible label.
  `check --label <field> <true|false>` sets a checkbox, radio or switch and returns its
  observed state. A radio is deselected by choosing another radio in the group.
- `upload --label <field> <file>` attaches only the named file. The CLI reads its bytes
  under its own filesystem permissions. The command carries one filename and base64 data
  under the existing 64 KiB command-argument budget (a file fits below 48 KiB). The extension
  fills the file input and reports the bytes attached. Wait for the page's upload receipt
  separately. Tool responses and the browser audit carry no attachment contents.
- The Chrome extension advertises `editing: "1"` starting in 0.5.4. Update older connected
  profiles before using these operations. The viewer's Tools menu exposes selection, clearing,
  undo and redo while the person controls a compatible tab.

## Tabs opened by a website or shared by the person

On Chrome extension 0.6.0 or newer, the conversation's open tab gets a blue
Chrome group named **Clawdline · <tab number>**. If a site opens an HTTP or
HTTPS tab into that group, Clawdline gives the conversation access to it and
follows it when it came from the current tab. This includes links using
`target="_blank" rel="noopener"`. The Chrome panel follows the current tab,
and a Bot can also find it with `browser_status`. Terminal Sessions use
`clawdline browser tabs` and `--tab N`.

To share a tab that is already open, drag it into the conversation's blue
group in that same Chrome profile. Its existing page and form state stay in
place. To withdraw access, remove the tab from the group. Sharing and
withdrawal enter the browser audit. A Session's `release --tab N` withdraws
access and leaves the page open, and `close` refuses tabs shared through the
group. When the original tab leaves the group, its members lose their share.
The extension checks the Chrome group independently before any shared-tab
command. Other conversations cannot list or operate on those tabs.

Group sharing applies to ordinary conversations. Execution-owned routine and
work-review tabs continue to use their existing automatic cleanup.

## What the bridge enforces

| Situation | Refusal |
|---|---|
| `browser_enabled` is off (the default) | `browser_disabled` |
| No host has polled in 60 s | `browser_extension_missing`; the agent continues another way |
| Another Session's tab | `browser_tab_other_session` |
| The person has taken the tab over | `browser_person_controlling`; no command, screenshot or read reaches the tab |
| The person, or an agent, pressed stop | `browser_stopped`; only a person may resume |
| 32 commands already waiting | `browser_queue_full` |
| No answer in 30 s | `browser_timeout`; the command may or may not have run |

Every command, refused or not, is an audit row: time, Session, op, tab, URL, site, the element
pressed, and the length of text typed. All typing is private: no typed text, URL, target or
post-input thumbnail is retained for that action, including ordinary text fields. Chrome can
change focus or field type between inspection and insertion, and opaque frames and closed shadow
roots cannot be classified reliably. This deliberately uses the same private result for every
input instead of letting a stale focus snapshot authorize plaintext audit. The daemon applies
the same rule when an older worker still reports a non-password field. Takeover and hand-back
are rows too. The audit
is `<CLAWDLINE_NEXT_DIR>/browser-audit.jsonl` (mode 0600): 2,000 rows are kept, the file is
rewritten to them when it reaches twice that, and the route reports how many were pruned and
whether the last write to disk failed.

When `browser_notify_new_site` is on, the first successful action of a Session on a site
(registrable domain) sends one notification through the agent-notification path.

For a Bot's tab the owner is a Bot conversation (`bot-…`), not a Session. The daemon finds the
current stored Bot whose conversation and forget epoch derive that owner
(`projectassistanthost.Host.BrowserOwnerBot`) and words the notice with the Bot's name
(`browser.bot_new_site.title`/`.body`, English and Taiwan Traditional Chinese), cut to 40
characters so the title stays within the 80-character limit. Such a notice never names or lands
on a terminal Session. When no current Bot derives the owner (deleted, forgotten, another
conversation), nothing is sent rather than guessing. The push still lands on the console's front
page: the broker's notification path carries only a Session as its destination, so opening that
Bot's chat directly needs a Bot destination in `push.go` and the console (see "Not done").

## The live panel

The Session's ⋯ menu has **Chrome tab** (`web/console/src/session/BrowserPanel.tsx`). It reads
`/v1/browser/status` to find the Session's tab and asks `POST /v1/browser/person` for a screenshot
about once a second while it is open and the page visible, because Chrome stops streaming a tab
that is covered, minimized or behind another tab. **Take over** (`POST /v1/browser/control`) stops
the agent's commands to that tab; only then does a tap on the picture become a click at the same
point of the page, and the text box, Tab, Enter, Delete and scroll reach it. What the person types
is not recorded. **Hand back** returns the tab to the agent. Closing the Chrome panel to return
to the Session conversation also hands its controlled tabs back and leaves them open. If opening
a tab or taking over is still in progress, the panel waits for the result before checking control.
If handback cannot be confirmed, the conversation shows an error.

The everyday keys sit in the panel's bottom row (2026-11-14): keyboard, Tab, Enter, scroll up and
scroll down, each taking the tab over first like a tap. **More** holds the new-site notification
switch and recent actions. In the text box Enter sends and Shift+Enter starts a new line; an input
method's confirming Enter never sends. A short screen hides the one-line control status, which the
Take over or Hand back button and the frame already show.

When the extension is not connected, or browser use is off, the panel shows one card with one main
action. Setup happens only on the computer, so through Cloud the main action is **Remind me when
I'm back at the computer** (`POST /v1/browser/reminder`) and the setup steps are secondary; on the
computer the main action opens the setup guide.

On machines advertising `person_navigate` in browser status and connected to extension 0.5.0 or newer, after takeover the address bar also accepts a new HTTP or HTTPS address. A bare host gains `https://`; Enter or **Go to address** navigates the same owned tab and leaves it taken over. Invalid schemes are refused in both the panel and daemon. The draft survives screenshot refreshes and is cleared when the person hands back or switches Session/profile/tab. This uses the existing encrypted `chrome-tab-input` word with `op: "navigate"`, and the person's address is not recorded in the activity audit.

**The person can open a Session tab** (2026-11-14). A Session without a tab shows an address field;
the console accepts only http and https, adds `https://` to a bare host and refuses other schemes
before sending. `POST /v1/browser/open {conversation, url}` (a device that may send; an agent's
machine token is refused; the Session must be live) runs the same open as an agent's command in the
Chrome the Session already chose or, otherwise, the first Chrome in priority order whose extension
is connected. Opening a tab is the person's explicit choice, so the automatic switches (which govern
only the agent's own selection) do not apply. An explicit grant follows the person's new tab:
on a machine whose agents try native tools first, the agent continues in that Chrome after hand
back. Agent native tools have no tab to open. `GET /v1/browser/status?conversation=` reports that
Chrome as `person_open` ("" when none is connected), and the panel offers the address field
whenever it is set, even while the Session's own selection is native tools. The tab belongs to the
Session and starts taken over by the person, so the agent's commands to it answer
`browser_person_controlling` until **Hand back** or the person closes the Chrome panel. The emergency stop applies as to an agent's
open. The audit row is the person's (`person: true`); its site counts as seen for
the Session but sends no new-site notification, since the person chose it.

**Phone layout and reload** (2026-11-14, extension 0.3.0). A tab the person opens from a
phone-sized console (at most 700 px wide) is opened with `layout: "mobile"`: the extension starts
it on a blank page, applies the phone viewport and user agent, then loads the address, so a site
that picks its layout on the server sends its phone page from the first request. An older
extension ignores the field and the panel switches the layout once the tab appears. Switching the
layout now reloads the page when it changes, because the user agent reaches the server only with a
new request; choosing the current layout does not reload. The toolbar's reload button sends the
person-only `reload` op (`chrome-tab-input` through Cloud) after taking the tab over; with an
extension older than 0.3.0 the button stays disabled and says the extension needs updating.
Loaded unpacked extensions do not update themselves (see the update boundary below).

Through Clawdline Cloud the panel uses the same routes as words of
`internal/domain/cloudvocab/vocabulary.json`, each end-to-end encrypted like every other word and
run on the machine as the viewer's device (`local.device`), so a phone needs read access to look
and send access to take over and act:

| Word | Kind | Local route |
|---|---|---|
| `chrome-tab-status` | read | `GET /v1/browser/status` |
| `chrome-tab-screenshot` | read | `GET /v1/browser/screenshot?tab=N&quality=Q` (asked at quality 45 through the relay) |
| `chrome-tab-input` | command | `POST /v1/browser/person` (click, type, key, scroll) |
| `chrome-tab-control` | command | `POST /v1/browser/control` |
| `chrome-tab-open` | command | `POST /v1/browser/open` (the person opens a Session tab) |
| `chrome-setup` | read | `GET /v1/browser/setup` |
| `chrome-launch` | command | `POST /v1/browser/launch` |
| `chrome-prepare` | command | `POST /v1/browser/prepare` (own extension files only) |
| `chrome-tab-activity` | read | `GET /v1/browser/activity` (the panel's recent actions with pictures) |
| `chrome-tab-mute` | command | `POST /v1/browser/mute` (one Session's new-site notification) |
| `chrome-remind` | command | `POST /v1/browser/reminder` (a setup reminder in the Session) |

## A Bot's tabs in the person's view

A Bot (project assistant) is not a terminal Session. Its own turn drives the browser through its
owned MCP tools under an owner the Host derives (`docs/project-assistants-browser.md`). From API
level 74 the person's routes can name that Bot instead of a Session. This is backend status only:
`BrowserPanel` still needs a Session row and does not yet pass a Bot target (see "Not done" below).

**Target.** `bot_id` together with the Bot's current `conversation` (its `conversation_id`), on
`GET /v1/browser/status`, `GET /v1/browser/activity`, `GET /v1/browser/audit`,
`GET /v1/browser/screenshot`, `POST /v1/browser/control`, `POST /v1/browser/person`,
`POST /v1/browser/open` and `POST /v1/browser/mute`. The machine is the daemon's own; there is no
`machine_id`. Through Cloud the same `chrome-*` words carry the same two fields; a Bot without its
conversation, a client-supplied owner or any other unknown field is refused by the decoder.

**Resolution.** `projectassistanthost.Host.BrowserTarget` reads the person's authority through the
same callback the Bot routes use (device gate, Cloud viewer grant, pairing) and checks it as the
Bot Service checks a read or a send. The feature must be interactive. It then reads the stored Bot
and its memory frontier (one row each, never a conversation export), requires the expected
conversation, and returns `BrowserOwner(fence, forgotten_through)`. A client never supplies the
owner. A machine token cannot name a Bot. A Bot hidden from the list stays reachable, as its chat
does, so its person can still take over or close its tabs.

**Authority per route.** status, activity, audit and screenshot need a device that may read and a
Bot read. control, person input, open and mute need a device that may send and a Bot write, so a
read-only device or a read-only Cloud grant can look but not act. `POST /v1/browser/person` with
`op: "screenshot"` is a read.

**Admission.** Every Bot-targeted tab action goes through `Profiles.PersonDoFor`,
`SetPersonControlFor`, `PersonOpenFor` or `SetMutedFor` with a `PersonTarget{Owner, Admit}`. Under
the selector fence, immediately before admission, `Admit` re-resolves the Bot and requires the same
owner. The Bridge then compares the tab's owner with `Owner` under its own lock, with the effect,
and again when a person's command answers, so a tab forgotten while its picture travels returns
`browser_tab_other_session`. Reads (status, activity, audit, screenshot) re-resolve once more
before the response is written. A forget, revoked device or grant, disabled feature, deleted Bot or
changed conversation between the first resolution and these checks refuses the request. No SQL or
service lock is held during browser I/O. The Host reads run under the selector fence, and no host
wait does.

**Scope.** A Bot target reaches only tabs whose owner is its derived owner, in the profile that
owner selected: another Bot's, a Session's, an unowned isolated tab and an old forget epoch's tab
answer `browser_tab_other_session` (or `browser_wrong_mode` for a tab no profile owns). A request
that names no Bot cannot see or act on a Bot's tabs: untargeted status hides Bot-owned tabs and
mutes, untargeted audit leaves Bot rows out (`AuditFilter.Exclude`), screenshot, person and control
on a Bot-owned tab answer `browser_tab_other_session`, and a Session conversation spelled
`bot-…` is a bad request. Stop, takeover epochs, `browser_take_over_first`, timeouts and the
no-replay rule are the engine's unchanged rules.

**Refusals.** A target that fails resolution answers in the Bot routes' own error shape
(`{"contract_version":"project-assistants.v1","error":{"code":"pa_…","field":"…"}}`):
`pa_invalid` 400, `pa_scope_denied`/`pa_disabled`/`pa_read_only`/`pa_revoked`/`pa_unpaired` 403,
`pa_not_found` 404, `pa_stale_version` 409 (stale conversation, or a changed owner at admission or
publication). A malformed target (a Bot without a conversation, a conversation without a Bot on a
tab route, or `bot-…` as a Session) is `browser_bad_request` 400. The engine's own refusals keep
their codes. `/v1/browser/commands` still requires a live Session; nothing here is an agent
privilege, and no Bot tool capability reaches the console.

**Status reply.** A targeted status adds `owner` (the derived key, for filtering
`status.tabs[].conversation` and audit rows), `bot_id` and `conversation`; `status.tabs`,
`person_tabs` and `muted` hold only that owner's entries. A console must check `api_level >= 74`
on the source before naming a Bot, because an older daemon ignores the unknown GET fields and would
answer with the machine-wide view.

Tests: `internal/transport/http/browser_bot_target_test.go` (real HTTP gate, Host, SQLite, Profiles
and Bridge with two Bots in two Projects, read-only and sending devices, a Session tab, a scripted
native host, forget, feature off, deletion, and a forget while the host holds a picture),
`internal/app/browserbridge/owned_test.go` (owner scope, failed admission, the fence, a late
picture) and `internal/app/cloudops/browser_mode_test.go` (Cloud shapes).

**Not done.** The console panel for a Bot (`BrowserPanel` with a Bot target, its mounting in the
Bot chat, and the level-74 gate); a tap on a Bot's new-site notice opening that Bot's chat (the
notice names the Bot but its push carries no Bot destination); real Chrome and native Claude Code / Codex acceptance; Cloud acceptance
through a paired phone.

## The Settings block

Settings has its own **Chrome** area under **Tools agents use** ([Settings page](settings-page.md); a tab of
its own from 2026-11-14, before which the block sat at the top of the General tab)
(`web/console/src/pages/settings/BrowserSettingsBlock.tsx`): whether the extension is connected
and which browser it is in, three ordered browsers with independent automatic-selection switches, and `browser_notify_new_site`
(off on a new machine), the emergency stop with its banner and Resume, and a View activity button. The audit is read only while its modal is open,
narrowed by Session, site and day. Closing or leaving Settings aborts pending reads
and stops its polling; opening Settings alone makes no audit request. `GET/POST /v1/browser/settings` reads and writes the ordered `browser_policy`, legacy projections and notification preference; an agent's machine token is refused, and writing needs a device that may send.
`/v1/browser/audit` takes `conversation`, `site` (a registrable domain) and `since` (Unix seconds)
besides `limit`. Through Clawdline Cloud the block uses four more words:

| Word | Kind | Local route |
|---|---|---|
| `chrome-settings` | read | `GET /v1/browser/settings` |
| `chrome-settings-update` | command | `POST /v1/browser/settings` |
| `chrome-stop` | command | `POST /v1/browser/stop` |
| `chrome-audit` | read | `GET /v1/browser/audit` (always with `limit`) |

Each browser is one row (`web/console/src/pages/settings/BrowserPolicyRows.tsx`, which also
holds the **Set up** and update calls and the `extension_version` comparison): a drag handle, its
name, one line of state and its automatic switch.
Dragging the handle lifts the row so it follows the pointer while the rows it passes slide out of
its way; the order changes and saves once on release (reduced motion turns the sliding off). On the
focused handle the up and down arrow keys move a row one place, so no arrow buttons are drawn. Only
a browser that is not connected offers **Set up**, which opens its setup guide; a connected one whose
extension is older than the console needs (0.3.0) shows **Extension needs an update** and opens
the same guide, whose steps load the current files. The panel's reload button does the same with
an older extension instead of failing.

`web/console/src/pages/settings/browser-settings.e2e.ts` exercises the block against a stand-in
daemon at desktop and phone widths, in English and Chinese.

## Clawdline's own Chromium

The phone panel fills the screen and starts at readable CSS-pixel size. **Fit**, **100%** and the
zoom buttons, a two-finger pinch and a drag change only the viewer. A drag or pinch never becomes
a page click, including at a pan boundary. A single tap takes over before clicking and is mapped through the
transformed image to the remote page's CSS coordinates. New screenshots keep that view; rotation
remeasures and clamps it. The single bottom row uses the app's shared `--indicator` safe margin,
not `env()` alone (the page intentionally has no `viewport-fit=cover`), and `--vvh`/`--vvt` keep
it above a raised keyboard. Keys, notifications and recent actions are in **Tools**.

Screenshots include editable rectangles and input kinds, never field values or labels.
The panel keeps one visible native draft editor below the picture. Tapping a page
field selects the remote target and focuses that editor in the same trusted tap;
the person can also touch the editor directly. Screenshots and field geometry do
not own its DOM node. Normal fields use a textarea; password targets use a masked
input. The draft stays local, including Chinese IME composition and Backspace,
until **Send text** inserts it into the selected page field. Enter creates a local
newline; the Tools Enter key acts on the remote page. The existing native-input
byte limit also bounds each submitted draft. The editor remains editable while a
send is pending; a failed or uncertain result restores the submitted text for
inspection without retrying it. Handback and Session/profile/tab changes clear the
draft and invalidate late callbacks.

A local control revision rejects status reads that started before or during a
control change. A delayed pre-takeover snapshot therefore cannot overwrite its
successful receipt and dismiss the keyboard. The editor survives screenshot and
viewport updates, and its input is never disabled merely because a command is in
flight. Physical phone keyboard presentation still needs actual-device acceptance.

**Checking what was sent.** Until 2026-11-13 the worker never read a field back. The person's
own route (never an agent's) now has a `field` command that returns the focused field's kind,
text and selection, up to 16 KiB (`FIELD_LIMIT` in `extension/chrome/worker.js`). A password input, or a field whose `autocomplete` names a
password, one-time code or card, answers only kind `password`; focus inside a closed shadow root
or another frame answers no kind. The result is marked private and carries no picture, and person
commands are not audited, so the text is never recorded; it reaches the person's device only
through the encrypted relay. Send text reads the field before and after inserting: a match shows
"✓ Checked"; a difference shows both texts with **Replace the field with my text** (`type` with
`replace`, which selects the whole field first) and **Keep the page's text**. It is never
corrected unasked. When a tapped field already holds text, a strip offers **Edit this**, which
puts that text in the draft so Send replaces the whole field; the strip is hidden below 500 px of
height. A secret field, an unknown focus or contenteditable shows only "✓ Sent".

After takeover, **Mobile site** changes this tab to a 390 × 720 mobile viewport, mobile user agent
and touch emulation; **Desktop site** clears those overrides. An agent can request the same with
`clawdline browser viewport mobile` or `desktop`, subject to the existing ownership, stop and
takeover fences. The switch reloads the current page after applying its viewport, touch mode and browser identity, including mobile Client Hints. This lets server-selected layouts and viewport metadata follow the selected mode; unsent form input is discarded by the reload. The panel uses a custom, keyboard-accessible choice menu rather than a native select.
Under that emulation the page lays out at 390 × 720 whatever the real view is, but Chrome can still
map dispatched mouse coordinates through a scale: tab zoom multiplies them, and an emulated size
larger than the actual view is fitted into it. No CDP metric reports that scale, so before each phone
click or scroll the worker moves the mouse to a known point, reads where the page saw it, and divides
the target by the measured ratio. On 2026-11-13 the tester's agent view measured 195 × 360: every
pictured tap reached twice its position, the field never focused, and Send text was refused.
Changing layout does not guarantee that a site has a mobile design. The encrypted Cloud person-input route carries the same command.

`clawdline browser launch [--browser PATH]` needs nothing installed into the person's Chrome. It
writes the extension carried in the binary (`extension/embed.go`) to the stable folder
`<CLAWDLINE_NEXT_DIR>/chrome-extension` (`StableExtensionDir`, see "Updating the extension" below), registers the native messaging host inside
`<CLAWDLINE_NEXT_DIR>/chrome-profile`, and starts Chromium (`CLAWDLINE_CHROMIUM`, else the newest
Playwright browser, including its newer Chrome for Testing layouts) on that profile with the extension loaded. Installed revisions are compared numerically. Sign-ins made there stay in that
profile and are separate from the person's Chrome. It passes `--use-mock-keychain`, so its cookies
are not protected by the macOS keychain; it is meant for sites the person chooses to sign in to
there. It also passes `--disable-backgrounding-occluded-windows`, `--disable-renderer-backgrounding`
and `--disable-background-timer-throttling`: on 2026-11-13, with the display asleep and the system
awake, the tester's pages turned hidden and every phone screenshot timed out after 30 s, so the
panel showed black; relaunched with these switches the page stayed visible and screenshots kept
answering. The display-sleep setting itself stays the person's. The logic is `internal/adapters/browserlaunch`, which the daemon calls too.

Chrome can keep an unpacked extension's installed service worker across a full browser restart,
even after its files and manifest version changed. The stable folder keeps one path and one
extension identity, so `Launch` instead clears the test profile's registered service workers once
per release (`forgetStaleServiceWorkers`, below); do not treat a connected old worker as proof that
new browser commands are available.

## The setup guide

`web/console/src/session/BrowserSetup.tsx` opens from the Chrome panel's **Set up the browser**
button when the selected profile is not ready. Each browser row also opens its profile-specific instructions.
Any other screen opens it with `openBrowserSetup()` or the `clawdline-open-browser-setup` window
event. Its four steps: what browser use is for; **Open Clawdline's Chrome**
(`POST /v1/browser/launch`, a person who may send), after which it reads `GET /v1/browser/setup`
every 2 s and moves on by itself once the extension connects; signing in inside that Chrome; two
switches, both on, for isolated automatic selection and `browser_notify_new_site`, written only when the
person presses Finish. A completion summary follows the four steps.

`GET /v1/browser/setup` answers whether a Chromium was found and where, the profile directory,
whether a Chromium holds it (`SingletonLock`), whether the extension is connected, and both
settings. Without a Chromium the launch is refused with `browser_chromium_missing` and the guide
shows `npx playwright install chromium` to copy. After 30 s without a connection it lists the
likely causes and keeps waiting. Launching while Clawdline's Chrome is already open opens one more
window in it.

## What a new Session is told

When a valid ordered browser policy is configured (even with all automatic switches off), or legacy `browser_enabled` is on, as a new Claude Code, Codex, Gemini or Grok Session or child starts,
`workflow.BrowserUseInstructions()` (`internal/domain/workflow/browser_use.go`) is appended to its
launch text, the same way the optional space-saving image review is: Claude's
`--append-system-prompt`, Codex's `developer_instructions`, and the first-input context of Gemini
and Grok (`internal/app/owned_context.go`). The choice is frozen as `browser_use` in the sealed
workflow snapshot (schema 2; the digest covers it, schema 1 refuses it), so a resumed Session keeps
what it was told and turning the setting on or off reaches only executions started afterwards.
The text grants nothing: normal selection obeys automatic switches; an actual explicit request may select a ready browser for this Session without changing them. Emergency stop and setup requirements remain enforced. The same
rules are `clawdline guide browser`, and the transparency page lists them as `browser-use`.

See [Local files handed to a browser tab](browser-file-transfer.md) for the upload handoff and its permission boundary.

## Testing

`TestBrowserBridgeEndToEnd` (internal/daemon/browser) drives a real Chromium through the whole
path when `CLAWDLINE_BROWSER_E2E_BIN` and `CLAWDLINE_BROWSER_E2E_CHROMIUM` are set. Branded Chrome
ignores `--load-extension`, so it needs Chromium. It uses a temporary profile and a test server,
never the person's daemon or Chrome. `web/console/src/session/browser-panel.e2e.ts` exercises the
panel, and `browser-install.e2e.ts` the setup guide, against a stand-in daemon at desktop and phone
widths, in English and Chinese. `internal/adapters/browserlaunch` is tested with a shell script
standing in for Chromium.

`node --test web/console/tools/browser-worker.test.mjs` exercises the real worker with a local native-port
substitute. Setting `CLAWDLINE_BROWSER_E2E_CHROMIUM` also runs that worker inside a fresh Chrome
for Testing profile with actual `chrome.debugger` input. Synthetic fixtures cover ordinary text,
passwords, nested and closed shadow roots, same-origin and opaque frames, and a focus switch
between inspection and insertion. The native transport is substituted in this narrow regression;
the full bridge test remains responsible for audit-to-disk acceptance.

## Transcript actions and takeover Notes

The transcript interleaves meaningful page changes with conversation turns. Reads, screenshots,
release, close and control bookkeeping stay in the full activity audit without filling the
conversation. The transcript reads stored audit
rows and thumbnails, without requesting new page frames. Secret input and failed actions remain
visible as steps without a picture; neither secret text nor a secret-field screenshot is retained.
Clicking a captured picture opens the shared image lightbox, with zoom, touch controls and
focus returned to the picture when it closes. The preview keeps that action's captured image.
The audit survives a restart; recent pictures are memory-only and bounded separately. A successfully saved emergency
stop also survives a restart. A failed control-state write returns `browser_state_write_failed`,
keeps agent access paused and shows a retry warning. A failed request is not a durable receipt;
keep the daemon running and retry saving the stop before restarting. Taking over removes queued agent input. A control revision rejects
late replies across takeover/hand-back or stop/resume, so old page text and frames never reach
the agent after a control change. An operation already sent to Chromium may have executed before
the takeover; refusing its reply does not establish that it was undone.

An agent that needs sign-in, CAPTCHA or a consequential confirmation creates a Note with
`kind: "browser"` and the usual title, summary, action and reason. Its **Take over** button opens
the target Session's live panel. Opening the panel does not grant control: the person presses
**Take over** there before input is sent. The agent waits for hand-back. Notes never send browser
input or accept a consequential action themselves.

From the phone, **Remind me when I return to the computer** stores a browser Note in the same
Session through `chrome-remind`. Its receipt is idempotent, it starts no browser and changes no
settings. The Note remains available on this computer until the person handles it.

The first connection uses Chrome native messaging's extension-id allowlist instead of a second
console approval dialog. Opening the setup guide alone changes no settings. Its fourth step
starts with both switches checked; only **Finish** writes the two narrow browser settings.


Hand-back also withdraws queued person mutations and rejects late input replies across control
changes; already dispatched CDP actions may have executed. Sensitive type actions retain only
character count and a closed refusal code: URL, target, error prose and thumbnail are omitted.
Page element labels never fall back to editable field values. This does not claim a hostile page
cannot echo a secret into later page content; subsequent explicitly requested reads and pictures
still show the page. This delivery does not install into a person's usual Chrome profile; its optional connection guide is available separately. Acceptance on this machine uses a dedicated profile.

### Reusing and closing tabs

In extension 0.6.1, each Session or Bot can have up to five live or unsettled
agent opens in a Chrome profile. The worker checks what Chrome still has before
opening a tab, so a tab closed in Chrome immediately frees a slot. Tabs kept
open with `release` still count if this worker opened them. A person's manual
sharing and opening remain available. Execution-scoped tabs have the same
per-owner ceiling and keep their own automatic cleanup.

Use `clawdline browser navigate --tab N <url>` (Bots: `browser_command` with
`op: "navigate"`) to go to a different HTTP or HTTPS address in an owned tab.
If the worker reports `browser_tab_limit`, reuse a tab or close one you have
finished using. Agents using the Clawdline Chrome channel need extension 0.6.1
for persistent opens and navigation.

`clawdline browser close [--tab N]` closes only a tab owned by the calling
Session, and refuses while the person controls it. `release` relinquishes
ownership and leaves the page open. A late response from a closed tab cannot
restore its ownership or return old page data.

Settings → Chrome controls only the Clawdline
channel. Disabling it cancels queued agent commands and viewer input, and invalidates in-flight
results, including across a later off/on cycle. An operation already dispatched
to Chrome may have run; the setting cannot undo it. Agents' native browser tools
are unaffected. Re-enabling the channel does not clear an emergency stop.

Visible page addresses retain the complete hostname, including subdomains and
`www`. New-site notifications continue to group by registrable domain.

A close reserves its owned tab before dispatch. Takeover and further agent
commands return `browser_tab_closing` until the host confirms success or failure.
The reservation is persisted and survives a timeout or restart; a timeout is not
proof that Chrome did nothing. A late host answer settles it. Turning off browser
use cancels commands still queued, but a close already sent may finish; its tab
cannot be acknowledged as taken over in the meantime. No control receipt promises
to undo an already dispatched browser operation.

## Browser priority and Session choice

`browser_policy` is a closed object with `order` (exactly `native`, `isolated`, and `user_chrome`, each once) and `automatic` (one boolean per browser). Native means the Agent's own tools; the daemon cannot determine or execute them. Isolated uses the dedicated Chromium or Chrome for Testing. User Chrome uses the person's usual profile after separate extension/native-host connection consent.

Without a policy, migrate only the prior selected Chrome into automatic use, first in the order, with native tools also allowed. Never opt an unselected usual Chrome in. Invalid policy fails closed. A new policy stores raw legacy `browser_mode=native` and `browser_enabled=false` so older daemons cannot misinterpret the new permission model. Current readers receive derived projections. Legacy selection writes are refused once an ordered policy is saved. Both narrow and full settings entrypoints validate the same policy and require real host readiness before newly enabling a Chrome. Preparing files is not connection evidence.

`clawdline browser open --browser isolated --explicit <url>` honors the person's actual explicit request for this Session even when automatic selection is off, without changing machine settings. Without `--explicit`, named choices obey automatic switches. Unnamed new choices skip disconnected Chrome before admission; native availability is checked by the Agent. A remembered choice never falls through after possibly executing an action. An explicit request for an unready browser is refused, not substituted. All choices still obey emergency stop, takeover, and pending-operation fences.

Two independent bridges retain profile-specific tabs, control, close receipts, audit and host binding. The original files remain in their original persisted profile. The other profile uses `browser-profiles/<mode>`. The selector file retains the primary profile and emergency stop. Upgrade copies an explicit legacy grant only to an existing tab with the same owner and profile, then removes the old `selected` records. An explicit selection without an open tab lasts in the running Session, and an execution-scoped selection follows the execution context.

The concurrent tab limit defaults to 16 across both Chrome profiles. Change it in Settings → Chrome, including through the Cloud console. Status shows the machine-wide open count, limit and whether an open can be admitted. A pending open reserves capacity until its outcome is known. Lowering the limit leaves existing tabs open and blocks further opens until there is room. The five-tab limit per Session or Bot also applies.

Policy writes change future automatic selection, not an admitted command, person control, or another Session's choice. Session changes share an admission fence with Agent and person actions. A person-controlled page cannot be replaced even by a new `open` from the same Session. Switching profiles waits for all admitted operations and uncertain close reservations. Equal tab IDs are separate namespaces; status names the conversation, and viewer operations carry `browser_mode`. Host results carry that mode; old results without one are acknowledged only when their ID unambiguously belongs to a channel. Ordinary destructive commands are never replayed to settle an uncertain receipt. Execution-owned Bot tabs have an idempotent cleanup command that resolves the original open identity, including after a daemon restart.

The user-Chrome setup is deliberately separate from choosing the setting:

```sh
clawdline browser prepare --mode user_chrome
```

The guide’s Prepare current extension button calls `POST /v1/browser/prepare`
(`chrome-prepare` through Cloud). This requires a sending person device, rejects
machine tokens, and accepts no filesystem path. It does not depend on automatic selection. It
returns the canonical extension folder, its ID, a connection command, and on
macOS a shell-quoted `open` command. The folder picker also supports
Command-Shift-G and pasting that path. The Terminal command above uses the same
preparation operation. Neither route registers a host or starts Chrome.

Preparation only writes the content-addressed extension folder inside Clawdline's state
directory and prints its extension ID and a connection command. The person loads
that folder with Load unpacked at `chrome://extensions`, then runs the printed
`install-host --mode user_chrome --extension-id ...` command and reloads the
extension. A nonstandard user-data directory can be named with `--chrome-dir`.
These installation steps are not performed by this delivery. Dedicated launch
continues to register only its own profile. Do not substitute a launch of the
person's usual Chrome for the separate connection flow.

Cloud carries the viewer Session and mode, ordered policy with all independent switches, profile-specific setup reads and responsive
layout through the encrypted chrome-* words. Folder preparation adds the
write-gated `chrome-prepare` word. Tests use temporary profiles and native-host manifests; a test labelled
user_chrome does not establish installation into the person's real Chrome.

Viewer action callbacks, frames and keyboard lifetime are scoped by Session, mode and tab, so profiles reusing a tab number cannot reuse an old callback or image. Selection write failures pause new access; a failed emergency stop can be retried after storage recovery without resuming. Unknown startup state is never overwritten by that recovery path.

Setup transport readiness does not grant browser access. Close result receipts survive
service and host restarts without replaying the destructive operation. The protocol,
limits, failure boundaries and regression fixtures are described in
[browser setup and close result recovery](browser-reliability.md).


### Updating the extension (2026-11-14)

Chrome reads an unpacked extension's files when it starts. On Chrome for Testing 158, headless
and headed, `chrome.runtime.reload()` left Clawdline unavailable both when loaded with
`--load-extension` and when installed with CDP `Extensions.loadUnpacked`, even with unchanged files.
On 2026-12-01, Chrome 158.0.8127.88 reloaded a CDP-installed fixture into its new worker with
Developer mode on. Turning Developer mode off left the old worker enabled, but then self-reload
disabled it. A connected worker therefore cannot tell the daemon that reloading is safe. Clawdline
leaves the person's extension running and asks them to reload it through Chrome. The dedicated
test browser can still restart itself:

- **One stable folder.** Both Chromes load `<state>/chrome-extension`
  (`browserlaunch.StableExtensionDir`). Its path never changes, so neither does the unpacked
  extension's ID or the native host it was registered with. `WriteStableExtension` writes a
  complete new payload beside it and swaps it in with renames, keeping the previous release once
  at `.chrome-extension-previous`; a folder already holding this build is left alone. The daemon
  does this at start (`StartBrowserUpkeep`), and the guide's prepare does it on demand.
- **The marker.** Only the stable folder carries `clawdline-folder.json`. Extension 0.4.0 reads it
  and reports `folder: "stable"` (or `"revision"` for an older one-off folder) in its hello; the
  status route also reports the build's `extension_version`.
- **The usual Chrome** applies a new release from the reload arrow on Clawdline in
  `chrome://extensions` with Developer mode on. Settings → Chrome shows the update and the reload
  instructions, including
  when opened through Cloud. Scheduled opens on a connected worker without scoped-tab support
  return `browser_extension_reload_required`. When the connected stable-folder worker is behind,
  the host poll also carries the update state. Worker 0.5.3 and later show a toolbar badge and
  instructions in the extension popup while keeping the connection active. Whether a plain Chrome restart is enough is not
  established: Chrome kept an older registered service worker across restarts in the test
  profile (below), and a Load-unpacked install could not be restarted in the test harness. A Chrome still on an older one-off folder shows **Switch to
  self-updating** instead: the same guide, with removing the old extension, loading the stable
  folder and running Connect once (the ID changes once, with the path).
- **The test Chrome** is relaunched by the daemon when it runs another release, once per release,
  and only when its channel is quiet: nothing queued or in flight, no tab taken over by the person,
  no close awaiting a receipt, and no recorded action for two minutes. Before deciding, it asks the extension which tabs its agent window still has and forgets the rest (`ForgetClosedTabs`), so a takeover of a tab an earlier restart already closed does not block it. Closing it closes only its
  own tabs, which the bridge then forgets. The settings row says it restarts by itself when idle.
- **The guide** lists the real steps (open `chrome://extensions`, Developer mode, Load unpacked with
  Command-Shift-G on a Mac and the stable path, then **Connect**). Connect is
  `POST /v1/browser/connect` (2026-11-16): it registers the usual Chrome's native host for the
  stable folder's ID, the guide's form of `clawdline browser install-host --mode user_chrome`. The
  person's press is the consent; an agent's machine token is refused, and Clawdline Cloud does not
  carry it, so a phone is told to press it on the computer. and follows the
  status every two seconds until Chrome runs the current release.

**Chrome keeps registered service workers.** On 2026-11-15 the test Chrome reported manifest
0.4.1 from the stable folder while running a months-old `worker.js` that an older Clawdline had
registered from the same path; restarts and version changes did not replace it. So:

- `Launch` clears the test profile's `Default/Service Worker` once per extension release
  (`forgetStaleServiceWorkers`, recorded in the profile), before Chrome starts;
- the worker's hello reports `WORKER_VERSION`, the version of its own code (a test keeps it equal
  to the manifest), so a stale worker cannot claim the new release.

### Extension update boundary

The application carries its current extension, and both Chromes load it from the one stable
folder described above. Preparation (`PrepareUserChrome`) makes that folder hold this build:
`WriteStableExtension` leaves a folder already holding it alone, and otherwise writes a complete
payload beside it and swaps it in with renames, keeping only the previous release at
`.chrome-extension-previous`, so Chrome never reads a half-written folder. A preparation receipt
establishes file readiness, not a running worker version.

The usual Chrome is never reloaded by Clawdline: a new release is applied by the person (the reload
arrow, or **Switch to self-updating** for an older one-off folder, as above). The test Chrome is
relaunched by the daemon when idle (`StartBrowserUpkeep`, a two-minute quiet period in
`internal/transport/http/browser_upkeep.go`), and `Launch` clears its stale service workers once per
release. A worker's hello reports its own `WORKER_VERSION`, so success is the new worker's
handshake, not newer files on disk. Dedicated and usual Chrome require separate consent and
receipts.
