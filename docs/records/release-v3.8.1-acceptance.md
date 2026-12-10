# Release v3.8.1 acceptance

Published on 2026-12-10 at 18:01:13 UTC. The released source `507602cdb7d4f7b30ab13063bd061f3057b1d590` adds the
release notes and bilingual transparency review to approved main commit
`208dcf13ca474cf23b8ddfe693c107e6ee02cd45`.
[Public release](https://github.com/sainteye/clawdline/releases/tag/v3.8.1)

## Checks and approval

The local integration gate and release-mode transparency check passed.
The first attempt of the [exact-source CI run](https://github.com/sainteye/clawdline/actions/runs/48592849724)
passed all three Linux-hosted jobs. GitHub cancelled the macOS job because
a hosted runner did not pick it up. The macOS-only rerun passed.

The [publishing run](https://github.com/sainteye/clawdline/actions/runs/48600285822)
passed complete CI, both Linux tmux jobs and the build, signing and draft job.
Chrome approved the `release` environment using **Review deployments**
and **Approve and deploy**. GitHub recorded the approval.

## Signed delivery and recovery

- Manifest SHA-256
  `7d18ae021db934dd11b0b04feeb6ce4dc3b0c557a4ee8d42330635014aa36466`.
- Apple Silicon DMG SHA-256
  `e8ccbffafdcf5d8a7854204ce057f789ad210c74deebcc4baffc4b299ed2b999`.

The release-mode DMG smoke test ran from a disposable Applications directory.
It validated Apple trust, the bundled daemon identity, HTTP 200 and the
served BUILD. The test recorded successful acceptance and cleanup.

The native launchd fixture exercised fallback and rollback with both service
layouts. The signed transition drill staged the verified candidate archive
in separate installations and ran the actual v3.8.0 update supervisor.
The legacy and named service paths both reached the v3.8.1 console with the
exact BUILD. A transient bootstrap failure recovered. A persistent candidate
bootstrap failure preserved `supervisor_failed` and restored v3.8.0. On the
named path, launchd restarted an interrupted supervisor, and an intentionally
stale candidate BUILD produced `health_timeout` and restored v3.8.0. Both
rollbacks restored console HTTP 200 and the previous BUILD, and all four
fixtures unloaded their own jobs. The live installation below used the
normal public download and update path.

The draft and publishing gates verified provenance for all 16 assets, archive
hashes and SBOMs, Developer ID signatures, notarization, Gatekeeper, the
DMG payload and the release privacy scans. The public latest manifest,
signature and versioned DMG matched the verified draft byte for byte.

## This machine

The version-specific signed updater moved the stable install from v3.8.0 to
v3.8.1 and reported healthy. The CLI and running daemon named v3.8.1, the
managed daemon matched the signed archive byte for byte, the Console returned
HTTP 200, and the served BUILD named the exact release. Both pre-update
Sessions remained present.

The App bundle retained its 3.8.0 version and passed strict signature
verification. Its native shell revision matches the signed v3.8.1 bundle,
so the updater reused the existing shell. The running program, CLI and
Console are at v3.8.1.

## Hosted Console

Cloudflare Pages deployment `1cb006a0` serves the release commit. The served
`CloudGate` production declaration, both stylesheets and all nine catalogs
passed verification. English and Taiwan Traditional Chinese contain every
current key, and the remaining seven catalogs use English for missing
entries. After the machine update, Chrome loaded the signed-in Cloud
Console and showed the local machine's Session list.

## Website

Cloudflare Pages deployment `d8a22bf5` serves website commit
`0cf74ef0152d3bc928af410ebd9235332ae79948`. All 82 route checks passed.
The English and Taiwan Traditional Chinese homepages and installation guides
link to the public v3.8.1 Apple Silicon DMG. Chrome displayed v3.8.1 on the
English installation guide. The English schedule webhook guide's body is in
English, and the seven retired campaign paths return HTTP 404.

The site imports 77 transparency entries from the signed release. The
installer redirect serves the bytes from reviewed verifier commit
`773e04fc70bdb88d864dc2d4e125946e9f0e29a5`, with SHA-256
`65fd5f2d4aa57e4ece0799089ab5f6c7caf59c40da16e9a13b3b31df0e46b78f`.
The homepage, hosted Console, API and relay all passed public health probes.
