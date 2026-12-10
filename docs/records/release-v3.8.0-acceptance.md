# Release v3.8.0 acceptance

Published on 2026-12-10 at 10:36:33 UTC from
`5a2dfecc88de53d6f44c24eff3a1280011b8d3d6`. The running Dev started at
`b0a8a914034b314c90d3e125326f2a4694e8e7f8`. The release adds notes, a
reviewed bilingual transparency receipt, and the fixes below.
[Public release](https://github.com/sainteye/clawdline/releases/tag/v3.8.0)

## Checks and approval

- The first run found incorrect Bot scratch path and metadata handling on
  Go 1.25 and a continuation refusal when a queued worker had no assigned
  turn. With both fixes, the four affected case groups passed 12 Linux
  repetitions, and the continuation passed 100 macOS repetitions with
  `GOMAXPROCS=1`. [First run](https://github.com/sainteye/clawdline/actions/runs/48512306420)
- The second run found a test fixture seeding legacy owner data before the
  group reply had committed. Waiting for the worker to finish made 150 Linux
  fixture repetitions pass. The first two runs were canceled after the
  failing Linux results to free the Release queue.
  [Second run](https://github.com/sainteye/clawdline/actions/runs/48514965189)
- Linux and macOS CI, cross-platform checks, the Console suite, both Linux
  tmux builds, and the signing job passed on the exact released commit.
  Chrome's **Review deployments** dialog showed `release` as approved
  after **Approve and deploy**, and the Actions approvals receipt confirmed
  it. [Publishing run](https://github.com/sainteye/clawdline/actions/runs/48517464618)

## Signed assets and recovery

The two local gates verified all 16 assets, including the signed manifest,
archive hashes, SBOMs, attestations, notarization, Gatekeeper and privacy.
The license and notice inside each of the five archives matched the
Apache-2.0 release source.

- Manifest SHA-256
  `a0b39c8d1a4236b3acdbfa3401403195a435eb445bb3f3e1cf0b04eeb66f3b33`.
- Apple Silicon DMG SHA-256
  `2c18a2ca97e046d77dfa96da4fbc020001d8173eafa920ea0c641f7b81c5674d`.

The public latest manifest, its signature, and the public DMG matched the
gated draft byte for byte. The DMG passed release-mode installation in a
disposable Applications directory, including Apple trust, bundled daemon
identity, HTTP 200, matching BUILD, and cleanup. The native LaunchAgent
recovery test used disposable jobs to verify bootstrap recovery and rollback
for both the legacy and named-daemon layouts. The live update below exercised
the successful Dev-to-stable path.

## This machine

The version-specific signed updater installed v3.8.0 and reported healthy.
The running daemon and CLI named the release, the Console answered HTTP 200,
and its BUILD stamp matched the released commit. All four pre-update
Sessions remained present. The native App restarted on v3.8.0, passed strict
code-signature verification, and its three executables matched the signed
App archive byte for byte.

## Hosted console

Cloudflare Pages deployment `19d000ee` serves the released commit. Its
served `CloudGate` configuration, two CSS assets, and all nine locale
catalogs passed verification. English and Taiwan Traditional Chinese had
complete coverage. Chrome loaded the paired Session list and still showed
both machine sections after the local version switch.

## Website

Cloudflare Pages deployment `3ccd07eb` serves website revision
`8a455ec85b3f36466fec93f896733039eb31b10e`. All 83 production route checks
passed. The English and Taiwan Traditional Chinese homepages and install
guides link to the v3.8.0 Apple Silicon DMG, and Chrome showed v3.8.0 on
the public install page. The site imports the 77 transparency entries
from the signed release. The installer redirect keeps verifier commit
`773e04fc70bdb88d864dc2d4e125946e9f0e29a5`. The served script matched it
byte for byte (SHA-256
`65fd5f2d4aa57e4ece0799089ab5f6c7caf59c40da16e9a13b3b31df0e46b78f`).
The homepage, hosted console, API and relay all passed public health probes.
