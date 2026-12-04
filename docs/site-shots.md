# The website's feature pictures

clawdline.com shows real console scenes. Three of them, on a phone, are its feature gallery. They are the console as it is built,
photographed against a stand-in daemon that serves one small invented story, so a reader who has
never seen Clawdline can follow them:

1. An Agent rebuilding a shop's checkout asks whether to ship it now, with two suggested replies.
2. The person queues the next fix for that Session — the Pay button is cut off on iPhone — with a
   screenshot attached.
3. The Board item for the checkout shows the stage it is in and the Session doing it.

The blog's posts use five more, from two other invented stories in the same file:

4. `todo-screenshot` — a Session refactoring a trip planner's storage gets a bug the person reports
   from the phone: the add-to-do dialog with the words typed and a screenshot attached, the problem
   circled in red in the picture itself. A saved to-do shows its picture only as a filename, so
   the dialog is where the circle can be seen; its thumbnail is 44 points wide, which is why the
   invented screenshot is a tight square crop.
5. `session-message` — a message from the Session running the sync tests, as the conversation
   draws a `clawdline.message`: it found a connection problem, opened a Board item and asks this
   Session to take it.
6. `ask-person` — the Session waiting on its terminal's own menu: take that item now, after the
   current work, or not at all.
7. `squad-list` — the Session list with a coordinating Session in the architect role and three
   child Sessions nested under it by their dispatched tasks, each showing its built-in role.
8. `review-notice` — the coordinator's conversation when the code review child finishes: the
   completion notice, then the coordinator's own reply with the review's verdict. The notice
   carries no verdict of its own; the verdict is in the child's result, which the coordinator
   reads and reports.

The story lives in `STORIES` in `web/console/src/session/site-shots.ts`, written separately in
English and Taiwan Traditional Chinese, so neither language's pictures read as a translation. It
used to be the e2e fixtures' own sample content ("Bravo is still working", `/tmp/fixture`, a
"Manager Session"), translated string by string; that content exists to test edge cases, and in a
picture it read as noise. The ordinary e2e fixtures no longer know the website exists.

## Recapturing

```sh
tools/site-shots.sh <website checkout>/marketing/marketing-claude/public [group ...]
```

The argument is the website's `public/` directory. Each picture is written at the path and under
the name the website already uses (`features/attention-note-en.png`,
`blog/bugs-from-the-phone/ask-person.zh-TW.png`, `docs/first-session/zh-tw-step-3.png`, …), which
are listed once, per scene and language, in `SITE_FILES` in `web/console/src/session/site-shots.ts`.
With no group every scene is retaken; naming groups retakes only theirs.

The script builds the console through `tools/heavy.sh`, deletes the pictures it is about to write,
then runs every `web/console/src/session/site-shots*.e2e.ts` once per language, each in its own
headless Chrome started in that language. It exits 1 when a test fails or any expected picture is
missing, and prints how many it wrote otherwise. Without `SITE_SHOTS` the tests skip.

