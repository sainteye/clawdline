// Package cloudops is what this daemon does once a Cloud command has been
// decrypted: the closed vocabulary of operations a paired viewer may name,
// what each one is allowed to mean, and which of this machine's own routes
// answers it.
//
// It is deliberately apart from the transport. Nothing here opens a socket,
// holds a key, or knows what a relay is. A request arrives as plaintext with
// the envelope's identity fields beside it, and an answer leaves as the bytes
// that go inside the next envelope — so this package can be tested by writing
// down a request a browser really sends and reading what comes back, with no
// relay, no pairing and no clock.
//
// The seam downwards is LocalRouter, one method wide. Everything a Cloud
// request can ask for is something a paired browser on this machine's own
// network can already ask for, so the answer is the existing route's answer:
// the same permission checks, the same validation, the same refusal words.
// This package is a translation, not a second daemon.
//
// The authority is the Swift app's `Sources/CloudAppBridge.swift`, which is
// the producer the hosted console at app.clawdline.com was written against;
// where its vocabulary and this daemon's local routes disagree, the wire wins
// and the route mapping absorbs the difference (docs/cloud-wire.md §10).
package cloudops

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"github.com/sainteye/clawdline/internal/app"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"strings"
)

// Class is the envelope class a request arrived under. The relay bills it and
// the envelope pins it, so it is a fact about the request rather than a
// preference: a read that arrives as `dispatch` is malformed however well its
// body reads.
type Class string

const (
	ClassCtl      Class = "ctl"
	ClassDispatch Class = "dispatch"
)

// MachineReplySession is the session a machine-scoped request names instead of
// a session id, and the channel its answer comes back on. It is a literal the
// hosted console also holds (`MACHINE_REPLY_SESSION` in `net/cloud-client.js`),
// so it is spelled here exactly once.
const MachineReplySession = "__clawdline_machine__"

// Command is one decrypted Cloud request, as a transport hands it over.
//
// Plaintext is the bytes inside `ct`, not a parsed object: the parse belongs
// here, because what counts as well formed is this vocabulary's question and
// a transport that parsed it first would have to decide that question twice.
type Command struct {
	// Channel is the envelope's `ch`, which for an inbound request is
	// `ctl/<machine>`. Empty skips the address check, for a caller that has
	// already made it.
	Channel string
	Class   Class
	// Sender is the viewer device id the envelope was signed by.
	Sender string
	// VerifiedKey is the exact sender key used by the transport for both
	// signature verification and decryption. The machine compares it with the
	// current roster again before an effect.
	VerifiedKey ed25519.PublicKey
	// Sequence is the envelope's `seq`, carried into every refusal as `seq` so
	// a browser can tie a notice to the request it wrote.
	Sequence uint64
	// Plaintext is the decrypted `ct`.
	Plaintext []byte
}

// Answer is what the bridge decided: the bytes of one payload and the channel
// they belong on.
//
// A refusal is an answer too. That is the whole shape of this transport: a
// browser told `not_found` can say so, and a browser told nothing at all waits
// forever behind a skeleton.
type Answer struct {
	// Operation is the command word the viewer sent (`end`, `send`, `git`, ...).
	// Name is the reply waiter and may instead be `action:<request>`; keeping
	// both is what lets the transport log which state-changing command ran
	// without opening the encrypted payload a second time.
	Operation string
	// Mutating is true for a command and false for an effect-free read. The
	// transport uses it to record machine changes without turning frequent
	// transcript and status reads into log noise.
	Mutating bool
	// Session names the channel — `t/<machine>/<session>` — that this payload
	// is published on. Empty means there is nowhere safe to publish it, and
	// the refusal is a local notice instead (see replyTo in the Swift bridge):
	// a malformed body cannot be trusted to name the waiter it would settle.
	Session string
	// Name is the payload's `read` field, which is how a viewer waiting for
	// one answer refuses to be settled by another.
	Name string
	// Status is the HTTP-shaped status the payload carries.
	Status int
	// Code is the refusal's code, empty on success. It is not part of the
	// payload — it is already inside it — but every caller logs it.
	Code string
	// Field is a fixed diagnostic tag or a Bot refusal's error.field.
	// The transport records it on this machine with the refusal code.
	Field string
	// Layer names where a refusal was decided (`mac_preflight`, `mac_route`,
	// `mac_reply`, `mac_transport`), empty on success.
	Layer string
	// LocalRefused is true when a local HTTP handler already returned a >=400
	// status, so transport-level refusal metrics avoid double-counting it.
	LocalRefused bool
	// Payload is the JSON object to seal. Empty when Session is empty.
	Payload []byte
	// Subject is the session the request was about, whether or not there is a
	// channel back to whoever asked. Session is the channel; this is the
	// fact — and on the one answer that has no channel it is all there is to
	// go on, so it is what the caller's log names.
	Subject string
}

// Published reports whether this answer has a channel to go out on.
func (a Answer) Published() bool { return a.Session != "" && len(a.Payload) > 0 }

