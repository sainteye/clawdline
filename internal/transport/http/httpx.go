package http

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Body bounds shared by the core and extracted HTTP feature modules.
const (
	SendBodyLimit            = sendBodyLimit
	SettingsRequestBodyLimit = settingsRequestBodyLimit
)

// WriteJSON encodes one JSON contract payload with application/json Content-Type.
func WriteJSON(w http.ResponseWriter, v any) { writeJSON(w, v) }

// WriteJSONStatus encodes a JSON payload with the specified status.
func WriteJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteRefusal writes a standard refusal response eligible for catalog lookup.
func WriteRefusal(w http.ResponseWriter, status int, code, detail string) {
	writeRefusal(w, status, code, detail)
}

// WriteRawRefusal writes a refusal whose detail is runtime-assembled and never
// matched against the fixed catalog.
func WriteRawRefusal(w http.ResponseWriter, status int, code, detail string) {
	writeRawRefusal(w, status, code, detail)
}

// WriteRefusalAbout writes a refusal carrying extra target metadata.
func WriteRefusalAbout(w http.ResponseWriter, status int, code, detail string, about contract.Refusal) {
	writeRefusalAbout(w, status, code, detail, about)
}

// WriteNoSuchRoute writes the standard 501 not_implemented response naming the route.
func WriteNoSuchRoute(w http.ResponseWriter, r *http.Request) { writeNoSuchRoute(w, r) }

// WriteAuthRefusal writes a refusal on an authentication/method failure path.
func WriteAuthRefusal(w http.ResponseWriter, status int, code, detail string, extra ...map[string]any) {
	writeAuthRefusal(w, status, code, detail, extra...)
}

// MarkRefusal records both refusal code and rule tag on the wrapping counting writer.
func MarkRefusal(w http.ResponseWriter, code, rule string) { markRefusal(w, code, rule) }

// MarkRefusalCode records a refusal code on the wrapping counting writer.
func MarkRefusalCode(w http.ResponseWriter, code string) { markRefusalCode(w, code) }

// MarkRefusalRule records a refusal rule tag on the wrapping counting writer.
func MarkRefusalRule(w http.ResponseWriter, rule string) { markRefusalRule(w, rule) }

// FixedRefusalKey returns the productcopy catalog key for a fixed refusal sentence.
func FixedRefusalKey(detail string) string { return fixedRefusalKey(detail) }

// MarkFixedRefusalKey records the catalog provenance of a nested refusal.
func MarkFixedRefusalKey(w http.ResponseWriter, key string) { markFixedRefusalKey(w, key) }

// RoutePath returns the cleaned, canonical request path seen by the gate and mux.
func RoutePath(r *http.Request) string { return routePath(r) }

// ReadObjectBody reads the JSON object used by the legacy device endpoints.
func ReadObjectBody(r *http.Request) map[string]any { return readBody(r) }

// RequestAccess is the exported read-only view of the gate's authentication verdict
// attached to a request context.
type RequestAccess struct {
	inner   access
	present bool
}

// AccessOf returns the gate authentication context attached to r.
func AccessOf(r *http.Request) RequestAccess { return AccessFromContext(r.Context()) }

// AccessFromContext returns the gate verdict for an in-process request callback.
func AccessFromContext(ctx context.Context) RequestAccess {
	a, ok := ctx.Value(accessKey{}).(access)
	return RequestAccess{inner: a, present: ok}
}

// Present reports whether an access verdict was attached to the request.
func (a RequestAccess) Present() bool { return a.present }

// IsMachine reports whether the request authenticated with the orchestrator token
// on a machine-scoped route.
func (a RequestAccess) IsMachine() bool { return a.inner.machine }

// IsLocalBearer reports whether the request used a bare Authorization: Bearer local token.
func (a RequestAccess) IsLocalBearer() bool { return a.inner.localBearer }

// HasGate reports whether the request passed through an initialized gate.
func (a RequestAccess) HasGate() bool { return a.inner.gate != nil && a.inner.gate.auth != nil }

// Verdict returns the initial auth verdict recorded by the gate.
func (a RequestAccess) Verdict() auth.Verdict { return a.inner.verdict }

