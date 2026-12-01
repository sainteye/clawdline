# Release v3.4.0 acceptance

Published on 2026-12-01 at 11:00:59 UTC from
`e16a32c8fcd3b0a94252890720cd964d44b5648e`. The installed Dev build before the
switch was `v3.3.0-dev.8eec90b`.

## Release commit

The transparency review listed 4 changed copy keys since `bc53d5e37` and found
three behaviours with no card text: the Lead's `manage_project_memory`, Lead
Board items from a decision card naming a Project, and `dispatch_work` closing a
landed work Session. `e984839b5` added them to the lead-controls and
work-message cards in both languages, refreshed the receipt (375 sources) and
added the release notes. `e07105034` fixed `carry.test.ts`, which still expected
355 carried words after `refusal-stats` made 356.

The first Release run failed in the console job:
[Release workflow 46618933276](https://github.com/sainteye/clawdline/actions/runs/46618933276).
`check-effects` refused an asynchronous effect in the new `BotProjectPicker.tsx`
and a second effect in `BotCreate.tsx`. The local commit gate had not run the web
check for those files. `e16a32c8f` moved the catalog read onto `useRead` and the
sheet focus onto a callback ref. `npm run check`, the bundle and `npm test`
(4,014 pass) were green. `bot-create.e2e.mjs` passed in Chromium and WebKit in
both languages. The `bots.e2e.mjs` Project picker run passed all 8 cases,
including explicit registration and re-selection.

## Approval and publication

The second run's CI passed all four jobs. The Linux arm64 tmux build first failed
downloading `utf8proc-2.10.0.tar.gz` (HTTP 618 upstream) and passed when rerun.
The operator approved the `release` environment in Chrome under **Review
deployments** with **Approve and deploy**. GitHub recorded `approved release` and
an empty pending list. The run created a 16-asset draft at the release commit.
[Release workflow 46622717829](https://github.com/sainteye/clawdline/actions/runs/46622717829)

The draft and publication gates both passed. They verified the signed manifest,
archives, SBOMs, provenance, Developer ID signatures, notarization, Gatekeeper,
DMG delivery evidence, and privacy scans (1,000 files clean). The public latest
manifest matched the draft byte for byte, and the tag points at the signed
commit. [Public release](https://github.com/sainteye/clawdline/releases/tag/v3.4.0)

- Manifest SHA-256 `29c4639949db4a6279d4c57105e2d51454020fc9e51e1ffb90463d51c43c2c4f`.
- DMG SHA-256 `ab2eaaf9feb718e71646094553c0504c25bb06e7ed93ccb528a871354773576b`.
- App archive SHA-256 `e7b9f7eb8fc89c9a6cc933cafab2e0755985167774e1270a34c6edc23bb7c63d`.
- darwin arm64 archive SHA-256 `31d0c5b7c9f8166d0d2dbd85513e657283115393cdf1a86979da818129e86443`.

The release-mode test installed the downloaded public DMG. It passed bundle
layout and version, Apple trust, the disposable Applications copy, bundled daemon
identity, and health with console HTTP 200 and the matching BUILD stamp.
`accepted: true` and `cleanup: true`.

## Update and recovery transition

Since v3.3.0, the updater waits for an in-flight Bot turn before it restarts, and
it logs that wait. Executable identity and service registration are unchanged.
The v3.3.0 → v3.4.0 update runs v3.3.0's published updater, whose path the
v3.3.0 record accepted. The fixture drill (`CLAWDLINE_TEST_LAUNCHD_RECOVERY=1
... -run '^TestLaunchdUpdateRecovery$'`) passed on the candidate for legacy and
named previous jobs, together with the Bot restart wait tests.

Not covered: a signed-archive drill from v3.3.0 to the v3.4.0 draft; an injected
bootstrap failure or interrupted supervisor in a signed run; a second update from
v3.4.0; fresh-account macOS permissions; physical phones.

## Update to the public release

`clawdline update --apply --version v3.4.0` moved `v3.3.0-dev.8eec90b` to the
public release (the Dev updater, which includes the new Bot wait) and reported
`healthy`. The daemon reported API 138 and v3.4.0, `GET /` returned 200, and the
installed BUILD named `e16a32c8f` and v3.4.0. All 8 Session IDs present before
the switch remained. The App was staged for the next launch.

Three minutes later another Session dev-installed `v3.4.0-dev.ea81c5c`, a newer
main. At the person's choice, `clawdline update --apply --version v3.4.0 --force`
returned the machine to the public release: `healthy`, v3.4.0, `GET /` 200,
BUILD `e16a32c8f`, and all 8 Session IDs present before that switch remained.

## Hosted console and website

The hosted console was built from the release commit (`npm run build:cloud`,
stamp `e16a32c8f`), but the deploy callback's ancestry check refused it:
another Session had already deployed `ea81c5cc6`, a descendant of the release
commit. `tools/wait-hosted-console.sh e16a32c8f` then passed against production:
the complete production declaration, both stamp-named stylesheets as CSS, and
all nine catalogs (English and Taiwan Traditional Chinese complete).

Website Pages deployment `7f76547f` serves Cloud source
`145b4b6090ab5e5c918a2fcc50f92dc55f9487f1`. It points `release.json` at the
v3.4.0 DMG and imports the transparency page from v3.4.0 (76 entries). All the
script's post-deploy route checks passed. The English and Taiwan Traditional
Chinese homepages and installation guides link to the v3.4.0 DMG, and GitHub
serves it. The official installer still redirects to the reviewed pin
`773e04fc`. Its public bytes match the repository script (SHA-256 prefix
`65fd5f2d4aa57e4e`), and `install.sh` and the release keys did not change since
v3.3.0.