// OK reports whether the operation succeeded.
func (a Answer) OK() bool { return a.Status >= 200 && a.Status < 300 }

// LocalRequest is one of this daemon's own routes, named the way its HTTP
// adapter names it. It is not an outbound HTTP call: the router below turns it
// into an in-process dispatch, because a daemon that answered its own requests
// over a socket would be paying for a second authentication of itself.
type LocalRequest struct {
	Method string
	Path   string
	Query  map[string]string
	Header map[string]string
	Body   []byte
	// Viewer is the verified envelope sender this request is answered on
	// behalf of. The bridge sets it from `Command.Sender` and no decode
	// does, so a viewer cannot name another one. Empty is a request this
	// machine makes of itself, such as the publisher's own reads.
	Viewer string
	// ViewerKey is the key that verified this sender's encrypted request.
	ViewerKey ed25519.PublicKey
}

// LocalResponse is what that route answered. ContentType matters for exactly
// two reads — a picture and a document answer with bytes and say what they are
// in a header, and an envelope has no headers.
type LocalResponse struct {
	Status      int
	Body        []byte
	ContentType string
	// FixedDetailKey is marked by a local HTTP refusal writer, outside the
	// response JSON. A coincident or copied JSON detail_key cannot supply it.
	FixedDetailKey string
}

// LocalRouter is the whole seam between this package and the daemon it speaks
// for. One method: the tests supply a fake, and the wiring supplies the real
// one (internal/transport/cloud).
type LocalRouter interface {
	Do(ctx context.Context, req LocalRequest) (LocalResponse, error)
}

// Authority is what this machine can currently say about one sender, re-read
// at the point of no return rather than trusted from admission — the Swift
// app's CloudCommandEffectAuthorization.
//
// Every field is a permission that can be withdrawn between the moment a
// request is admitted and the moment it would have an effect: a device removed
// from the roster, a switch turned off, a clock that stopped being trusted.
type Authority struct {
	// ClockReady is the guarded clock's admission (internal/domain/cloud's
	// EpochGuard). A machine still confirming the time refuses rather than
	// acting on a deadline it cannot evaluate.
	ClockReady bool
	// ClockReason and ClockClearsInMS travel on the refusal's detail, which is
	// whitelisted per code (§11.6): only these two for this one.
	ClockReason     string
	ClockClearsInMS int64
	// RosterReadable separates "this device is not paired" from "the list of
	// paired devices could not be read". An unreadable roster is never an
	// empty one.
	RosterReadable bool
	// RosterAllowsSender is whether this sender is still on it.
	RosterAllowsSender bool
	// WriteGateAllows is the machine's current Cloud connection check.
	WriteGateAllows bool
	ViewerReadOnly  bool
	// Invited is a sender a browser invitation admitted. It may use the
	// machine's ordinary words, and never one that runs as this machine
	// itself (a `local_exemption` row): inviting more browsers, carrying a
	// pairing to another machine, changing this machine's network.
	Invited bool
	// ReadTranscriptAllows is set only after the machine rechecks the viewer's
	// current roster capability and signing key for the separate r/ rail.
	ReadTranscriptAllows bool
}

// AllowsContentRead reports the same permission used by Session content reads.
func (a Authority) AllowsContentRead() bool {
	_, denied := contentReadRefusal(a)
	return !denied
}

// AllowsOperation reports whether the current authority permits the operation
// used to obtain it. Callers requesting write authority must enable its gate.
func (a Authority) AllowsOperation() bool {
	_, denied := authorityRefusal(a)
	return !denied
}

