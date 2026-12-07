package cloudops

var publisherHooks = map[string]opHooks{
	// The rows again, for a page that has just (re)connected.
	//
	// The relay replays each channel's last envelope from memory, that
	// memory dies with the account's object, and this machine re-sends an
	// unchanged row only on its heartbeat — so a page opened after an
	// eviction sees whichever rows happened to change, and the list is
	// short until the heartbeats come round. The copied client asks this
	// word of every machine that lists it in `features`, once per
	// connection that did not take over a live socket (`_recoverSessions`
	// in `net/cloud-client.js`); `orchestrator` is present, and true, only
	// when that page holds no `orch/` snapshot of this machine. The answer
	// is `{"sessions":[ids],"complete":bool}` after the rows went out.
	sessionsSnapshotWord: {sessions: true},
	// A first recovery is a separate word so a console deployed before its
	// daemon never adds a field to sessions.snapshot that the older exact-key
	// decoder must refuse. Only a machine advertising this word is asked it.
	// The page sends it with the same `orchestrator: true` sessions.snapshot
	// carries when it holds no `orch/` snapshot (`_askSessionSnapshot` in
	// net/cloud-client.js builds `extra` the same way for both words), so
	// the exact three keys alone refused every first recovery of a page
	// that had not yet heard the task list.
	sessionsSnapshotInitialWord: {sessions: true},
	// One Session's row, now (`Bridge.SessionRow`). `row` names it; the
	// envelope's own `session` is the machine's, as for the two words above.
	// Only a machine advertising this word is asked it.
	sessionsRowWord: {sessions: true},
	"snippets": {divergence: "the whole machine's list, unfiltered: the local route takes `?session=` " +
		"and answers that session's two groups plus the project this machine resolved " +
		"for it — registry prefix first, then the checkout an isolated worktree was cut " +
		"from — and this wire carries no session, so the viewer groups the rows by " +
		"matching `project` against the session's own `cwd` exactly " +
		"(`view/snippets-data.js`, `snippetGroups`). A session standing in a " +
		"subdirectory of its project, or in a worktree, therefore sees its global " +
		"snippets and an empty project group where the same session on this machine's " +
		"own network sees both"},
}

// SessionRowIDBytesLimit is the longest Session id a `sessions.row` read may
// name. A tmux pane id or an iTerm2 GUID is a few dozen bytes; anything past
// this is not an id this machine issued, and is refused before it is looked up.
const SessionRowIDBytesLimit = 256