| Group | Scene file and fixture | Pictures (both languages) | Size |
|---|---|---|---|
| `console` | `site-shots.e2e.ts`, a stand-in daemon serving `STORY` | `features/{attention-note,session-todo,board-item}-*.png`, `blog/bugs-from-the-phone/{todo-screenshot,session-message,ask-person}.*.png`, `blog/refactor-with-an-agent-squad/{squad-list,review-notice}.*.png` | 390 × 844 phone at 2× (780 × 1688), numbered callouts |
| `bots` | `site-shots-bots.e2e.ts`, the Bots window's own synthetic fixture (`src/project-assistants/fixtures.ts`) bundled with esbuild, arranged with `BOTS_STORY` | `bots/bots-mention-routine-*.jpg`, `bots/bots-phone-mention-routine-*.jpg` | 1440 × 900 at 2× (2880 × 1800); phone 390 wide, top 750 CSS pixels (780 × 1500); JPEG quality 82 |
| `cloud` | `site-shots-cloud.e2e.ts`, a stand-in daemon and the macOS app's local pairing bridge (`window.webkit.messageHandlers.clawdlinePairLocal`) answering for an invented machine; `site-shots-copilot.e2e.ts`, the voice film's story, voices and Realtime stand-in (`tools/copilot-demo`) | `docs/cloud/{en,zh-tw}-{connect,pair-qr}.png`, `docs/cloud/{en,zh-tw}-copilot-{call,bubble,send}.png` | `connect` 909 × 730 and `pair-qr` 909 × 1290: a 454.5 × 365 (645) CSS-pixel clip of the Remote area's pairing column at 2×; `copilot-bubble` and `copilot-send` 1600 × 900 at 1×; `copilot-call` the call sheet alone at 2× (960 × 1600) |
| `pairing` | `site-shots-cloud.e2e.ts`, the same stand-in and bridge (the machine not yet connected for `connect`), and an invented push subscription for this browser | `images/docs/pairing/v213/{connect,settings,notifications}-{en,zh-Hant}.jpg`, `images/docs/pairing/remote-20261029/settings-{en,zh-Hant}.jpg` | at 1×: `connect` 400 wide, `settings` 338 wide and `notifications` 318 wide, each as tall as its card; `remote-20261029/settings` the whole page in a 1200 × 1450 window |
| `setup` | `site-shots-setup.e2e.ts`: the wizard pages are `src/setup/capture.tsx` (the real wizard components with sample data; the page `web/console/setup-capture.html` loads it under `npm run dev`) bundled with esbuild; `entry` is the built console against a stand-in daemon for a new machine | `images/docs/setup/app/wizard-{app,browser,phone-apple,phone-android}-{en,zh-Hant}.png`, `images/docs/setup/app/entry-{en,zh-Hant}.png` | wizard pages 680 × 600 at 2× (1360 × 1200); `entry` 1280 × 673 at 2× (2560 × 1346) |
| `blog` | `site-shots-blog.e2e.ts`: the built console against a stand-in daemon with invented Sessions | `blog/what-clawdline-is/session-states.{en,zh-TW}.png`, `blog/heavy-work-callback/callback-{waiting,finished}.zh-TW.png` (that post is Chinese only, so its English run takes nothing) | `session-states` 516 wide at 2× (1032 × 616); `callback-waiting` 780 × 240; `callback-finished` 764 × 370 |
| `blog` | `site-shots-charter.e2e.ts`: the Bots window with an invented charter, `web/console/tools/fixtures/site-charter.tsx`, bundled with esbuild | `blog/what-bots-are-for/charter-history.{en,zh-TW}.jpg`, `blog/what-bots-are-for/charter-v30-workflow.{en,zh-TW}.jpg` | the history list scaled to 960 wide (960 × 1404 / 1240); the workflow card scaled to 1444 wide (1444 × 1046 / 1140) |
| `first-session` | `site-shots-first-session.e2e.ts`, a stand-in daemon with an invented `~/code/demo-app` | `docs/first-session/{en,zh-tw}-step-{1..5}.png` | steps 1–4: 1600 × 1025 window at 1×; step 5: the conversation pane narrowed to 800 CSS pixels, at 2× (1600 × 1336) |

Scenes:

- `squad-list` — the stand-in answers `/v1/provider-quotas` with invented readings, so the footer
  shows two quota percentages instead of "Quota could not be read."
- `bots-mention-routine` — the project assistant's "Morning CI digest" routine, whose instructions
  mention `@Code review`. The routine dialog offers **Webhook** beside **Schedule** only when the
  source reports routine events *and* can create a hook (`routineHook`); the fixture has neither,
  so the capture adds both, the hook refusing if it were ever called. Nothing reaches a daemon:
  the fixture server refuses every `/v1` request.
- `first-session-1` … `-5` — today's first run: "Add a Project first"; the Add Project dialog on the
  invented folder; the start dialog with that Project (no role row: it appears on its own after a
  few starts); the new Session before its first message; and its first reply. The console's own
  first-run tour is marked seen because the guide walks the steps itself.

- `cloud-connect`, `cloud-pair-qr` — Settings › Remote access and pairing as the macOS app shows
  it: this machine connected to the account, the pairing methods unfolded, and then the QR. The
  bridge answers an invitation whose link is
  `https://app.clawdline.com/pair#invitation=example-not-a-real-invitation&secret=example-pairs-nothing-…`,
  which pairs nothing; the wall clock is fixed so the countdown reads the same on every run. The
  old card titled "Connect this machine to Cloud" (with "Allow paired devices to operate this
  machine") survives only in the native settings window, which the console no longer draws.
- `cloud-copilot-call`, `-bubble`, `-send` — a scripted call: the sheet after the overview, the
  bubble while the copilot tells Search rebuild's story, and Release 2.4 after the copilot
  answered its question. Two things differ from the film's recorder, and the capture adapts
  rather than changing it: the console now waits for `session.updated` to name the tools it
  asked for (the stand-in answers twelve unnamed ones, so the capture echoes the names), and a
  Session waiting on its own menu refuses a typed message (`session_asking`), so the copilot
  presses "Fix first" with `answer_session_question` instead of sending a sentence. Each row
  carries its last reply as a kept summary, or the sheet's tool history shows "No data
  available", which the capture refuses.

- `pairing-connect`, `pairing-settings`, `pairing-notifications`, `pairing-remote-settings` — the
  machine's side of pairing: the card that connects this computer to the account (its button now
  reads "Sign in with GitHub", not "Connect this machine"), the pairing block with "Paste a
  pairing code" unfolded, the Notifications page with this browser subscribed (the capture plants
  a remembered device id and an invented subscription; the switch and "Send a test" follow from
  them), and the whole Remote area with the QR drawn. The window is narrowed until the card is
  as wide as the old picture's, so its words wrap the same way. The guide's three browser-side
  pictures (`browser-code`, `fingerprints`, `scan`) are app.clawdline.com's own pairing dialogs:
  they need the hosted console build and a signed-in Cloud account, which no fixture here
  provides, so they have no capture.