// Bridge answers Cloud requests out of this machine's local routes.
//
// The zero value refuses every command and answers no read: a Bridge with no
// router has nothing to ask, and a Bridge with no gate has not been told that
// anybody may write. Both defaults are the safe ones on purpose.
type Bridge struct {
	// MachineID is this machine's Cloud id. A request addressed to another
	// machine's channel is refused rather than answered, because the viewer
	// listens on the channel it addressed and an answer on ours reaches
	// nobody.
	MachineID string
	// Receipts is the durable machine admission store. A nil store refuses
	// session mutations; a missing disk is never an invitation to run them.
	Receipts receipt.Store
	// EnforceSessionReceipts is set by the running Cloud link. Older bridge
	// fixtures can still exercise the historical vocabulary without a store.
	EnforceSessionReceipts bool
	// AdmitExecution is the execution feature's authoritative, fresh check.
	// It must reject an unprovable or stale generation. Nil refuses writes.
	AdmitExecution func(context.Context, string, string, string) error
	// Router is this daemon's own routes. Nil answers every routed operation
	// with `router_unavailable` rather than pretending it succeeded.
	Router LocalRouter
	// AllowCommands rechecks the machine's Cloud connection setting for effects.
	// Nil fails closed.
	AllowCommands func() bool
	// Authority is the roster and the clock, re-read at the point of no
	// return. Nil trusts the transport's own admission for the roster and the
	// clock — which is what the Swift app's default does — and still consults
	// AllowCommands for the write gate.
	Authority func(ctx context.Context, sender string, verifiedKey ed25519.PublicKey, requiresWriteGate bool) Authority
	// TranscriptAuthority refreshes the roster for each r/ admission and once
	// more before sealing its answer. Nil fails closed on that rail.
	TranscriptAuthority func(ctx context.Context, sender string, verifiedKey ed25519.PublicKey) Authority
	// Sessions puts every Session row of this machine back on its own channel,
	// then its inventory, and answers the ids it stated (`sessions.snapshot`).
	// Nil answers that word `unknown_command`, which the hosted console
	// learns from and stops asking this machine.
	Sessions func(ctx context.Context) (SessionsStated, *Refusal)
	// SessionsFor carries the authenticated sender and first-attempt bit to
	// the publisher. Sessions remains for callers using the older bridge seam.
	SessionsFor func(ctx context.Context, sender string, first bool) (SessionsStated, *Refusal)
	// SessionRow puts one Session's row back on its channel now
	// (`sessions.row`): what a page that has a Session open and waiting asks
	// for when its question has not come, instead of a whole restatement that
	// waits for the machine's next pass. Nil answers that word `unknown_command`.
	SessionRow func(ctx context.Context, sender, session string) (SessionsStated, *Refusal)
	// ViewerEvents writes the failures a hosted page reports about itself
	// (`diagnostics.events`) to this daemon's log. Nil answers that word
	// `unknown_command`, which the page holds its rows on and does not retry.
	ViewerEvents *ViewerEventLog
}

// AsksForSessions reports whether this plaintext is a `sessions.snapshot`
// request, for a transport that answers it off its request loop because it
// waits for a publication pass. A body too malformed to say is not one; the
// bridge refuses it like any other.
func AsksForSessions(plaintext []byte) bool {
	if !bytes.Contains(plaintext, []byte(sessionsSnapshotWord)) && !bytes.Contains(plaintext, []byte(sessionsRowWord)) {
		return false
	}
	parsed, err := decodeBody(plaintext)
	if err != nil {
		return false
	}
	word, _ := parsed.str("type")
	return word == sessionsSnapshotWord || word == sessionsSnapshotInitialWord || word == sessionsRowWord
}

const (
	sessionsSnapshotWord        = "sessions.snapshot"
	sessionsSnapshotInitialWord = "sessions.snapshot.initial"
	sessionsRowWord             = "sessions.row"
)

// IsRead reports whether this plaintext asks for an effect-free word.
func IsRead(plaintext []byte) bool {
	read, _ := ClassifyRead(plaintext)
	return read
}

// ClassifyRead uses the same decoded word as the bridge. A follow request
// has its own wait lane even if JSON escaping spells its word differently.
func ClassifyRead(plaintext []byte) (read, followsBot bool) {
	parsed, err := decodeBody(plaintext)
	if err != nil {
		return false, false
	}
	word, _ := parsed.str("type")
	o, known := catalog()[word]
	return known && o.read, word == "project-assistants.view-follow" && known && o.read
}

// SessionsStated is what a `sessions.snapshot` pass said: the ids its
// inventory named, and whether the reading behind it was the whole set.
type SessionsStated struct {
	IDs      []string
	Complete bool
	// Row is the s/ payload a `sessions.row` pass published for the Session
	// asked about, carried in the answer too. On 2026-10-16 a phone pressed
	// "read again" on a waiting Session, the machine read the menu whole, and
	// the card kept saying its choices were on their way: the row went out on
	// s/ while the page held no subscription to it (`fanout=0`), and the
	// answer only said the row had been asked for. Nil for every other word.
	Row json.RawMessage
	// Generation is the ss/ pass id the status marker of this pass named,
	// empty when the pass stated no status marker. The pass id hashes the set
	// (`statusGeneration` in internal/transport/cloud), so a refresh of an
	// unchanged set states the id the viewer already holds; naming it here is
	// what lets that viewer answer at once instead of waiting for a new id.
	Generation string
}

// Vocabulary is every operation word this bridge knows, sorted. It is what a
// machine descriptor's `commands` array should carry, because the hosted
// console asks a machine only for words that list says it has
// (`_machineImplements` in `net/cloud-client.js`).
func Vocabulary() []string { return opNames(func(o op) bool { return true }) }

// Implemented is the subset with a local capability behind it on this daemon.
// A word outside this list is answered `unknown_command`, which is the code
// the hosted console learns from: it stops asking this machine for that word
// (`machineLacks` in `net/cloud-client.js`).
func Implemented() []string {
	return opNames(operationImplemented)
}

func operationImplemented(o op) bool {
	return o.route != nil || o.sessions || o.name == "session-receipt" || o.name == viewerEventsWord
}

// Divergences names every routed word whose answer is not the one the hosted
// console was written against, and says how each differs. It is not a list of
// bugs: it is what this daemon currently has, stated where whoever decides
// what to advertise can read it.
func Divergences() map[string]string { return divergences() }

