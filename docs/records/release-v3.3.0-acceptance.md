# Release v3.3.0 acceptance

Published on 2026-11-30 at 03:07:27 UTC from
`0c9738f03c85116fbacd850b00cee7c39c23941f`. The installed Dev build before the
switch was `v3.2.0-dev.c8793f1`. Main was red at `c8793f108`: the regular Bot
system prompt measured 7,739 characters against its 7,600 budget. `bc53d5e37`
brought it back under the budget, and `0c9738f03` added the release notes and the
reviewed transparency receipt. Exact-source CI passed all five jobs.
[CI 46339383240](https://github.com/sainteye/clawdline/actions/runs/46339383240)

## Approval and publication

After both Linux tmux builds passed, the operator selected the `release`
environment in Chrome under **Review deployments** and pressed **Approve and
deploy**. GitHub recorded the approval and an empty pending-deployment list.
The workflow passed and created a draft with 16 assets at the expected commit.
[Release workflow 46340420419](https://github.com/sainteye/clawdline/actions/runs/46340420419)

The draft and publication gates both passed. They verified the signed manifest,
archives, SBOMs, GitHub provenance, Developer ID signatures, notarization,
Gatekeeper, DMG delivery evidence, and privacy scans (990 files clean). The
public latest manifest matched the accepted draft byte for byte, and the tag
points at the signed commit. [Public release](https://github.com/sainteye/clawdline/releases/tag/v3.3.0)

- Manifest SHA-256 `4a7baef565db3367034cf89ce0110fadac84490220f1448d27ccac1cd89ce2bd`.
- DMG SHA-256 `8e68e69be6ac770fdcb794c931427ebe5adc5846100bd33370ee2852ca1221e9`.
- App archive SHA-256 `685da92c5c80dadd5837a6273147a39084342b859fc40d554b7273750e10b7db`.
- darwin arm64 archive SHA-256 `e6a5ae42734681b8b3121a52a5d2019240c252ce7abddf746decd657184d221e`.

The release-mode test mounted the downloaded public DMG, copied the App to a
disposable Applications directory, checked Apple trust, and launched its
isolated daemon and console. It verified the bundled daemon identity, HTTP 200
and the matching BUILD stamp, with `accepted: true` and `cleanup: true`.

## Update and recovery transition

`2437a029c` changes the daemon's executable identity on macOS: the daemon
detaches and re-executes from the fixed installed path before serving. That
requires the transition matrix before publication.

The fixture drill (`CLAWDLINE_TEST_LAUNCHD_RECOVERY=1 ... -run
'^TestLaunchdUpdateRecovery$'`) passed on the candidate commit for a legacy and a
named previous job, including the failed first bootstrap and rollback after an
unloaded job.

A signed-archive drill then ran the v3.2.0 updater source against the actual
signed archives. Each case unpacked the signed v3.2.0 darwin arm64 archive into a
temporary installation and started it under a temporary LaunchAgent with its own
port, state and home. The test then applied the signed v3.3.0 draft through
v3.2.0's `Begin` and `Execute`. Those started the signed v3.2.0 binary's own
`update finish` supervisor through launchd. Only the HTTP transport differed: it
read the draft assets from a local directory, so the manifest signature and every
digest were checked against the original bytes.

| Case | Result |
| --- | --- |
| Legacy CLI LaunchAgent, success | `healthy`, current v3.3.0, console 200, BUILD v3.3.0 `0c9738f03` |
| Named-daemon LaunchAgent, success | `healthy`, current v3.3.0, console 200, BUILD v3.3.0 `0c9738f03` |
| Named-daemon LaunchAgent, candidate health failure (BUILD stamp corrupted before the supervisor started) | `rolled_back` with `health_timeout`, current v3.2.0, console 200, BUILD v3.2.0 `a0fc429d2` |

All three cases unloaded their temporary jobs and removed their directories.

Not covered: an injected bootstrap failure and an interrupted supervisor in the
signed run (the fixture drill covers both on the candidate source); a second
update from v3.3.0, since no newer signed release exists; Cloud reconnect in
the isolated installations, which were not paired; fresh-account macOS
permissions; physical phones.

## Update to the public release

`clawdline update --apply --version v3.3.0` moved `v3.2.0-dev.c8793f1` to the
public signed release and reported `healthy`. The running daemon reported API 133
and v3.3.0, the console returned HTTP 200, and its BUILD matched the release
commit and version. Both Session IDs present immediately before the switch
remained. The App watcher applied the staged bundle and reopened it at 3.3.0.
All three installed App executables matched the signed App archive.

## Hosted console and website

After the operator approved the deployment, Pages deployment `704a9d19` was
published from the release commit; production had served `926d72289`, an
ancestor. `tools/wait-hosted-console.sh` verified the `0c9738f03` stamp, the
CloudGate branch in the served main bundle, the complete production declaration,
both stamp-named stylesheets as CSS, and all nine advertised catalogs (English
and Taiwan Traditional Chinese complete). Chrome loaded the styled console and
the paired Mac's Session list over Cloud.

Website Pages deployment `e5879119` serves Cloud source
`4252f8d6ff28ca69a3465b7c3082a5f08e67e6b7`, which points `release.json` at the
v3.3.0 DMG and imports the transparency page from the v3.3.0 release (76
entries). All 83 post-deploy route checks passed. The English and Taiwan
Traditional Chinese homepages and installation guides link to the v3.3.0 DMG,
and GitHub serves it. The official installer still redirects to the reviewed pin
`773e04fc`, whose public bytes match the repository script (SHA-256 prefix
`65fd5f2d4aa57e4e`); install.sh and the release keys are unchanged since that
pin. `cloud-health.py --strict` reported homepage, console, API and relay online.
