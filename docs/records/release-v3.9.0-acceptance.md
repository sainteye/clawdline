# Release v3.9.0 acceptance

Published on 2026-12-17 at 13:59:38 UTC. The released source
`b0be2984a46d62dae96cb1067302d7d08b873c04` adds the v3.9.0 release notes,
bilingual transparency review (`99303be02`), a concurrent Bot attempt start
retry fix (`2206cc4bc`), and a shared-reader idle assertion fix
(`b0be2984a`) to dev commit `d5cea88727041a70ba85d5eb447223373ea36b14`.
[Public release](https://github.com/sainteye/clawdline/releases/tag/v3.9.0)

## Checks and approval

The local integration gate and release-mode transparency check passed on
each commit leading to the release (`99303be02`, `2206cc4bc`, `b0be2984a`).
Earlier Linux and macOS CI runs caught two real test/runtime races that were
fixed and landed before the release run (`2206cc4bc` and `b0be2984a`).

The [publishing run](https://github.com/sainteye/clawdline/actions/runs/50052217445)
passed all four complete CI jobs, both Linux tmux jobs, and the build,
signing, and draft job (after retrying transient GitHub hosted `macos-latest`
runner queue timeouts). Chrome approved the `release` environment using
**Review deployments** and **Approve and deploy**. GitHub recorded the
approval.

## Signed delivery and DMG smoke

- Manifest SHA-256
  `537a256a0a127ffcc2c73ad06e7f037e37df38011c86feae875bed6f462e2466`.
- Apple Silicon DMG SHA-256
  `7c39980f1c362ee45b63a2a398fd6e26adaab648f43dd138b0fae4590836b27d`
  (`87,730,588` bytes).

Both `tools/release/gate.sh v3.9.0` (dry run) and
`tools/release/gate.sh v3.9.0 --publish` verified provenance for all 16
assets, archive hashes and SBOMs, Developer ID team `83D62P566Q` signatures,
hardened runtime, notarization, stapled tickets, Gatekeeper, the DMG
payload, and the release privacy scans (1,235 release files and 256 DMG
files clean).

The release-mode DMG smoke test (`tools/release/dmg-install-smoke.sh --mode release`)
ran from a disposable Applications directory against the published
`Clawdline-v3.9.0-macos-arm64.dmg`. All 7 checks passed (`accepted: true`,
`cleanup: true`, shell revision
`fc03766eebcff617a160d20945c3df41e791390de33d9d05cafa8ffc94b44687`).
Because `internal/adapters/install/`, `internal/adapters/release/`,
`internal/app/update/`, and `shell/darwin/` had no changes between `v3.8.1`
and `b0be2984a`, the separate launchd rollback drill was not rerun.

## This machine

`clawdline update --apply --version v3.9.0` switched this machine from dev
install `v3.8.1-dev.d5cea88` to the published stable release `v3.9.0`
(`b0be2984a46d62dae96cb1067302d7d08b873c04`) and reported
`apply.state: "healthy"`, `install_kind: "release"`, `channel: "stable"`,
and `state: "current"`. `/v1/health` returned `version: "v3.9.0"`, `GET /`
returned HTTP 200, `clawdline --version` printed `v3.9.0`, and existing
Sessions remained present. No `/Applications/Clawdline.app` bundle was
installed on this machine.

## Hosted Console

Cloudflare Pages deployment `afd906ff` serves release commit
`b0be2984a46d62dae96cb1067302d7d08b873c04`. `tools/wait-hosted-console.sh`
verified `BUILD.json`, `assets/main-x2mE4ij0.js` (`CloudGate` production
declaration), both stylesheets, and all nine catalogs (English and Taiwan
Traditional Chinese at 100%).

## Website

Cloudflare Pages deployment `d6699b8e` serves website commit
`0d4a41279415f95da99316fd88f360fb5bde86d9`. `scripts/deploy-marketing.py`
passed all 82 public route, locale asset, redirect, 404, and
`/.clawdline-release.json` checks after verifying `app.clawdline.com`.
Direct HTTP checks confirmed that `https://clawdline.com/`,
`https://clawdline.com/docs/install/`, and
`https://clawdline.com/_docs-locales/zh-TW/docs/install/` link to
`Clawdline-v3.9.0-macos-arm64.dmg` with zero `v3.8.1` mentions, the DMG URL
responds with HTTP 200 (`87,730,588` bytes), and `/docs/transparency/`
imports 77 transparency entries from `v3.9.0`. The `/install.sh` redirect
serves commit `773e04fc70bdb88d864dc2d4e125946e9f0e29a5` with SHA-256
`65fd5f2d4aa57e4ece0799089ab5f6c7caf59c40da16e9a13b3b31df0e46b78f`, matching
`b0be2984a:install.sh` byte for byte.