// Knows reports whether the word is in the vocabulary at all.
func Knows(name string) bool { _, ok := catalog()[name]; return ok }

// Handle answers one decrypted request.
//
// The order is the Swift bridge's `consume`, and each step is a different
// question: is this addressed to us, is it a word we know, may this sender
// cause an effect, does the body mean anything, and only then — what does this
// machine say. A step that refuses names its own code; none of them is silent.
func (b Bridge) Handle(ctx context.Context, cmd Command) (answer Answer) {
	parsed, parseErr := decodeBody(cmd.Plaintext)
	parsed, compressed := negotiateReadCompression(parsed)
	word, _ := parsed.str("type")
	mutating := false
	defer func() {
		if compressed {
			answer = compressedReadAnswer(answer)
		}
		answer.Operation, answer.Mutating = word, mutating
	}()

	// Before anything about the request: is it even ours. The viewer listens
	// on the channel it addressed, which is not one this machine publishes, so
	// an answer of ours would be read by nobody. The notice is the reply.
	if b.MachineID != "" && cmd.Channel != "ctl/"+ChannelSegment(b.MachineID) &&
		cmd.Channel != "r/"+ChannelSegment(b.MachineID) {
		return b.notice(cmd, Refusal{Status: 409, Code: "wrong_machine",
			Message: "This Cloud request addresses another machine.", fixedCopy: true})
	}
	if parseErr != nil || word == "" {
		return b.refuse(cmd, parsed, "", Refusal{Status: 400, Code: "malformed_command",
			Message: "This Cloud command is malformed.", fixedCopy: true})
	}
	if b.contentReadChannel(cmd) && !contentReadWord(word) {
		return b.refuse(cmd, parsed, word, Refusal{Status: 403, Code: "read_only_channel",
			Message: "This Cloud channel accepts only pinned Session content reads.", fixedCopy: true})
	}
	o, known := catalog()[word]
	if !known {
		return b.refuse(cmd, parsed, word, Refusal{Status: 400, Code: "unknown_command",
			Message: "This machine does not know that Cloud command.", fixedCopy: true})
	}
	mutating = !o.read
	if (word == "peer-inbox" || word == "sessions.list") && !b.contentReadChannel(cmd) {
		return b.refuse(cmd, parsed, word, Refusal{Status: 403, Code: "read_only_channel",
			Message: "This Cloud channel accepts only pinned Session content reads.", fixedCopy: true})
	}
	if b.contentReadChannel(cmd) {
		return b.serveContentRead(ctx, cmd, parsed, o)
	}
	if word == "session-receipt" {
		return b.sessionReceipt(ctx, cmd, parsed)
	}
	if o.read {
		return b.serveRead(ctx, cmd, parsed, o)
	}
	return b.serveCommand(ctx, cmd, parsed, o)
}

func (b Bridge) contentReadChannel(cmd Command) bool {
	return b.MachineID != "" && cmd.Channel == "r/"+ChannelSegment(b.MachineID)
}

func botContentReadWord(word string) bool {
	switch word {
	case "project-assistants.discovery", "project-assistants.view", "project-assistants.list", "project-assistants.projects", "project-assistants.group-history", "project-assistants.groups", "project-assistants.history", "project-assistants.events", "project-assistants.attachment", "project-assistants.output", "project-assistants.input", "project-assistants.output-thumb", "project-assistants.artifact-view", "project-assistants.artifact-asset", "project-assistants.handoff-card", "project-assistants.dev-servers", "project-assistants.dev-server-logs", "project-assistants.commands", "project-assistants.command-output", "project-assistants.memory-view", "project-assistants.get", "project-assistants.status":
		return true
	default:
		return false
	}
}

func botContentReadKeepsMachineID(word string) bool {
	switch word {
	case "project-assistants.discovery", "project-assistants.list", "project-assistants.projects", "project-assistants.groups", "project-assistants.attachment", "project-assistants.output", "project-assistants.input", "project-assistants.output-thumb", "project-assistants.artifact-view", "project-assistants.artifact-asset", "project-assistants.handoff-card", "project-assistants.memory-view", "project-assistants.get":
		return true
	default:
		return false
	}
}

func contentReadWord(word string) bool {
	if botContentReadWord(word) {
		return true
	}
	switch word {
	case "native-terminal-screen", "session-codegraph", "info", "transcript", "skills", "image", "git", "git-diff", "outputs", "output-file", "screen", "agent", "shell", "documents", "document", "video", "peer-inbox", "sessions.list":
		return true
	default:
		return false
	}
}

