# Release v3.7.0 acceptance

Published on 2026-12-08 at 03:33:51 UTC from
`aa2f3e4f658fd6e3c0a8a3617ae59054a602b181`. The source was the running
Dev commit `19e440fd7537a163e3937636c697fc919374b365` with release notes,
bilingual transparency copy and receipt, and test-only fixes.
[Public release](https://github.com/sainteye/clawdline/releases/tag/v3.7.0)

## Checks and approval

- [First Release run](https://github.com/sainteye/clawdline/actions/runs/47970501644)
  failed on the guide route inventory and the scripted Bot flow, with an
  additional timing failure in the memory card test on Linux. The guide
  check now uses the operation manifest and the daemon separately verifies
  its registered routes against that manifest. The Bot fixture reads the
  current request after the quoted chat history. The memory card test waits
  until the unrelated message reaches the Bot before it presses Save.
- [Second Release run](https://github.com/sainteye/clawdline/actions/runs/47972188589)
  passed Linux and failed the macOS scripted browser close/read overlap.
  The host now holds the close result through the concurrent read. Two
  local console carrier checks also wait for the actual carrier callback.
- [Publishing run](https://github.com/sainteye/clawdline/actions/runs/47973630661)
  passed complete CI, both Linux tmux jobs, and the signing job. The
  `release` environment was approved from Chrome through **Review deployments**
  and **Approve and deploy**.

The transparency review checked the bilingual explanations and refreshed
394 source fingerprints. The related Bot copy now describes the shared reply
language and retained unstarted exchanges.

## Public assets and update recovery

The draft and publication gates verified 16 assets, including the signed
manifest, the archive hashes and SBOMs, provenance, Developer ID signatures,
notarization, Gatekeeper, the DMG payload, and both privacy scans.

- Manifest SHA-256
  `65a1a1b64e940dc3a1f555c1a5572aa7dc4750c21683002ffd08f1bea7ef07cc`.
- Apple Silicon DMG SHA-256
  `56b6ef3dd9f9b455f79b9c84573dc7c6365bf55d51e786a87e59fbcba28de579`.

The public latest manifest, signature and DMG matched the checked draft
byte for byte. The public DMG passed release-mode installation into a
disposable Applications directory, including Apple trust, the bundled
daemon identity, health, HTTP 200 and matching BUILD. The smoke result
recorded `accepted: true` and `cleanup: true`.

The native launchd fixture verified a failed first bootstrap and recovery
from an unloaded job. A separate drill used the signed v3.6.0 darwin arm64
archive and its actual update supervisor with the signed v3.7.0 candidate.
Both legacy and named LaunchAgents reached v3.7.0 with HTTP 200 and the
candidate BUILD stamp. Deliberately serving the wrong candidate BUILD on
the named path produced `health_timeout` and restored the v3.6.0 daemon,
HTTP 200 and its BUILD. The isolated signed drill covered local service and
console recovery. The real Cloud check was performed after the machine update.

## This machine

The version-specific signed updater moved `v3.5.0-dev.19e440f` to v3.7.0.
The daemon reported API 146, the console answered HTTP 200, and the served BUILD
named the exact release. All three existing Sessions were still visible.
The native App automatically switched to 3.7.0. Its three executables
matched the signed archive byte for byte and the installed bundle passed
strict code-signature verification.

## Hosted console

Cloudflare Pages deployment `f46067ab` serves the release commit. The hosted
check verified the served main bundle's CloudGate branch and production
configuration, both stylesheets, and all nine advertised catalogs. English
and Taiwan Traditional Chinese are complete. The paired Chrome fleet
page showed all three local Sessions. It also displayed a scheduled-work
refresh warning, so this check covers Session visibility and served assets.

## Website

Cloudflare Pages deployment `669fc75f` serves website commit
`9b2861ec24969c1d5f4df9683a18aa35a6878985`. Its 83 production route checks
passed. Both the English and Taiwan Traditional Chinese homepages and
installation guides link to the public v3.7.0 Apple Silicon DMG. The
transparency page imports the 77-entry catalog from the signed product
release. The installer redirect points to reviewed commit `773e04fc`; its
public bytes match the reviewed script
(SHA-256 `65fd5f2d4aa57e4ece0799089ab5f6c7caf59c40da16e9a13b3b31df0e46b78f`).
The homepage, hosted console, API and relay passed live health probes.