- `setup-wizard-*` — the wizard's app, browser and phone pages; the QR carries
  `SAMPLE_PAIRING_LINK`, which pairs nothing, and the wall clock is fixed. The app page now reads
  "Sign in to Clawdline App" with "Sign in with GitHub" and a third step "Enable this app", where
  the old picture read "Connect your account", "Connect with GitHub" and "Pair the Mac app".
- `setup-entry` — a new machine (no Project, Cloud off) with the header's "Setup 0/3" chip. The
  wizard opens by itself on such a machine, so the capture closes it first; the stand-in says
  this browser is the machine's owner (`local_owner`), which the chip requires. The old picture
  showed the list still loading and a warning that a pass did not finish; this one shows the
  empty machine's "Add a Project first".

- `blog-session-states` — three rows: a Claude Code Session waiting on a menu, a Codex Session
  working, and a Codex Session whose turn was reported. The old picture showed each row's folder,
  terminal and a Child badge; the current list shows "tmux" and the time instead, and the third
  row now reads "Turn reported" where it read "Delivered; review or integration may remain".
- `blog-callback-waiting` / `blog-callback-finished` — a Session whose Go tests are out with a
  heavy-work callback, then the callback's "Task finished" notice. The row no longer shows the
  "main session · 2" badge or the "?" mark the old picture had; the reply is shorter so it fits
  one line at the old width.

- `blog-charter-history` / `blog-charter-workflow` — a five-Bot team (Xavia the lead, Atlas, Lens,
  Fuse, Beacon) whose charter's versions 29–32 record a change of structure, and the workflow
  that structure draws. Saving the workflow makes version 33, so the history picture starts at
  version 32 with version 30 selected, as the old one did. The history panel and the workflow
  card are narrower than the old pictures, so each is captured at the device scale that makes it
  the old width; the words are larger than before. Dates are the fixture's (12/18–12/21), not
  11/28.

### What makes a capture fail

`capture()` in `site-shots-harness.ts` fails the scene, and so the script, when:

- any visible text contains a loading or error line from the built catalog
  (`dist/catalogs/<lang>.json`, keys ending in `Loading`, `ReadUnavailable`, `LoadFailed`,
  `Unreachable` and the like, plus `next.quotaUnavailable`: `badStateTexts` in `site-shots.ts`);
  with the quota route removed, `squad-list` fails on "Quota could not be read.";
- the page's language is not the picture's;
- a scene's own wait never reaches its state (a dialog, a folded list, the quota reading).

### Chrome's own controls

Headless Chrome on macOS draws `<input type=time>` in the system's languages whatever `--lang` says,
so the English Bots picture showed `上午09:00`. The harness passes `-AppleLanguages (en-US)` or
`(zh-TW)` on the command line, which Cocoa reads; Chrome also opens that argument as its first page,
so it replaces `about:blank` there.

### Not covered yet

These website pictures still have no capture here: `docs/voice-copilot/{en,zh-tw}-call.png`, `voice/` (frames of the voice films),
`images/docs/pairing/v213/{browser-code,fingerprints,scan}-*` (the hosted console's own dialogs), `blog/what-bots-are-for/bot-requests.*` (a Bot chat's request list; no fixture tells that story yet). The four voice films
need `tools/copilot-demo.sh` and the recording-only presentation adapter `docs/copilot-demo.md`
mentions, which is not in this repository.

## The callouts

Each picture marks what to notice with a hairline outline at the real element's box and a small
number at its corner; the rest of the screen is lightly shaded. The picture carries no legend:
the website's gallery (`marketing/marketing-claude/src/components/ScreenshotGallery.astro` in the
website repository) names each number under the picture and in its lightbox, in the words of
`SITE_CALLOUTS`. A change to one is a change to both, in both languages.

## Before publishing

Look at every picture the run wrote. A fold caught mid-animation, a callout around nothing, a name cut short
in the header, or a label in the wrong language is a capture to fix here, not a picture to
publish.

## The GitHub README recording

The two `docs/assets/cloud-sessions-demo-*.gif` files record the real React console with
sample data supplied by a stand-in daemon. They keep the original multi-machine Session list
and detail components. A continuous capture runs throughout opening the waiting Session,
expanding its to-dos, and sending a request to make the New project button larger. The actual
Send button reaches the stand-in daemon and the console displays its sent receipt.

The attached image is a browser-rendered dashboard design from
`docs/assets/dashboard-preview.html`, in English or Taiwan Traditional Chinese via
`?lang=en` or `?lang=zh-Hant`. Its 720 × 240 shape keeps it short inside the console's normal
image tile. The recording never opens the full-screen image viewer.

Capture the console at 390 × 844 CSS pixels, device scale 2, approximately ten frames per
second. Keep capturing during the actions and retain each frame's elapsed time when encoding
the GIF. Neither README embeds the recording any more: both open with
`docs/assets/readme-overview-{en,zh-Hant}.png` (`docs/share-images.md`). Do not replace the console
with drawn screens, title cards or a slide sequence.