// serveContentRead is the only machine-side entrance from the read_transcript
// rail. The exact decoded operation, fixed execution and current viewer cap
// must all be established before the local router sees anything.
func (b Bridge) serveContentRead(ctx context.Context, cmd Command, parsed body, o op) Answer {
	if cmd.Class != ClassCtl || !o.read || !contentReadWord(o.name) {
		return b.refuse(cmd, parsed, o.name, Refusal{Status: 403, Code: "read_only_channel",
			Message: "This Cloud channel accepts only pinned Session content reads.", fixedCopy: true})
	}
	if machine, ok := parsed.nonEmpty("machine_id"); !ok || machine != b.MachineID {
		return b.refuse(cmd, parsed, o.name, Refusal{Status: 409, Code: "wrong_machine",
			Message: "This Cloud request addresses another machine.", fixedCopy: true})
	}
	// The r/ body repeats the machine id for a fixed three-part destination.
	// Words whose own decoder already names machine_id keep it; other ctl/
	// decoders do not accept that field, so strip it after checking the channel.
	local := parsed
	if !botContentReadKeepsMachineID(o.name) {
		local = make(body, len(parsed)-1)
		for key, value := range parsed {
			if key != "machine_id" {
				local[key] = value
			}
		}
	}
	p, ok := o.decode(local)
	if !ok {
		return b.refuse(cmd, parsed, o.name, Refusal{Status: 400, Code: "malformed_read",
			Message: "This Cloud read is malformed.", fixedCopy: true})
	}
	if o.name == "info" && p.parts != "full" && p.parts != "summary" && p.parts != "remote-permission" {
		return b.contentReadAnswer(cmd, p, b.publish(cmd, p, Refusal{Status: 403, Code: "read_only_channel",
			Message: "This Cloud channel accepts only pinned Session content reads.", fixedCopy: true}, nil))
	}
	if o.name == "peer-inbox" {
		p.id = b.MachineID
	}
	if o.name == "sessions.list" || botContentReadWord(o.name) {
		p.target = MachineReplySession
		if refusal, denied := b.authorizeTranscript(ctx, cmd.Sender, cmd.VerifiedKey); denied {
			return b.contentReadAnswer(cmd, p, b.publish(cmd, p, refusal, nil))
		}
		answer := b.route(ctx, cmd, p, o)
		// A roster revocation during the read wins before the encrypted
		// presentation leaves this machine, just as for pinned Session content.
		if refusal, denied := b.authorizeTranscript(ctx, cmd.Sender, cmd.VerifiedKey); denied {
			answer = b.publish(cmd, p, refusal, nil)
		}
		return b.contentReadAnswer(cmd, p, answer)
	}
	if p.executionGeneration == "" {
		return b.contentReadAnswer(cmd, p, b.publish(cmd, p, Refusal{Status: 400, Code: "execution_target_required",
			Message: "This content read needs the selected Session execution.", fixedCopy: true}, nil))
	}
	if refusal, denied := b.authorizeTranscript(ctx, cmd.Sender, cmd.VerifiedKey); denied {
		return b.contentReadAnswer(cmd, p, b.publish(cmd, p, refusal, nil))
	}
	return b.contentReadAnswer(cmd, p, b.route(ctx, cmd, p, o))
}

// contentReadAnswer binds a t/ answer to the request that produced it. A
// viewer may have two reads with the same `read` name in flight across a
// restarted Session; the channel and name alone cannot distinguish them.
// These fields are inside the machine-signed ciphertext, not relay metadata.
func (b Bridge) contentReadAnswer(cmd Command, p plan, answer Answer) Answer {
	if !answer.Published() {
		return answer
	}
	var body map[string]any
	if err := json.Unmarshal(answer.Payload, &body); err != nil || body == nil {
		return Answer{Status: 502, Code: "read_failed", Subject: p.target}
	}
	body["machine_id"] = b.MachineID
	body["session_id"] = p.target
	body["seq"] = cmd.Sequence
	if p.executionGeneration != "" {
		body["expected_generation"] = p.executionGeneration
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return Answer{Status: 502, Code: "read_failed", Subject: p.target}
	}
	answer.Payload = encoded
	if view := p.local.Query["view"]; strings.HasPrefix(view, "delta-v1z") || strings.HasPrefix(view, "tools-v1z") || strings.HasPrefix(view, "tool-v1z:") || strings.HasPrefix(view, "tools-v2z") || strings.HasPrefix(view, "entry-v1z:") {
		answer.Payload = gzipReadPayload(encoded)
	}
	return answer
}

