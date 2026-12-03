# The Settings page

The console's Settings page (`web/console/src/pages/settings.tsx`) is one page with its own list
of areas. The drawer that opens it is an overlay, so the area list is the only navigation on
screen. Until 2026-12-03 the page was eleven tabs in one row; the areas regroup the same blocks
by what a change reaches, and no block's reads, writes or permissions changed in the move.

## Areas

| Group | Area (`section=`) | What it holds | Before 2026-12-03 |
|---|---|---|---|
| Only this browser | Appearance and notifications (`appearance`) | Usage preferences, interface language, notifications, quota bars, text size, display preferences, assistant icons, transcript order; on a local console also the desktop app's mascot and notch rows, marked as applying to the machine | General; mascot and notch were in This machine |
| This machine | New Sessions (`session`) | Default models, Agent language, automatic naming, iTerm2 integration with the terminal choice, warm shells, Gemini step explanations, tool suggestions | Work, This machine, Session and access |
| | Permissions and checks (`permissions`) | New Codex Session permission, dispatch full permission, Grok full permission, how far a child Session may go, planning and verification gates | Session and access, Dispatch, Work |
| | Dispatch and Bots (`dispatch`) | Dispatch switch, persistent Bots, concurrent children, report back, closing a child after it reports, automatic discovery of other Sessions | Dispatch, Session and access |
| | Board and to-dos (`board`) | Board on/off, taking over to-dos, Bot decision items, issue trackers | Work, Session and access |
| Tools agents use | Chrome (`chrome`) | The browser block | Chrome |
| | Computer control (`computer`) | The computer-control block | Computer control |
| | Voice input (`voice`) | The machine's voice pane; over Cloud, the voice cards | Voice input |
| Connection and upkeep | Remote access and pairing (`remote`) | The machine's remote pane; over Cloud, browser and phone pairing | Remote |
| | Version and updates (`updates`) | The update panel | Status |
| | Advanced (`advanced`) | Doctor, workflow profile, CodeGraph, space-saving images, capacity, the Claude compaction threshold and the configuration file path; for the owner on a local console, dispatch rules | Status, Session and access, Dispatch, Dispatch rules |

The single terminal choice is the one beside iTerm2 integration; the duplicate row the machine
pane drew for the same `terminal` key is no longer shown on this page.

## Addresses

`#page=settings&section=<area>` opens an area. The older `focus=update` and `focus=computer`
addresses still open Version and updates and Computer control. Settings does not write the area
into the address when a person picks one. A plain `#page=settings` opens Appearance and
notifications on a wide screen and the list of areas on a phone.

## Layout

The only-this-browser group has a single area, so the list draws it without a group heading;
the area's own scope badge says that it stays in this browser.

Wider than 720px, the area list sits in a left column and the area fills the rest, with its scope
beside the title. At 720px and narrower the page lists the areas with a one-line description each;
picking one replaces the list with that area and a back control to the list. The phone's own back
gesture is not wired to that control.

Every area uses one type scale (`page.css`): area title 18px, section heading 14px/600, row
label 13.5px/500 and hint 12.5px in the dim colour, whichever block drew the row. The area head
carries the divider under the title, and a section heading has no rule between it and its first
row.

A hidden area keeps its blocks mounted as a hidden tab did; blocks that read on their own are told
whether their area is on screen. The machine's settings rows (`window/rows.tsx`) are mounted only
while their area is shown, as the machine panes were. Area names and descriptions are in the
`settingsNav.*` catalog keys.
