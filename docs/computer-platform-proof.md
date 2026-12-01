# Computer-use driver platform proof

Clawdline's adapter uses [cua-driver 0.34.0](
https://github.com/trycua/cua/releases/tag/cua-driver-rs-v0.34.0). This record covers installation, a
private driver connection, and platform checks. A Session or Bot caller must authorize and audit
each action before calling the adapter.

## Release and installation

The [packaging manifest](../packaging/cua-driver/driver.json) pins the Darwin universal, Linux
amd64, Linux arm64, and Windows amd64 archives. The four downloaded archives were matched
against both the [GitHub release asset digests](
https://api.github.com/repos/trycua/cua/releases/tags/cua-driver-rs-v0.34.0) and the
[reference manifest](
https://github.com/leepokai/Codync/blob/9480c04e3bfbbd85b6b7f7582a7bff72d51cbff2/packaging/cua-driver/driver.json).
The executable pins were computed from these verified archives, including the Windows UIA
companion. The release's Darwin binary-only tarball contains 135,410,882 expanded file bytes,
including the SDK library. The 128 MiB disk extraction budget applies to the executable files and
any license written to staging. Other tar entries from the verified archive are streamed past,
and ZIP entries outside the installed set are skipped. No separate license file was present in
these four assets. The adapter retains it as `cua-driver.LICENSE` when supplied.

The 64 MiB download cap applies before extraction. Temporary files are staged in the private
installation directory, then the installer publishes the individual binaries with atomic renames
and writes `cua-driver.installed.json` last. An interruption can leave an incomplete install. The
next launch checks the receipt and every binary against the embedded pins, and reinstalling the
same release repairs the install. The startup and publication lock keeps the installer from
replacing the files between verification and spawn. An optional packaged executable beside the
host uses the embedded pins directly when the state-directory candidate is absent. The
[tool catalog](../packaging/cua-driver/cua_tools.json) is copied from
[Codync's catalog](
https://github.com/leepokai/Codync/blob/9480c04e3bfbbd85b6b7f7582a7bff72d51cbff2/host/src/screen/cua_tools.json).
Its [Apache license](../packaging/cua-driver/LICENSE-Codync) and
[attribution](../packaging/cua-driver/NOTICE-Codync) accompany the source. Distributions embedding
the catalog should carry those files.

## Launch and local trust

Clawdline starts `cua-driver serve --socket <endpoint> --pid-file <private-pid-file>`. On Windows
the executable is `cua-driver.exe`, started with `CREATE_NO_WINDOW`. The common environment
settings are:

| Setting | Value |
| --- | --- |
| `CUA_DRIVER_EMBEDDED` | `1` |
| `CUA_DRIVER_PARENT_LIVENESS_STDIN` | `1` |
| `CUA_DRIVER_RS_TELEMETRY_ENABLED` | `0` |
| `CUA_DRIVER_RS_UPDATE_CHECK` | `0` |
| `CUA_DRIVER_RS_PERMISSIONS_GATE` | `0` |
| `CUA_DRIVER_EMBEDDED_HOST_PID` | The Clawdline host PID |

The pinned [serve entry point](
https://github.com/trycua/cua/blob/cua-driver-rs-v0.34.0/libs/cua-driver/rust/crates/cua-driver/src/main.rs#L550)
requires an explicit socket for an embedded host. The pinned [macOS gate](
https://github.com/trycua/cua/blob/cua-driver-rs-v0.34.0/libs/cua-driver/rust/crates/platform-macos/src/permissions/gate.rs#L235)
honors embedded mode, `CUA_DRIVER_RS_PERMISSIONS_GATE=0`, or the equivalent
`--no-permissions-gate` flag. The adapter sets both relevant environment variables. macOS still
enforces its grants. On Linux, Sway gets `CUA_DRIVER_RS_ENABLE_WAYLAND=1`. On X11, the driver receives
the verified local `DISPLAY` and `XAUTHORITY` paths from the desktop check.

The ordinary line-protocol connection described by [upstream serve.rs](
https://github.com/trycua/cua/blob/cua-driver-rs-v0.34.0/libs/cua-driver/rust/crates/cua-driver/src/serve.rs)
uses a Unix socket in a directory with mode `0700` and a same-effective-UID peer check. Windows
uses a randomly named local pipe with a current-user ACL and verifies the connecting user's SID.
Upstream also has a host-PID check for its separate trusted-session methods. Within an ordinary
`list` or `call`, the JSON `session_id` identifies tool state. It supplies no cross-user or
per-Session authentication. The adapter checks that the endpoint belongs to the process it started
before sending any request. It also verifies binary ownership and mode or ACL, checks the
resolved path, and hashes the exact executable bytes at each launch. One running driver is
allowed per runtime directory, with one request active per client.

A malicious process already running as the same OS user is outside this single-user isolation
model. That process can potentially use the ordinary driver interface or modify same-user files
at runtime. Clawdline policy and audit apply to calls made by the Clawdline integration, from
both Sessions and Bots. A transport timeout after sending leaves the upstream outcome unknown.
The adapter never retries an action. Quarantine closes stdin, kills the owned process, waits for
it to be reaped, and cleans up the endpoint. The next launch verifies the files again.

## Platform evidence

| Desktop | Capability exposed by the adapter | Evidence |
| --- | --- | --- |
| macOS | Background window pixels are a supported driver capability. Accessibility and Screen Recording are checked separately. | Native arm64 on macOS 15.7.3. The published universal archive installed in isolated state, answered `list` with 16 allowlisted tools through the private Unix socket, and exited after quarantine. The PID had been reaped and the socket was gone. Actual background capture and GUI actions were outside this run. |
| Linux X11 | Background pixels are supported when a same-UID local X11 socket and a same-UID `XAUTHORITY` file are available. The adapter can pick the first matching local display if `DISPLAY` is absent. | Environment classification unit-tested. Linux code was cross-built. An X server, captured pixels, and input still need runtime acceptance. |
| Linux Sway | The adapter requires a same-UID `SWAYSOCK`. The compositor controls focus and visible pixels, so the background-pixel field stays false. | Environment classification unit-tested. A running Sway session and its tool calls still need runtime acceptance. |
| GNOME, KDE, or Hyprland Wayland and headless Linux | Typed platform refusal. XWayland's `DISPLAY` does not qualify when the session has Wayland signals. | The environment matrix exercises these refusals. |
| Windows interactive | Session ID is nonzero and the process owns a visible window station. The driver reports background pixels as a supported capability on this path. | Windows amd64 cross-build and vet completed. A live interactive desktop, pipe I/O, and background capture still need runtime acceptance. |
| Windows Session 0 or invisible window station | Typed platform refusal. Run desktop integration in a logged-in interactive user context. | Cross-compiled, with no native service-session run. |

A Linux systemd **user** service needs the desktop's environment. For X11, the login manager or
service must provide the correct cookie file with `XAUTHORITY` when it differs from
`~/.Xauthority`. A local display with a socket owned by a different UID is refused. For Sway, the
service needs the active compositor's `SWAYSOCK` and its normal Wayland session environment.
Launching as a system service or guessing a different account's display can cross the expected
user boundary.

### macOS permission attribution

The native arm64 permission test ran with `CGO_ENABLED=0`, matching
[`tools/package-macos.sh`](../tools/package-macos.sh). It called the two read-only APIs
`AXIsProcessTrusted()` and `CGPreflightScreenCaptureAccess()` in the Go test process and returned
`Accessibility=false`, `ScreenRecording=false`, `CheckedOnly=true`, and `Prompted=false`.
The check uses no prompt options or settings launch. The explicit `RequestPermissions` entry
point opens the selected privacy pane. It was outside this run, so the existing grants were not
changed.

Those booleans describe the process that makes the calls. The GUI App, a daemon under launchd,
and a separately executed vendor utility may have different TCC attribution. As
[the release procedure](updates.md#release-day-procedure-for-an-installed-mac) explains, the
LaunchAgent uses a stable real path for the separately signed daemon. Changing a path, a signing
identifier, or launch responsibility can affect which Privacy grant is reused. The tested
archive carries the vendor's Developer ID signature with executable identifier `cua-driver`.
Upstream also uses a signed App bundle for its independently attributed permissions flow.
Persistent grant acceptance needs the eventual installed identity: the release-signed LaunchAgent
and its actual driver child, or a separately signed App or helper if the product chooses that
identity. Verify both grants, a real capture and input, and grant reuse across a signed update
under that identity before claiming installed support.

### Reproduction

```sh
go test -race -count=1 ./internal/adapters/cuadriver/...
go vet ./internal/adapters/cuadriver/...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./internal/adapters/cuadriver/...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./internal/adapters/cuadriver/...
GOOS=windows GOARCH=amd64 go vet ./internal/adapters/cuadriver/...
CLAWDLINE_CUA_DARWIN_ARCHIVE=/path/to/the/pinned-darwin-release.tar.gz CGO_ENABLED=0 \
  go test -count=1 -run '^Test(PinnedDarwinDriverSmoke|DarwinPermissionsPreflight)$' -v \
  ./internal/adapters/cuadriver
```

The native smoke test serves the supplied bytes from a disposable loopback HTTP server. It starts
only the pinned binary under a temporary state directory and sends only the tool catalog request.
