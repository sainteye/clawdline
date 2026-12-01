# Computer control

Clawdline lets a working Session (and, through the Bot Host, a Bot) drive desktop apps on this
machine through the pinned `cua-driver`. The person decides whether it is on, which apps it may
touch, for how long, and may stop it or take the screen over at any time. The platform evidence
is in [computer-platform-proof.md](computer-platform-proof.md); the bounds are registered in
`internal/domain/capacity/register_computer.go`.

## Pieces

| Piece | Where |
|---|---|
| Refusal codes, actors, settings, tool catalog, driver port | `internal/domain/computer` |
| The one governor: lock, takeover, app policy, targets, audit, quarantine | `internal/app/computerbridge` |
| The pinned driver: install, integrity, process, protocol | `internal/adapters/cuadriver` |
| Driver adapter, liveness, principal matrix, routes | `internal/transport/http/computer*.go` |
| Session CLI | `cmd/clawdline/computer.go` |
| Launch instructions while control is on | `internal/domain/workflow/computer_use.go` |

The daemon builds one bridge per state directory (`<CLAWDLINE_NEXT_DIR>/computer/`) on first use
and stops the driver process on shutdown. The Bot Host calls `Server.computer()` directly; there is
no Bot HTTP execution route.

## Who may call what

A person is a paired device, this machine's console page (the local token in the session cookie),
or a Cloud viewer judged by its verified viewer grant. Neither the orchestrator credential nor
this machine's local token sent as a bare header bearer (a script, the CLI) is a person, and a
Cloud request never inherits the daemon credential it is dispatched with.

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

The routes are built to be carried, but the Cloud vocabulary words and `relay-writer.ts` entries
for `/v1/computer/*` are not added yet; until they are, a phone reaches none of these routes.