// serveRead answers one of the effect-free words.
//
// Reads follow their own authorization policy and can run for a readonly device.
func (b Bridge) serveRead(ctx context.Context, cmd Command, parsed body, o op) Answer {
	// A read rides the command channel and therefore its class, which is what
	// the relay bills and what the envelope pins. `dispatch` is a command
	// class and never a read.
	if cmd.Class != ClassCtl {
		return b.refuse(cmd, parsed, o.name, Refusal{Status: 400, Code: "malformed_read",
			Message: "This Cloud read is malformed.", fixedCopy: true})
	}
	plan, ok := o.decode(parsed)
	if !ok {
		return b.refuse(cmd, parsed, o.name, Refusal{Status: 400, Code: "malformed_read",
			Message: "This Cloud read is malformed.", fixedCopy: true})
	}
	if o.sessions {
		return b.stateSessions(ctx, cmd, parsed, plan)
	}
	if o.route == nil {
		// A word this vocabulary knows and this daemon cannot answer. The body
		// decoded, so unlike the Swift bridge's unknown-word branch this one
		// knows exactly which waiter is owed the news, and publishes it there
		// rather than announcing a notice the browser never hears. The code is
		// the Swift bridge's, because it is the code the hosted console learns
		// from: `machineLacks` stops it asking this machine for the word again.
		return b.publish(cmd, plan, Refusal{Status: 400, Code: "unknown_command",
			Message: "This machine does not know that Cloud command.", fixedCopy: true}, nil)
	}
	if o.name == "api-performance" || o.name == "refusal-stats" {
		// Machine history stays on the machine and crosses only to its verified
		// paired reader. Recheck key, capability and revocation after the read.
		if refusal, denied := b.authorizeTranscript(ctx, cmd.Sender, cmd.VerifiedKey); denied {
			return b.publish(cmd, plan, refusal, nil)
		}
		answer := b.route(ctx, cmd, plan, o)
		if refusal, denied := b.authorizeTranscript(ctx, cmd.Sender, cmd.VerifiedKey); denied {
			return b.publish(cmd, plan, refusal, nil)
		}
		return answer
	}
	return b.route(ctx, cmd, plan, o)
}

// stateSessions answers `sessions.snapshot` once the rows it names are on
// their way. The rows travel on their own `s/` channels, ahead of this answer
// on the same socket, so a page that reads the ids here and finds a row
// missing is looking at a row that was lost, not one still to come.
func (b Bridge) stateSessions(ctx context.Context, cmd Command, parsed body, p plan) Answer {
	if b.Sessions == nil && b.SessionsFor == nil {
		return b.publish(cmd, p, Refusal{Status: 400, Code: "unknown_command",
			Message: "This machine does not know that Cloud command.", fixedCopy: true}, nil)
	}
	word, _ := parsed.str("type")
	if word == sessionsRowWord {
		row, _ := parsed.str("row")
		if b.SessionRow == nil {
			return b.publish(cmd, p, Refusal{Status: 400, Code: "unknown_command",
				Message: "This machine does not know that Cloud command.", fixedCopy: true}, nil)
		}
		stated, refusal := b.SessionRow(ctx, cmd.Sender, row)
		if refusal != nil {
			return b.publish(cmd, p, *refusal, nil)
		}
		return b.statedAnswer(cmd, p, stated)
	}
	first := word == sessionsSnapshotInitialWord
	if word == sessionsSnapshotWord {
		first = true // An older viewer sends no attempt bit.
		if value, present := parsed["initial"]; present {
			first = value.(bool)
		}
	}
	var stated SessionsStated
	var refusal *Refusal
	if b.SessionsFor != nil {
		stated, refusal = b.SessionsFor(ctx, cmd.Sender, first)
	} else {
		stated, refusal = b.Sessions(ctx)
	}
	if refusal != nil {
		return b.publish(cmd, p, *refusal, nil)
	}
	return b.statedAnswer(cmd, p, stated)
}

// statedAnswer is `{"sessions":[ids],"complete":bool}`, after the rows went
// out, with `"row"` beside them when a `sessions.row` pass had the Session and
// `"snapshot_generation"` when the pass stated its ss/ marker.
func (b Bridge) statedAnswer(cmd Command, p plan, stated SessionsStated) Answer {
	ids := stated.IDs
	if ids == nil {
		ids = []string{}
	}
	answer := map[string]any{"sessions": ids, "complete": stated.Complete}
	if len(stated.Row) > 0 {
		answer["row"] = stated.Row
	}
	if stated.Generation != "" {
		answer["snapshot_generation"] = stated.Generation
	}
	body, err := json.Marshal(answer)
	if err != nil {
		return b.publish(cmd, p, Refusal{Status: 502, Code: "read_failed",
			Message: "This read could not be answered.", fixedCopy: true, Layer: layerRoute}, nil)
	}
	return b.publish(cmd, p, Refusal{}, body)
}

