# Release v3.5.0 acceptance

Published on 2026-12-05 at 06:41:10 UTC from
`05fe2a150453338114270c7151bccdb4e4f29b69`. The source is the
`64c1c60b5eeee5da3e8cbcf0150c5b177d7d3bd3` Dev build with release
documentation, the refreshed transparency receipt, and two test-fixture
changes. [Public release](https://github.com/sainteye/clawdline/releases/tag/v3.5.0)

## CI and approval

- [Run 47481498678](https://github.com/sainteye/clawdline/actions/runs/47481498678)
  failed Linux checks for headless driver and Bot provider fixtures, the Bot
  prompt budget, and the Cloud read vocabulary. The run was cancelled after
  those failures were captured.
- [Run 47482616688](https://github.com/sainteye/clawdline/actions/runs/47482616688)
  passed Linux and failed Darwin on a Bot test that could take the wrong
  execution's tools and an inventory test with a fixed wall-time ceiling.
- [Run 47484281365](https://github.com/sainteye/clawdline/actions/runs/47484281365)
  passed Linux and failed Darwin first on a heartbeat test reading before its
  second pass, then on a temporary directory being removed while an
  asynchronous Root opening still wrote to it.
- [Publishing run 47487027480](https://github.com/sainteye/clawdline/actions/runs/47487027480)
  passed the complete CI for the release commit, both Linux tmux jobs and the
  signing job. GitHub records Chrome's **Review deployments** →
  **Approve and deploy** action as approved for the `release` environment.

## Public assets

The draft and publication gates passed for 16 assets. The gates verified the
signed manifest, archive checksums, SBOMs, build provenance, Developer ID,
notarization, Gatekeeper and packaging equivalence. Each privacy scan passed.
The public latest manifest and signature matched the checked draft bytes.

- Manifest SHA-256 `6e30e3debf0e9e7f551f1b3e29ffc9c2f7b9acfed6efbb17c180e1567c3fa500`.
- Apple Silicon DMG SHA-256 `f3c61a9eb7d6dca89d63f3cb72923a0989b89b8e8d33841fb6e59b2b22344ce0`.
- Apple Silicon App archive SHA-256 `350d0d805d1d709d70b0808245926f42f2c9adffbf49977f94a677668302f8a2`.

The release-mode smoke downloaded the public DMG and passed read-only
mounting, Apple trust checks, installation into a disposable Applications
directory, and the bundled daemon's health, console HTTP 200 and exact
BUILD stamp. The harness recorded `accepted: true` and `cleanup: true`.

## This machine and hosted console

The built-in updater applied the signed v3.5.0 release from Dev
`v3.4.0-dev.64c1c60`. It reported `healthy`. The running daemon reports
v3.5.0 at API 145, the local console answered HTTP 200 with the release's
BUILD stamp, and all three Sessions present immediately before the update
remained available. The native app restarted through its updater. Its three
installed executables matched the corresponding members of the signed App
archive byte for byte. Fresh-account and rollback drills were outside the
acceptance run.

Hosted Pages deployment `a29a0727` serves the exact release commit. The
served bundle passed CloudGate and the production declaration checks, both
stamp-named stylesheets were served as CSS, and all nine catalog URLs
passed validation, with complete English and Taiwan Traditional Chinese.

## Website

Marketing Pages deployment `a31a6e44` serves website source
`440c2f62a54f15927f03eb27c05b5ce524188dae`. Its production receipt and
83 route checks passed. Both homepage and installation-guide languages
link to the published v3.5.0 DMG. The official installer redirect still
uses reviewed commit `773e04fc`, whose public script bytes match the
release source and the served script. Its SHA-256 is
`65fd5f2d4aa57e4ece0799089ab5f6c7caf59c40da16e9a13b3b31df0e46b78f`.
The four public health probes passed after the website deployment.
