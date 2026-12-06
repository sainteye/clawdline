# Release v3.6.0 acceptance

Published on 2026-12-06 at 03:45:49 UTC from
`6e504c69c73fb699ba57507f373d23c0bec94304`. The source is the
`646330bc33fb56f6828c10d08c6a1822f28045ce` Dev build with release notes, the
refreshed transparency receipt, and one test-fixture change.
[Public release](https://github.com/sainteye/clawdline/releases/tag/v3.6.0)

## Transparency review

The pending list named the sources changed since the v3.5.0 review base. Codex
and Antigravity root launches gained a cross-assistant dispatch rule and a
Bot's direct user turn gained a Discovery state line, so the codex-note,
antigravity-context and persistent-bots cards now describe them in English and
Taiwan Traditional Chinese. The refresh changed 46 of 380 source receipts. The
commit that recorded the review (`586b307dc`) says 74 sources; that figure was
not measured and is wrong.

## CI and approval

- [Run 47598920587](https://github.com/sainteye/clawdline/actions/runs/47598920587)
  failed Go tests on Linux: `TestSettingsRefuseWhatThisMachineCannotDo` built
  a bare Server without the desktop capabilities that the daemon now injects,
  so the settings route refused nothing. A Linux build of the test failed in a
  container before the fix and passed after it. Production wiring was
  unchanged.
- [Publishing run 47600690583](https://github.com/sainteye/clawdline/actions/runs/47600690583)
  passed the complete CI for the release commit, both Linux tmux jobs and the
  signing job. The `release` environment was approved through Chrome's
  **Review deployments** → **Approve and deploy** action.

## Public assets

`tools/release/gate.sh v3.6.0 --publish` passed for 16 assets and published
the release. The gate verified the signed manifest, checksums, SBOMs, build
provenance, Developer ID, notarization, Gatekeeper and DMG packaging, and both
privacy scans were clean. The public latest manifest names v3.6.0 and the
release commit.

- Manifest SHA-256 `5935f80de535f867f4a915dd8d9acc5b507b4ef783993b00a59184ee86661197`.
- Apple Silicon DMG SHA-256 `903af57fb893f9bb9d767bd89787a640041bfa07a6278dab692e63ea80e3ab61`.
- Apple Silicon App archive SHA-256 `dd93674e62bdc252774ea31fbf46c881eacaf94d61a5996d015b5d59ff1ebd56`.

The release-mode smoke downloaded the public DMG and passed installation into
a disposable Applications directory, the bundled daemon identity, health,
console HTTP 200 and the matching BUILD stamp. The harness recorded
`accepted: true` and `cleanup: true`.

## This machine and hosted console

This machine was not moved to v3.6.0. While the release ran, another Session
installed Dev `v3.5.0-dev.aaef39f`, which is newer than the release on main;
the operator chose to keep it. The hosted console was not deployed for this
release and still serves `646330bc3`, whose console code matches the release
apart from transparency copy.

## Website

Marketing Pages deployment `466d1a70` serves website source
`c2fb29a809feff8a4e82032e8e1657c013e73726`. The homepage and installation
guide in English and Taiwan Traditional Chinese link to the published v3.6.0
DMG, and no page still names v3.5.0. The transparency page imports the
v3.6.0 catalog. The deploy's console purchase guard first refused because the
Plan page now lives in a lazy console chunk; the guard was fixed to follow
that chunk. The official installer redirect still uses reviewed commit
`773e04fc`; `install.sh` is unchanged between that commit and the release.
The four public health probes passed after the website deployment.