// serveCommand answers one of the words that can change something.
//
// The gate comes before the body. A device that may not write is told so
// whether or not it spelled its request correctly, and a body it was never
// allowed to have acted on is not parsed for its benefit.
func (b Bridge) serveCommand(ctx context.Context, cmd Command, parsed body, o op) Answer {
	if o.writeGate && !b.allowCommands() {
		return b.refuse(cmd, parsed, o.name, Refusal{Status: 403, Code: "cloud_commands_disabled",
			Message: "Cloud commands are disabled on this machine.", fixedCopy: true})
	}
	// A command rides the class its envelope was sealed under, and every word
	// but `dispatch` rides `ctl`. A body that reads perfectly under the wrong
	// class is malformed: the class is what the relay bills and what the
	// envelope pins, so it is a fact about the request rather than a detail.
	if !o.anyClass && cmd.Class != ClassCtl {
		return b.refuse(cmd, parsed, o.name, Refusal{Status: 400, Code: "malformed_command",
			Message: "This Cloud command is malformed.", fixedCopy: true})
	}
	decode := parsed
	var generation string
	if b.EnforceSessionReceipts && sessionMutation(o.name) {
		var valid bool
		generation, valid = executionGeneration(parsed["execution_generation"])
		if !valid {
			return b.refuse(cmd, parsed, o.name, Refusal{Status: 400, Code: "execution_generation_required",
				Message: "This action needs the session's current execution generation."})
		}
		decode = make(body, len(parsed)-1)
		for k, v := range parsed {
			if k != "execution_generation" {
				decode[k] = v
			}
		}
	}
	plan, ok := o.decode(decode)
	if !ok {
		return b.refuse(cmd, parsed, o.name, Refusal{Status: 400, Code: "malformed_command",
			Message: "This Cloud command is malformed.", fixedCopy: true})
	}
	if b.EnforceSessionReceipts && sessionMutation(o.name) && plan.request == "" {
		return b.refuse(cmd, parsed, o.name, Refusal{Status: 400, Code: "idempotency_key_required",
			Message: "This action needs an Idempotency-Key."})
	}
	// Admission may have waited. Re-read every revocable authority here, at
	// the point of no return, instead of reusing what was true when this
	// arrived.
	if refusal, denied := b.authorize(ctx, cmd.Sender, cmd.VerifiedKey, o.writeGate); denied {
		return b.publish(cmd, plan, refusal, nil)
	}
	if o.refusal != nil {
		return b.publish(cmd, plan, *o.refusal, nil)
	}
	if o.guard != nil {
		if refusal := o.guard(plan); refusal != nil {
			return b.publish(cmd, plan, *refusal, nil)
		}
	}
	if o.name == viewerEventsWord {
		return b.viewerEvents(cmd, plan)
	}
	if o.route == nil {
		return b.publish(cmd, plan, Refusal{Status: 400, Code: "unknown_command",
			Message: "This machine does not know that Cloud command.", fixedCopy: true}, nil)
	}
	if b.EnforceSessionReceipts && sessionMutation(o.name) {
		return b.sessionCommand(ctx, cmd, parsed, plan, o, generation)
	}
	return b.route(ctx, cmd, plan, o)
}

// route asks this machine and turns its answer into a payload.
func (b Bridge) route(ctx context.Context, cmd Command, plan plan, o op) Answer {
	if b.Router == nil {
		return b.publish(cmd, plan, Refusal{Status: 503, Code: "router_unavailable",
			Message: "This machine's own routes are not reachable from its Cloud bridge.", fixedCopy: true,
			Layer: layerRoute}, nil)
	}
	if machineOnlyWords[o.name] && b.senderInvited(ctx, cmd) {
		return b.publish(cmd, plan, Refusal{Status: 403, Code: "invited_browser_machine_word",
			Message: "An invited browser cannot do that on this machine.", fixedCopy: true}, nil)
	}
	req := o.route(plan)
	if o.name == "screen" && req.Query["suggestion"] != "" {
		// A suggested reply spends the acting user's machine quota. A grant
		// for transcript and screen reads alone cannot start it.
		if refusal, denied := b.authorize(ctx, cmd.Sender, cmd.VerifiedKey, true); denied {
			return b.publish(cmd, plan, refusal, nil)
		}
	}
	if req.Header == nil {
		req.Header = map[string]string{}
	}
	if plan.executionGeneration != "" {
		req.Header["X-Clawdline-Target-Machine"] = b.MachineID
		req.Header["X-Clawdline-Execution-Generation"] = plan.executionGeneration
	}
	// A retried request is not a second effect. The viewer's own request id is
	// the key when it named one, because that is the identity it will retry
	// under; without one, the envelope's sender and sequence are, which are
	// unique per viewer per request by the protocol's own replay rule.
	if _, taken := req.Header["Idempotency-Key"]; !taken && req.Method != "GET" {
		req.Header["Idempotency-Key"] = idempotencyKey(cmd, plan)
	}
	// Every viewer on the account reaches the routes holding this machine's
	// own credential, so the sender is what makes one phone's subscriptions
	// and receipts its own rather than the whole account's.
	req.Viewer, req.ViewerKey = cmd.Sender, cmd.VerifiedKey
	if o.writeGate {
		ctx = app.WithOperationCheck(ctx, func() error {
			if refusal, denied := b.authorize(ctx, cmd.Sender, cmd.VerifiedKey, true); denied {
				return app.Refusal{Code: refusal.Code, Detail: refusal.Message}
			}
			return nil
		})
	}
	res, err := b.Router.Do(ctx, req)
	if err != nil {
		return b.publish(cmd, plan, Refusal{Status: 502, Code: "route_failed",
			Message: "This machine could not answer that.", fixedCopy: true, Layer: layerRoute}, nil)
	}
	if plan.executionGeneration != "" && o.read {
		// The local route checked the target before reading. Recheck after the
		// read as well: a terminal can restart under the same ID while Git,
		// screen, agent, or document content is being collected.
		if b.AdmitExecution == nil {
			return b.publish(cmd, plan, executionRefusal(errors.New("execution_check_unavailable")), nil)
		}
		if err := b.AdmitExecution(ctx, b.MachineID, plan.target, plan.executionGeneration); err != nil {
			return b.publish(cmd, plan, executionRefusal(err), nil)
		}
		// A revocation while the local route was reading content must win
		// before that content is sealed for the viewer.
		var refusal Refusal
		var denied bool
		if b.contentReadChannel(cmd) {
			refusal, denied = b.authorizeTranscript(ctx, cmd.Sender, cmd.VerifiedKey)
		} else {
			refusal, denied = b.authorize(ctx, cmd.Sender, cmd.VerifiedKey, false)
		}
		if denied {
			return b.publish(cmd, plan, refusal, nil)
		}
	}
	return b.answer(cmd, plan, o, res)
}

