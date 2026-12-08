# Local files handed to a browser tab

A Session supplies one or more explicit paths to `clawdline browser upload`. The CLI resolves
relative paths against its own working directory, opens the files with its own filesystem
permissions, and streams from those descriptors in a multipart request to the local daemon. A Bot supplies local paths inside its Host-assigned working directory or its own Bot scratch
directory on the machine running the daemon in `browser_command` with `op: "upload"` and
`args: {label, paths, within?, drop?, picker?, tab?}`. The existing Session and Bot admission rules still
apply. This operation authorizes attaching only the listed files to the selected control in a tab
owned by the caller. It does not authorize a separate form submission.

## Ownership and handoff

The browser bridge owns the handoff for both callers. It validates the request and the entire
ordered file list before queuing a command. Each path must resolve to a readable regular file
and pass the repository's sensitive-path policy on both the submitted and resolved names.
For Bots, the daemon opens each approved regular file by descriptor without following replacement
links, then streams it into a private, per-command snapshot with the requested basename.
Chromium opens only these snapshots. A later rename or replacement of the source does not
change the data handed to the page. The copy checks for source size or modification-time
changes during preparation. Preparation releases the profile selector and tab lock, has a
per-profile concurrency budget, and cannot queue a delivery after a stop or control handoff.
Snapshots offered to Chromium expire after 24 hours so sites can read them asynchronously,
including after a daemon restart. Failed preparation and commands withheld from the worker
discard their snapshots immediately. Use absolute paths for Bot scratch files. Relative paths start in the Bot's working directory.
The handoff follows the same directory and symlink boundary as the Bot's file-sharing tool.
Future features that already have an authorized on-disk file can submit the same bridge command
with its path. They should establish their own authority to obtain the file first.

Both Chrome modes are already backed by the bundled extension. The isolated mode starts a
dedicated browser profile. The usual mode uses the person's existing authorized connection and
a Clawdline-owned tab. Both use the same chrome.debugger adapter and execute
`DOM.setFileInputFiles`. The attached Chromium renderer receives browser-backed File objects.
File contents travel through a streaming copy to each snapshot. Session files cross only the
authenticated local request body. The daemon accepts bytes from that stream without reopening
a requester path. Only paths and metadata travel in MCP calls or Chrome native messaging. The command envelope still bounds path and target metadata. It imposes no per-file size
limit.

The supported unpacked extension already has the debugger permission and Chrome's normal
unpacked-extension file access. A profile that revokes file access fails closed with a refusal
that names the paths field and how to continue. This operation does not grant itself file access
or silently replay through another profile. A future installation surface without file access
would need a separate, explicitly supported file selection and transport capability.

## Target and result

An exact name selects a file input, its visible label, or an enabled button explicitly linked to that input.
A hidden labelled input can be addressed directly. A standalone file-picker button requires explicit picker mode. The extension validates the visible
button and intercepts its HTML file chooser in the selected frame before activating it. A native form
submit or reset control is refused even in picker mode. A linked input and its button must be enabled
and stay inside the same requested scope.
The extension uses the intercepted input and checks the control’s multiple-file policy. Chrome
creates browser-backed Files on a detached input. An isolated page call rechecks the destination
and places those references into the control’s file list, then dispatches input and change.
Explicit drop mode uses those same references for drag events on the chosen drop zone.
The frame context and selected element are kept through the handoff. A repeated label requires
a unique named scope across the tab’s frames. A missing, disabled or stale control does not receive files. Flat CDP
sessions address out-of-process frames on Chrome versions that support them.

The receipt returns `attached`, the file names and byte counts reported by Chromium, and the
aggregate byte count. The extension compares the reported list with the validated list before
reporting success. For input controls, it reports the verified browser-backed list handed to the input. For drop zones, it
reports the files offered by the drop event. Site processing, server acceptance and content
integrity beyond the local handoff are verified by the site's own status or receipt. Because
Chromium reads the snapshot directly from disk, so there is no wire chunk sequence to reassemble. Local fixture tests verify
the bytes independently with SHA-256.

Invalid file arguments return `browser_bad_request` with the affected path index and next
action. Browser refusals use the existing missing, ambiguous, unavailable and rejected
categories. A worker without local-path upload support is refused before the command leaves the
daemon. Cancelling before dispatch removes the queued command. The daemon records an in-flight upload before it leaves for Chrome and transmits an absolute
deadline. Takeover waits for the action receipt or confirmed tab closure, including across
daemon restarts. A caller timeout or stop can discard a response without proving the browser
effect was prevented. Read the site before retrying. The audit keeps the operation and its outcome without
persisting filesystem paths or contents.

The design follows [Playwright's file input and chooser flows](https://playwright.dev/docs/input#upload-files)
and [the CDP path API](https://chromedevtools.github.io/devtools-protocol/tot/DOM/#method-setFileInputFiles).
[Chrome documents its debugger target model](https://developer.chrome.com/docs/extensions/reference/api/debugger/)
and [Chromium explicitly checks extension file access](https://issues.chromium.org/issues/41439065).
The former base64 command format is removed. It inflated every file and put payload size, model
context and transport capacity on the same path. Chunking those bytes would introduce transfer
state and buffering that the local Chromium path API does not need.
