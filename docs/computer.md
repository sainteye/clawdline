# Computer control

Clawdline lets a working Session (and, through the Bot Host, a Bot) drive desktop apps on this
machine through a pinned local driver — `agent-desktop` by default (`internal/adapters/agentdesktop`),
or `cua-driver` (`internal/adapters/cuadriver`), switchable live in Settings. The person decides
whether it is on, which engine and apps it may touch, for how long, and may stop it or take the
screen over at any time. The platform evidence is in [computer-platform-proof.md](computer-platform-proof.md);
the bounds are registered in `internal/domain/capacity/register_computer.go`.

## Pieces

| Piece | Where |
|---|---|
| Refusal codes, actors, settings, tool catalog, driver port | `internal/domain/computer` |
| The one governor: lock, takeover, app policy, targets, audit, quarantine | `internal/app/computerbridge` |
| The pinned drivers: install, integrity, process, protocol | `internal/adapters/agentdesktop`, `internal/adapters/cuadriver` |
| Driver adapter, liveness, principal matrix, routes | `internal/transport/http/computer*.go` |
| Session CLI | `cmd/clawdline/computer.go` |
| Launch instructions while control is on | `internal/domain/workflow/computer_use.go` |

The daemon builds one bridge per state directory (`<CLAWDLINE_NEXT_DIR>/computer/`) on first use
and stops the driver process on shutdown. The Bot Host calls `Server.computer()` directly; there is
no Bot HTTP execution route.

## Who may call what

A person is a paired device (a paired phone or browser, or the browser device `clawdline open`
mints, whose token lives only in that browser's `HttpOnly` cookie), this machine's own desktop
shell window carrying `<state>/local-token` in the `HttpOnly` session cookie (with `gate.go`
enforcing same-origin `Origin` and `Sec-Fetch-Site` on writes), or a Cloud viewer judged by its
verified viewer grant. Neither the orchestrator credential nor a bare `<state>/local-token`
`Authorization: Bearer` header is a person. The same rule covers a Bot edit that changes
`computer_enabled` or `computer_allowed_apps`. A Cloud
request never inherits the daemon credential it is dispatched with.

| Route | Person (read) | Person (operate) | Live Session |
|---|---|---|---|
| `GET /v1/computer/status` | yes | yes | yes |
| `GET /v1/computer/audit` | all rows | all rows | its own rows only |
| `GET /v1/computer/settings` | yes | yes | no |
| `POST /v1/computer/settings`, `control`, `resume`, `person/snapshot`, `person/input`, `setup/install-driver` | no | yes | no |
| `POST /v1/computer/setup/request-permission` | no | at this machine only; Cloud gets `computer_local_action_required` | no |
| `POST /v1/computer/stop` | no | yes | yes |
| `POST /v1/computer/commands`, `release`, `preflight-secret` | no | no | yes |

A Session caller carries the orchestrator credential and a `conversation` that the registry binds
to a live terminal. The bridge's liveness check holds the lock only while that Session is still
the same terminal process and is working; idle, waiting, gone or unreadable is not live. Bot
liveness is a callback the Bot Host registers with `SetComputerBotLiveness`; without one no Bot is
live.

## Failure behavior

Every refusal is `{"ok": false, "code": "computer_…", "error": …}` with a status by code: 400 bad
request; 403 disabled, tool/app/foreground not allowed, grant expired, local action required; 409
stopped, person controlling, busy, target stale, epoch mismatch, driver quarantined; 429 queue
full; 422 target unverified or result too large; 504 timeout; 503 otherwise. Driver errors the
client knows were not delivered (driver missing, integrity failed, platform unsupported, tool not
offered, driver busy, driver refused) become typed refusals and do not quarantine the driver. Any
other driver error leaves the outcome unknown: the driver is quarantined and the call is never
retried. `POST /v1/computer/resume` with `clear_quarantine` lifts it once the driver is proven
stopped or replaced.

Secret input fails closed: the default verifier cannot prove a secure field on any platform yet, so
`preflight-secret` refuses and `clawdline computer type --stdin` reads nothing from the handoff.

## Cloud

Eleven person routes are carried through Cloud, one vocabulary word each in
`internal/domain/cloudvocab/vocabulary.json`: `computer-status`, `computer-audit`,
`computer-settings-read`, `computer-settings-write`, `computer-control`, `computer-resume`,
`computer-stop`, `computer-person-snapshot`, `computer-person-input`,
`computer-setup-install-driver` and `computer-setup-request-permission`. In the console,
`web/console/src/cloud/relay-writer.ts` maps each `GET` or `POST /v1/computer/...` path to its
word (`computerRoute`), answers in the routes' own `{"ok": false, "code": …}` spelling and never
caches. A Cloud viewer is judged by its verified viewer grant, as above; `request-permission`
still answers `computer_local_action_required`, because an operating-system prompt can only be
accepted at this machine. The Session routes (`commands`, `release`, `preflight-secret`) are not
carried. A Bot's grant travels with `project-assistants.edit` and
`project-assistants.team-settings`, whose `settings` accept `computer_enabled` and
`computer_allowed_apps` (at most `MaxAllowlistApps`) under the same person rule.
`computer-settings-write` and `computer-setup-install-driver` carry an optional `driver` field
(`agent_desktop` or `cua_driver`) so the person can switch engines or install the active engine
from `app.clawdline.com` as well as locally. Under `allowlist` mode, `agent-desktop` restricts
actions to semantic `element_token` refs (unconfined screen-coordinate pointer actions require
`cua-driver` or `all_apps` with `allow_foreground`).

## Snapshots

A panel snapshot asks the driver for `max_image_dimension` 1280, and the driver adapter sends a
value within 1..1280 on every `get_desktop_state` and `get_window_state`, since an omitted or zero
value captures at native resolution. The adapter decodes each capture for its width and height; a
capture over `MaxSnapshotBytes` or 1280 px is scaled down and re-encoded as JPEG at quality 80,
65, 50 and then 35, and only one still too large at 35 is refused with `computer_result_too_large`.
`person/snapshot` names the resulting `media_type` from the bytes.

## Driver state

`missing` means the active engine's pinned executable is not yet installed under
`<state>/computer-driver-agent-desktop/` (for `agent_desktop`, the default) or
`<state>/computer-driver/` (for `cua_driver`). The adapter checks the file without starting the
driver, so no permission prompt appears, and the console offers the install. `stopped` means it is
installed and ready. For `cua-driver`, when `<state>/computer/cua/cua.sock` would exceed 95 bytes,
a Unix socket's limit, the socket moves to a per-user directory under the system temporary directory.