// allowCommands rechecks connection-level operation access and fails closed.
func (b Bridge) allowCommands() bool {
	if b.AllowCommands == nil {
		return false
	}
	return b.AllowCommands()
}

// authorize is the Swift app's refreshAuthorizationRefusal, in its order: the
// clock, then whether the roster could be read at all, then whether it holds
// this sender, then the switch. Each is a different sentence because each
// sends the person somewhere different.
func (b Bridge) authorize(ctx context.Context, sender string, verifiedKey ed25519.PublicKey, requiresWriteGate bool) (Refusal, bool) {
	a := Authority{ClockReady: true, RosterReadable: true, RosterAllowsSender: true,
		WriteGateAllows: !requiresWriteGate || b.allowCommands()}
	if b.Authority != nil {
		a = b.Authority(ctx, sender, verifiedKey, requiresWriteGate)
	}
	return authorityRefusal(a)
}

func (b Bridge) authorizeTranscript(ctx context.Context, sender string, verifiedKey ed25519.PublicKey) (Refusal, bool) {
	if b.TranscriptAuthority == nil {
		return Refusal{Status: 503, Code: "read_transcript_unavailable",
			Message: "This machine cannot check transcript permissions now.", fixedCopy: true}, true
	}
	return contentReadRefusal(b.TranscriptAuthority(ctx, sender, verifiedKey))
}

func contentReadRefusal(a Authority) (Refusal, bool) {
	if refusal, denied := authorityRefusal(a); denied {
		return refusal, true
	}
	if !a.ReadTranscriptAllows {
		return Refusal{Status: 403, Code: "read_transcript_required",
			Message: "This device cannot read Session content.", fixedCopy: true}, true
	}
	return Refusal{}, false
}

func authorityRefusal(a Authority) (Refusal, bool) {
	switch {
	case !a.ClockReady:
		detail := map[string]any{}
		if a.ClockReason != "" {
			detail["reason"] = a.ClockReason
		}
		if a.ClockClearsInMS > 0 {
			detail["clears_in_ms"] = a.ClockClearsInMS
		}
		return Refusal{Status: 503, Code: "command_clock_uncertain",
			Message: "This machine is still confirming the time; try again shortly.", fixedCopy: true,
			Detail: detail}, true
	case !a.RosterReadable:
		return Refusal{Status: 503, Code: "command_roster_unreadable",
			Message: "This machine could not read its paired devices.", fixedCopy: true}, true
	case !a.RosterAllowsSender:
		return Refusal{Status: 403, Code: "unknown_sender",
			Message: "This machine does not recognise this device.", fixedCopy: true}, true
	case !a.WriteGateAllows:
		return Refusal{Status: 403, Code: "cloud_commands_disabled",
			Message: "Cloud commands are disabled on this machine.", fixedCopy: true}, true
	}
	if a.ViewerReadOnly {
		return Refusal{Status: 403, Code: "viewer_read_only", Message: "This device may read, and not send.", fixedCopy: true}, true
	}
	return Refusal{}, false
}

// idempotencyKey is what a retry of this request must collide with.
func idempotencyKey(cmd Command, plan plan) string {
	if plan.request != "" {
		return plan.request
	}
	var out strings.Builder
	out.WriteString("cloud:")
	out.WriteString(cmd.Sender)
	out.WriteString(":")
	out.WriteString(itoa(int64(cmd.Sequence)))
	return out.String()
}

// ChannelSegment is the one channel-segment encoder in internal/domain/cloud,
// named here as well because this package and the publisher already spell it
// cloudops.ChannelSegment. It is the same function, not a copy, and a function
// rather than a variable so nothing can reassign it and let the publisher and
// the viewer encode differently.
func ChannelSegment(value string) string { return domaincloud.ChannelSegment(value) }

// senderInvited asks the machine's authority whether this sender is an
// invited browser. No authority (tests, a bridge with no link) is not one.
func (b Bridge) senderInvited(ctx context.Context, cmd Command) bool {
	if b.Authority == nil {
		return false
	}
	return b.Authority(ctx, cmd.Sender, cmd.VerifiedKey, false).Invited
}