// Revalidate re-checks the verdict against the live device authority (catching revocations).
func (a RequestAccess) Revalidate() auth.Verdict {
	if !a.HasGate() {
		return auth.Verdict{}
	}
	return a.inner.gate.auth.Revalidate(a.inner.verdict)
}

// HoldsDevice reports whether the live device authority currently holds deviceID.
func (a RequestAccess) HoldsDevice(deviceID string) (auth.Device, bool) {
	if !a.HasGate() {
		return auth.Device{}, false
	}
	return a.inner.gate.auth.Holds(deviceID)
}

// HasPassword reports whether the gate's auth authority has a password configured.
func (a RequestAccess) HasPassword() bool {
	return a.HasGate() && a.inner.gate.auth.HasPassword()
}

// MachineAuthed reports whether r carried the orchestrator credential on a machine-scoped route.
func MachineAuthed(r *http.Request) bool { return machineAuthed(r) }

// MaySend reports whether r's verdict holds the Send capability.
func MaySend(r *http.Request) bool { return maySend(r) }

// RequireLocal enforces that r carries this machine's own local token.
func RequireLocal(w http.ResponseWriter, r *http.Request) bool { return requireLocal(w, r) }

// WriteRawAuthRefusal writes an authentication-path refusal whose detail is
// runtime-assembled and never matched against the fixed catalog.
func WriteRawAuthRefusal(w http.ResponseWriter, status int, code, detail string) {
	writeRawAuthRefusal(w, status, code, detail)
}

// WriteBrokerRefusal writes a broker refusal envelope, carrying its extras.
func WriteBrokerRefusal(w http.ResponseWriter, ref orchestrator.Refusal) { writeBrokerRefusal(w, ref) }

// WriteBrokerError writes a broker refusal or an internal failure.
func WriteBrokerError(w http.ResponseWriter, err error) { writeBrokerError(w, err) }

// WriteActionRefusal encodes a refusal from a Session action or lookup.
func WriteActionRefusal(w http.ResponseWriter, err error) { writeActionRefusal(w, err) }

// DecodeSegment percent-decodes one route path segment.
func DecodeSegment(segment string) string { return decodeSegment(segment) }

// ExtractRefusalCode returns the error code in a refusal response body.
func ExtractRefusalCode(body []byte) string { return extractRefusalCode(body) }

// PersonPrincipal names the credential-derived principal of r.
func PersonPrincipal(r *http.Request) string { return personPrincipal(r) }

// JudgedAsDevice reports whether the gate judged r as a paired device.
func JudgedAsDevice(r *http.Request) bool { return judgedAsDevice(r) }

// NarrativeProvider is the AI provider r's viewer chose for narrative turns.
func NarrativeProvider(_ *http.Request) string { return "codex" }

// ActorOf names the caller a receipt is filed under.
func ActorOf(r *http.Request) string { return actorOf(r) }

// CanonicalPolicyPath is the decoded path the route policy table matches.
func CanonicalPolicyPath(p string) string { return canonicalPolicyPath(p) }

// ViewerPrincipal identifies the local or Cloud viewer that owns a receipt.
func ViewerPrincipal(r *http.Request) string { return viewerPrincipal(r) }

// RequestActor returns the actor identity used for per-device receipts.
func RequestActor(r *http.Request) string { return actorOf(r) }

// RequestDigest is the digest a receipt is filed under.
func RequestDigest(parts ...[]byte) string { return requestDigest(parts...) }

// Receipted answers one request under its receipt in st: the first time by
// running body, every later time with what that first time answered.
func Receipted(st *store.Store, w http.ResponseWriter, r *http.Request, k store.ReceiptKey, digest string,
	file func(status int) bool, body func(http.ResponseWriter)) {
	receiptedOn(st, w, r, k, digest, store.ReceiptPolicy{}, file, nil, body)
}

// Receipted answers one request under its durable receipt (see receipted).
func (s *Server) Receipted(w http.ResponseWriter, r *http.Request, k store.ReceiptKey, digest string,
	file func(status int) bool, body func(http.ResponseWriter)) {
	s.receipted(w, r, k, digest, file, body)
}

