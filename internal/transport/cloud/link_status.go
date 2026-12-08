package cloud

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
)

// StateOff is the state of a link whose switch is off.
const StateOff = "off"

const (
	// LineOpenRetryFirstSecondsLimit is the wait before the first retry of a
	// failed Open; each later failure doubles it.
	LineOpenRetryFirstSecondsLimit = 5
	// LineOpenRetryMaxSecondsLimit is the longest wait between two retries.
	LineOpenRetryMaxSecondsLimit = 300
)

// OpenRetryDelay is how long to wait after the failures-th consecutive failed
// Open before trying again: the first rung, doubled per failure, capped.
func OpenRetryDelay(failures int) time.Duration {
	delay := LineOpenRetryFirstSecondsLimit * time.Second
	ceiling := LineOpenRetryMaxSecondsLimit * time.Second
	for i := 1; i < failures && delay < ceiling; i++ {
		delay *= 2
	}
	return min(delay, ceiling)
}

// Status is what `GET /v1/cloud/status` returns to the settings page.
type Status struct {
	Enabled            bool                    `json:"enabled"`
	Configured         bool                    `json:"configured"`
	Commands           bool                    `json:"commands"`
	TerminalDirect     bool                    `json:"terminal_direct"`
	DirectLocalNetwork bool                    `json:"direct_local_network"`
	State              string                  `json:"state"`
	RelayURL           string                  `json:"relay_url,omitempty"`
	APIBase            string                  `json:"api_base,omitempty"`
	Account            string                  `json:"account_id,omitempty"`
	MachineID          string                  `json:"machine_id,omitempty"`
	MachineName        string                  `json:"machine_name,omitempty"`
	Fingerprint        string                  `json:"fingerprint,omitempty"`
	LastClose          string                  `json:"last_close,omitempty"`
	LastCloseKind      string                  `json:"last_close_kind,omitempty"`
	LastError          string                  `json:"last_error,omitempty"`
	LastErrorAt        int64                   `json:"last_error_at,omitempty"`
	LastErrorKind      string                  `json:"last_error_kind,omitempty"`
	ConnectedSince     int64                   `json:"connected_since,omitempty"`
	TokenExpiresAt     int64                   `json:"token_expires_at,omitempty"`
	Connects           int                     `json:"connects"`
	Reconnects         int                     `json:"reconnects"`
	Published          int                     `json:"published"`
	Acked              int                     `json:"acked"`
	PublishErrors      int                     `json:"publish_errors"`
	InboundTotal       int                     `json:"inbound_total"`
	InboundDropped     map[string]int          `json:"inbound_dropped,omitempty"`
	Answered           int                     `json:"answered"`
	Refused            int                     `json:"refused"`
	QueueRefused       int                     `json:"queue_refused"`
	QueueUnanswered    int                     `json:"queue_unanswered"`
	Commandset         []string                `json:"commandset,omitempty"`
	Devices            []Viewer                `json:"devices,omitempty"`
	PinnedReadable     bool                    `json:"pinned_readable"`
	PinnedError        string                  `json:"pinned_error,omitempty"`
	RosterReadable     bool                    `json:"roster_readable"`
	Pairing            enrollment.PairingState `json:"pairing"`
}

