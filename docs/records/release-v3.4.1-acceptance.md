# Release v3.4.1 acceptance

Published on 2026-12-02 at 03:35:39 UTC from
`3624588fd8d610a32e70f00b4d2f823ae1457f13`. The machine that cut the release was
still `v3.4.0-dev.6dc07f3` when the draft was signed. By the time the release
was public, that machine was `v3.4.0-dev.770ac8a` (API 139), which is newer
than this release. It was not switched.

## Release commit

`030d0c9ce` added the v3.4.1 notes and a reviewed transparency receipt. The
browser-use card, in both languages, now says finished browser work closes the
tabs it opened, and names `browser_extension_reload_required`. `3624588fd`
shortened the Bot standing prompt so the regular system prompt stays within
7,600 characters. Linux Go tests passed on that commit. The warm-shell failure
seen on the cancelled first run was not reproduced there.

A later fix for that warm-shell race is committed as `c74d7209e` on its
task branch. It is not in this release and was not merged to `main` before
publication.

`main` continued past the release commit while the macOS runner queue was
stuck. Those later commits, including computer control and API 139, are not
in v3.4.1.

## Approval and publication

The first Release run was cancelled after the prompt-budget failure, the
warm-shell failure, and an HTTP 618 libevent download:
[Release workflow 46681041388](https://github.com/sainteye/clawdline/actions/runs/46681041388).

The publishing run is
[Release workflow 46683583874](https://github.com/sainteye/clawdline/actions/runs/46683583874).
Linux Go tests, both tmux architectures, the console, and formatting passed.
The macOS check was cancelled twice with no runner, then passed. The sign job
was cancelled three times with "The job was not acquired by Runner of type
hosted even after multiple attempts". Each retry asked for a new `release`
environment review. The operator approved it in Chrome under **Review
deployments** with **Approve and deploy**. The sixth attempt got a runner,
signed the build, and created a 16-asset draft at `3624588fd`.

The draft gate and the publication gate both passed. They verified the signed
manifest, archives, SBOMs, provenance, Developer ID signatures, notarization,
Gatekeeper, DMG delivery evidence, and privacy scans (1,000 files clean).
[Public release](https://github.com/sainteye/clawdline/releases/tag/v3.4.1)

- Manifest SHA-256 `33e0adf219f95e6ed3c25dbba12ba0842712d79a8d5b2aaa663341a46e2ff7ef`.
- DMG SHA-256 `db4379a8b22f9c7d589cc6d6f61b8289ad71191cb6f3fcfe87b32a082f66b569`.
- App archive SHA-256 `62a460819e175d23314a7165a679a750ba3f3ed04a163aa63d8d724702f1573b`.
- darwin arm64 archive SHA-256 `93032db2135ea940e0caa5c2c436ac1d3947be46d8023c9a11b807688c1452a3`.

The release-mode test installed the downloaded public DMG. It passed image
integrity, the read-only mount, bundle layout and version, Apple trust, the
disposable Applications copy, bundled daemon identity, and health with console
HTTP 200 and the matching BUILD stamp. `accepted: true` and `cleanup: true`.

## Update and recovery transition

From v3.4.0 to `3624588fd`, the updater package, executable identity, and
service registration did not change. The v3.4.0 record already accepted the
updater that installs this release. No new signed-archive transition drill was
run.

Not covered: installing v3.4.1 over the newer Dev build `v3.4.0-dev.770ac8a`;
a signed-archive drill from v3.4.0; fresh-account macOS permissions; physical
phones. The warm-shell race fix is also outside this release.

## This machine

The public release was not applied here. `v3.4.0-dev.770ac8a` was already
installed, at API 139, and replacing it with v3.4.1 would remove commits that
landed after `3624588fd`. The choice was left to the operator.

## Hosted console and website

The hosted console was not deployed from the release commit. Production
already served `770ac8a32755217faee5b05b090eca4d3eb436be`, a descendant of
`3624588fd`. `tools/wait-hosted-console.sh 3624588fd` passed: the served bundle
takes the Cloud branch, the production declaration is complete, both
stamp-named stylesheets are CSS, and all nine catalogs are present, with
English and Taiwan Traditional Chinese complete.

Website Pages deployment `0692c243` serves Cloud source
`e4b428b41cfb37be5a01e6a2a751184a42e0e5d0`. It points `release.json` at the
v3.4.1 DMG and imports the transparency page from v3.4.1 (76 entries). The
deploy script's route checks passed. The English and Taiwan Traditional
Chinese homepages and installation guides link to the v3.4.1 DMG, and GitHub
serves it. The official installer still redirects to the reviewed pin
`773e04fc`. Its public bytes match that script (SHA-256
`65fd5f2d4aa57e4ece0799089ab5f6c7caf59c40da16e9a13b3b31df0e46b78f`), and
`install.sh` did not change between that pin and v3.4.1.