// ReceiptedOver answers requests under durable receipts kept in st, for a
// feature module served without a Server (its tests).
func ReceiptedOver(st *store.Store) func(w http.ResponseWriter, r *http.Request, k store.ReceiptKey, digest string,
	file func(status int) bool, body func(http.ResponseWriter)) {
	return (&Server{store: st}).receipted
}

// SchedulerTick is the daemon clock's period: a minute, or CLAWDLINE_NEXT_TICK.
func SchedulerTick() time.Duration { return schedulerTick() }

// WithoutRequestAccess clears the human verdict before a trusted in-process operation.
func WithoutRequestAccess(ctx context.Context) context.Context {
	return context.WithValue(ctx, accessKey{}, struct{}{})
}

// FromGate reports whether this request was authenticated by the supplied live gate.
func (a RequestAccess) FromGate(g *GateHandle) bool {
	return a.HasGate() && g != nil && a.inner.gate == g.gate
}

// GateForConfig returns the shared gate used by the core and standalone routers.
func GateForConfig(cfg config.Config) *GateHandle { return &GateHandle{gate: gateForConfig(cfg)} }

// ReadLocalToken reads an existing token without provisioning one.
func (g *GateHandle) ReadLocalToken() (string, error) {
	if g.gate.err != nil {
		return "", g.gate.err
	}
	return g.gate.files.ReadLocalToken()
}

const (
	// CommandBodyLimit is the default limit used by the command router.
	CommandBodyLimit = commandBodyLimit
)

// LoopbackHost reports whether the request addressed a loopback host.
func LoopbackHost(header string) bool { return loopbackHost(header) }

// LoopbackPeer reports whether the request came from a loopback address.
func LoopbackPeer(remote string) bool { return loopbackPeer(remote) }

// LegacyStateDirs returns the retired app's configured locations for portable readers.
func LegacyStateDirs() []string { return swiftDirs() }

// WorkKey reads and validates a request's work receipt key.
func WorkKey(w http.ResponseWriter, r *http.Request, principal string) (store.ReceiptKey, bool) {
	return workKey(w, r, principal)
}

// ClaimReceipt claims a durable request, or returns its existing answer.
func ClaimReceipt(st *store.Store, w http.ResponseWriter, r *http.Request, k store.ReceiptKey, digest string,
	p store.ReceiptPolicy, mismatch string) (*store.ReceiptAnswer, bool) {
	return claimOnce(st, w, r, k, digest, p, mismatch)
}

// WriteReceiptReplay writes a previously filed durable answer.
func WriteReceiptReplay(w http.ResponseWriter, a *store.ReceiptAnswer) { writeReceiptReplay(w, a) }

// NoteReading returns a capacity reading for a bound with no retained occupancy.
func NoteReading(note string) func() capacity.Reading { return noteReading(note) }

// ExecutionFingerprint pins a Session to the execution observed in its row.
func ExecutionFingerprint(item session.Session) string {
	return executionFingerprint(item, liveOf(item))
}

// WireIcon projects a project icon into the shared HTTP contract.
func WireIcon(grid icon.Grid) *contract.Icon { return wireIcon(grid) }

// UnauthorizedMessage explains which local credentials are recognized.
const UnauthorizedMessage = unauthorizedMessage

// SessionVerbIs matches one method and verb without decoding a path separator.
func SessionVerbIs(r *http.Request, verb string, methods ...string) (string, bool) {
	return sessionVerbIs(r, verb, methods...)
}

// loopbackHost is a Host header naming this machine by a loopback name, with
// any port. The Tailscale name is not one.
func loopbackHost(header string) bool {
	host := strings.ToLower(strings.TrimSpace(header))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	switch host {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// loopbackPeer is a connection from this machine. An in-process request has
// no peer at all, and is not one.
func loopbackPeer(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// decodeSegment percent-decodes one path segment, keeping the spelling as
// written when it is not a valid encoding — the original's
// `removingPercentEncoding ?? raw`. A segment that does not decode is then
// refused by the segment rules like any other name, rather than answering a
// different question.
func decodeSegment(segment string) string {
	if out, err := url.PathUnescape(segment); err == nil {
		return out
	}
	return segment
}