// Viewer is one device allowed to read this machine through Cloud.
type Viewer struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind,omitempty"`
	Name        string   `json:"name,omitempty"`
	Scope       string   `json:"scope,omitempty"`
	Caps        []string `json:"caps,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	Pinned      bool     `json:"pinned"`
	PairedAt    int64    `json:"paired_at,omitempty"`
	Revoked     bool     `json:"revoked,omitempty"`
	RevokedAt   int64    `json:"revoked_at,omitempty"`
	Invited     bool     `json:"invited,omitempty"`
	ExpiresAt   int64    `json:"expires_at,omitempty"`
}

// Status is what the status route answers.
func (l *Link) Status() Status {
	directLocal := linkDirectLocalNetwork(l)
	l.mu.Lock()
	gen := l.gen
	lc := l.lifecycle
	out := Status{
		Enabled:            l.settings.Enabled,
		TerminalDirect:     l.settings.TerminalDirect,
		DirectLocalNetwork: directLocal,
		State:              lc.state,
		RelayURL:           l.settings.RelayURL,
		APIBase:            l.settings.APIBase,
		Account:            l.identity.AccountID,
		MachineID:          l.identity.MachineID,
		MachineName:        machineName(l.identity, l.settings, HostName(), runtime.GOOS),
		Fingerprint:        gen.fingerprint,
		LastError:          lc.lastErr,
		LastErrorKind:      lc.lastKind,
		Answered:           lc.answered,
		Refused:            lc.refused,
	}
	if !lc.lastErrAt.IsZero() {
		out.LastErrorAt = lc.lastErrAt.Unix()
	}
	l.mu.Unlock()

	out.Configured = l.identity.Valid()
	out.Commands = l.accessPolicy().allowCommands()
	out.Commandset = cloudops.Implemented()
	if gen.relay != nil {
		out.QueueRefused, out.QueueUnanswered = gen.relay.Refusals()
	}
	viewers := l.accessPolicy().viewerSummary()
	out.Devices = viewers.Devices
	out.PinnedReadable = viewers.PinnedReadable
	out.PinnedError = viewers.PinnedError
	out.RosterReadable = viewers.RosterReadable
	out.Pairing = enrollment.PairingState{Phase: enrollment.PairingIdle}
	if gen.transport != nil {
		out.State = gen.transport.State()
		snapshot := gen.transport.Status()
		out.LastClose = snapshot.LastClose
		out.LastCloseKind = snapshot.LastCloseKind
		out.Connects, out.Reconnects = snapshot.Connects, snapshot.Reconnects
		out.Published, out.Acked, out.PublishErrors = snapshot.Published, snapshot.Acked, snapshot.PublishErrors
		out.InboundTotal, out.InboundDropped = snapshot.InboundTotal, snapshot.InboundDropped
		if !snapshot.ConnectedSince.IsZero() {
			out.ConnectedSince = snapshot.ConnectedSince.Unix()
		}
		if !snapshot.TokenExpiresAt.IsZero() {
			out.TokenExpiresAt = snapshot.TokenExpiresAt.Unix()
		}
	}
	return out
}

// RotationOutcome is what a key rotation did, and what it cost.
type RotationOutcome struct {
	Fingerprint   string   `json:"fingerprint"`
	Previous      string   `json:"previous_fingerprint"`
	KeyEpoch      int      `json:"key_epoch"`
	IdentityEpoch int      `json:"identity_epoch"`
	Repair        []string `json:"repair,omitempty"`
	Reconnected   bool     `json:"reconnected"`
}

// ErrRotationUnconfirmed is a rotation nobody agreed to the cost of.
var ErrRotationUnconfirmed = errors.New("rotating this machine's signing key makes every paired browser re-pair")

// RotationCost answers what a rotation would break, without doing it.
func (l *Link) RotationCost() []string {
	if l.pinned == nil {
		return nil
	}
	devices, err := l.pinned.Devices()
	if err != nil {
		return nil
	}
	var out []string
	for _, device := range devices {
		if !device.Active() {
			continue
		}
		name := device.Fingerprint
		if device.DeviceID != "" {
			name = device.DeviceID + " (" + device.Fingerprint + ")"
		}
		out = append(out, name)
	}
	return out
}

// RotateSigningKey replaces this machine's Ed25519 identity.
func (l *Link) RotateSigningKey(ctx context.Context, confirm bool) (RotationOutcome, error) {
	if l.keys == nil || !l.identity.Valid() {
		return RotationOutcome{}, domaincloud.ErrPairingUnavailable
	}
	cost := l.RotationCost()
	if !confirm {
		return RotationOutcome{Repair: cost}, ErrRotationUnconfirmed
	}
	backend := l.backend()
	if cloudport.IsNilInterface(backend) {
		return RotationOutcome{Repair: cost}, errors.New("cloud link backend is not configured")
	}
	l.rotateMu.Lock()
	defer l.rotateMu.Unlock()

	l.mu.Lock()
	retired := l.lifecycle.retired
	l.mu.Unlock()
	if retired {
		return RotationOutcome{Repair: cost}, ErrLinkRetired
	}
	l.reconcilePendingDeviceKey(ctx)

	previous := l.Fingerprint()
	if cur, found, err := l.keys.DeviceKey(); err == nil && found {
		previous = cur.Fingerprint()
	}
	fresh, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		return RotationOutcome{Repair: cost}, err
	}
	pendingStore, hasPending := l.keys.(cloudport.PendingDeviceKeyStore)
	if hasPending {
		if err := pendingStore.SavePendingDeviceKey(fresh); err != nil {
			return RotationOutcome{Repair: cost}, fmt.Errorf("could not stage the replacement signing key before rotating: %w", err)
		}
	}
	rotated, err := backend.RotateMachineKey(ctx, l.settings.APIBase, l.identity.MachineCredential,
		l.identity.MachineID, fresh.PublicKey(), fresh.Fingerprint())
	if err != nil {
		// Leave pending custody staged on uncertain errors so startup or retry
		// reconciliation can compare against the control plane's accepted key.
		return RotationOutcome{Repair: cost}, err
	}
	saveErr := l.keys.SaveDeviceKey(fresh)
	if saveErr != nil {
		// Retry once immediately for transient local write errors before leaving
		// the staged pending key on disk for crash/restart reconciliation.
		saveErr = l.keys.SaveDeviceKey(fresh)
	}
	if saveErr != nil {
		wrapped := fmt.Errorf(
			"the control plane accepted the new key but this machine could not store it, "+
				"so it is now signing with a key the account has replaced: %w", saveErr)
		l.fail(wrapped)
		return RotationOutcome{Repair: cost}, wrapped
	}
	if hasPending {
		_ = pendingStore.ClearPendingDeviceKey()
	}
	l.logf("cloud: this machine's signing key is now %s (was %s)", fresh.Fingerprint(), previous)

	outcome := RotationOutcome{
		Fingerprint:   fresh.Fingerprint(),
		Previous:      previous,
		KeyEpoch:      rotated.KeyEpoch,
		IdentityEpoch: rotated.IdentityEpoch,
		Repair:        cost,
	}
	l.mu.Lock()
	l.lifecycle.signingVersion++
	l.gen.peerGen++
	l.gen.transport = nil
	l.gen.relay = nil
	l.gen.fingerprint = fresh.Fingerprint()
	stop := l.lifecycle.stopRun
	running := l.lifecycle.running
	l.mu.Unlock()
	if stop != nil {
		stop()
	}
	outcome.Reconnected = running
	return outcome, nil
}

// Retire marks this Link as superseded by a daemon reload after waiting for any
// in-flight signing-key rotation to finish persisting its key to disk.
func (l *Link) Retire() {
	if l == nil {
		return
	}
	l.rotateMu.Lock()
	defer l.rotateMu.Unlock()
	l.mu.Lock()
	l.lifecycle.retired = true
	stopRekey := l.gen.stopRekey
	l.mu.Unlock()
	if stopRekey != nil {
		stopRekey()
	}
}

// reconcilePendingDeviceKey resolves any staged signing key left on disk by an
// interrupted rotation against the control plane's accepted fingerprint.
func (l *Link) reconcilePendingDeviceKey(ctx context.Context) {
	if l == nil || l.keys == nil || !l.identity.Valid() {
		return
	}
	pendingStore, ok := l.keys.(cloudport.PendingDeviceKeyStore)
	if !ok {
		return
	}
	pending, found, err := pendingStore.PendingDeviceKey()
	if err != nil || !found {
		return
	}
	reader, ok := l.backend().(cloudport.MachineKeyReader)
	if !ok {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	remoteFP, _, err := reader.CurrentMachineKey(checkCtx, l.settings.APIBase, l.identity.MachineCredential, l.identity.MachineID)
	if err != nil || remoteFP == "" {
		return
	}
	if remoteFP == pending.Fingerprint() {
		if err := l.keys.SaveDeviceKey(pending); err != nil {
			l.logf("cloud: could not promote pending signing key %s: %v", pending.Fingerprint(), err)
			return
		}
		_ = pendingStore.ClearPendingDeviceKey()
		l.logf("cloud: recovered accepted signing key %s from pending custody", pending.Fingerprint())
		return
	}
	if cur, hasCur, curErr := l.keys.DeviceKey(); curErr == nil && hasCur && remoteFP == cur.Fingerprint() {
		_ = pendingStore.ClearPendingDeviceKey()
	}
}

func (l *Link) wrapGenerationRekey(rawRekey func([]byte) error) (func([]byte) error, func(cloudport.WireTransport), context.CancelFunc) {
	rekeyCtx, stopRekey := context.WithCancel(context.Background())
	var (
		mu sync.RWMutex
		tr cloudport.WireTransport
	)
	bind := func(t cloudport.WireTransport) {
		mu.Lock()
		tr = t
		mu.Unlock()
	}
	if l.opts.RawRekeyContext == nil && rawRekey == nil {
		return nil, bind, stopRekey
	}
	fn := func(raw []byte) error {
		if rekeyCtx.Err() != nil {
			return rekeyCtx.Err()
		}
		mu.RLock()
		cur := tr
		mu.RUnlock()
		if cur == nil || l.currentGeneration().transport != cur {
			return domaincloud.ErrRekey
		}
		if l.opts.RawRekeyContext != nil {
			return l.opts.RawRekeyContext(rekeyCtx, raw, func(answer []byte) error {
				if rekeyCtx.Err() != nil || l.currentGeneration().transport != cur {
					return domaincloud.ErrRekey
				}
				return cur.PublishRekeyAnswer(answer)
			})
		}
		return rawRekey(raw)
	}
	return fn, bind, stopRekey
}

func (l *Link) waitRewireBackoff(ctx context.Context, failures int, err error) bool {
	delay := OpenRetryDelay(failures)
	if l.opts.RewireRetryDelay != nil {
		delay = l.opts.RewireRetryDelay(failures)
	}
	l.logf("cloud: rewire failed (%v); retrying in %s", err, delay)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (l *Link) waitBotWorkerStop(botDone <-chan struct{}) {
	if botDone == nil {
		return
	}
	limit := l.opts.BotStopTimeout
	if limit <= 0 {
		limit = time.Duration(min(int64(15), capacity.Default(capacity.CloudReloadStopSeconds))) * time.Second
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-botDone:
	case <-timer.C:
		stopErr := fmt.Errorf("the Bot network worker did not stop within %s", limit)
		l.logf("cloud: %v", stopErr)
		l.fail(stopErr)
	}
}

// MachineName picks this machine's display name: first non-empty entry in
// given, then host name, finally a platform-specific unnamed label.
func MachineName(host, goos string, given ...string) string {
	for _, name := range given {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			return trimmed
		}
	}
	if name := hostAsName(host); name != "" {
		return name
	}
	return unnamedMachine(goos)
}

// HostName is this machine's host name, or "" when the system will not say.
func HostName() string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}
	return host
}

func machineName(identity cloudport.Identity, settings cloudport.Settings, host, goos string) string {
	return MachineName(host, goos, settings.MachineName, identity.Name)
}

func hostAsName(host string) string {
	name := strings.TrimSpace(host)
	name = strings.TrimSuffix(name, ".")
	name = strings.TrimSuffix(name, ".local")
	name = strings.TrimSpace(name)
	switch strings.ToLower(name) {
	case "", "localhost", "localhost.localdomain", "localhost.local":
		return ""
	}
	return name
}

func unnamedMachine(goos string) string {
	switch goos {
	case "darwin":
		return "Unnamed Mac"
	case "linux":
		return "Unnamed Linux machine"
	case "windows":
		return "Unnamed Windows machine"
	}
	return "Unnamed machine"
}
