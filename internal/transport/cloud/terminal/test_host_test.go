package terminal

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/app/terminals"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const (
	testConnection = "AAAAAAAAAAAAAAAAAAAAAA"
	testKeyID      = "rk-AQEBAQEBAQEBAQEBAQEBAQ"
)

var testRequestID = strings.Join([]string{"12345678", "1234", "4123", "8123", "123456789abc"}, "-")

type fakeSpoolRow struct {
	Seq     uint64
	Channel string
	Class   string
	Sealed  []byte
	Plain   []byte
	Out     cloudport.TerminalOutbound
}

type fakeTerminalHost struct {
	mu             sync.Mutex
	machineID      string
	directSettings cloudport.DirectSettings
	directLocalNet func() bool
	hasTransport   bool
	hasRelay       bool

	authorityMu      *sync.Mutex
	authorityFn      func(viewer string, withKey bool) (cloudport.TerminalVerdict, string)
	viewerAccessFn   func(viewer string) error
	pinnedViewerFn   func(viewer string) (string, bool)
	viewerScopeFn    func(viewer string) (string, bool, error)
	carrierPairingFn func(viewer string) bool
	directContentFn  func(viewer string) error

	signer       domaincloud.DeviceKey
	master       domaincloud.ContentKey
	masterKeyID  string
	contentEpoch *domaincloud.KeyEpoch
	publishErr   error

	seq      uint64
	rows     map[uint64]fakeSpoolRow
	rowOrder []uint64
	settled  map[uint64]bool

	terminalConnFn func(ctx context.Context, action, viewer, connection string, expires time.Time) error
	acceptDirectFn func(viewer string, raw []byte) bool

	replay        *domaincloud.ReplayWindow
	viewerPubKeys map[string]ed25519.PublicKey
	onDirectIn    func(env domaincloud.Envelope, plain []byte, verifiedKey ed25519.PublicKey)

	terminalSvcFn  func() (*terminals.Service, error)
	terminalProjFn func(ctx context.Context, id string) (string, bool)
	nowFn          func() time.Time
	logFn          func(format string, args ...any)
}

func newFakeTerminalHost(t *testing.T) *fakeTerminalHost {
	t.Helper()
	signer, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	master, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeTerminalHost{
		machineID:      "machine",
		directSettings: cloudport.DirectSettings{TerminalDirect: true},
		hasTransport:   true,
		hasRelay:       true,
		signer:         signer,
		master:         master,
		masterKeyID:    domaincloud.MasterKeyID,
		rows:           map[uint64]fakeSpoolRow{},
		settled:        map[uint64]bool{},
		replay:         domaincloud.NewReplayWindow(64),
		viewerPubKeys:  map[string]ed25519.PublicKey{},
		nowFn:          time.Now,
	}
}

func (h *fakeTerminalHost) MachineID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.machineID
}

func (h *fakeTerminalHost) DirectSettings() cloudport.DirectSettings {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.directSettings
}

func (h *fakeTerminalHost) DirectLocalNetworkEnabled() bool {
	h.mu.Lock()
	fn := h.directLocalNet
	v := h.directSettings.DirectLocalNetwork
	h.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return v
}

func (h *fakeTerminalHost) HasTransport() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hasTransport
}

func (h *fakeTerminalHost) HasRelay() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hasRelay
}

func (h *fakeTerminalHost) LockAuthority() func() {
	h.mu.Lock()
	mu := h.authorityMu
	h.mu.Unlock()
	if mu == nil {
		return nil
	}
	mu.Lock()
	return mu.Unlock
}

func (h *fakeTerminalHost) TerminalAuthority(viewer string, withKey bool) (cloudport.TerminalVerdict, string) {
	h.mu.Lock()
	fn := h.authorityFn
	h.mu.Unlock()
	if fn != nil {
		return fn(viewer, withKey)
	}
	return cloudport.TerminalAllowed, ""
}

func (h *fakeTerminalHost) TerminalViewerAccess(viewer string) error {
	h.mu.Lock()
	fn := h.viewerAccessFn
	h.mu.Unlock()
	if fn != nil {
		return fn(viewer)
	}
	return nil
}

func (h *fakeTerminalHost) PinnedViewerName(viewer string) (string, bool) {
	h.mu.Lock()
	fn := h.pinnedViewerFn
	h.mu.Unlock()
	if fn != nil {
		return fn(viewer)
	}
	return "", false
}

func (h *fakeTerminalHost) ViewerScope(viewer string) (string, bool, error) {
	h.mu.Lock()
	fn := h.viewerScopeFn
	h.mu.Unlock()
	if fn != nil {
		return fn(viewer)
	}
	return "", false, nil
}

func (h *fakeTerminalHost) CarrierPairingRequired(viewer string) bool {
	h.mu.Lock()
	fn := h.carrierPairingFn
	h.mu.Unlock()
	if fn != nil {
		return fn(viewer)
	}
	return false
}

func (h *fakeTerminalHost) DirectContentAdmitted(viewer string) error {
	h.mu.Lock()
	fn := h.directContentFn
	h.mu.Unlock()
	if fn != nil {
		return fn(viewer)
	}
	return nil
}

func (h *fakeTerminalHost) Publish(ctx context.Context, out cloudport.TerminalOutbound) error {
	_, err := h.PublishTracked(ctx, out)
	return err
}

func (h *fakeTerminalHost) PublishTracked(_ context.Context, out cloudport.TerminalOutbound) (uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.hasRelay {
		return 0, cloudport.ErrRelayNotReady
	}
	if h.publishErr != nil {
		return 0, h.publishErr
	}
	seq := h.seq
	h.seq++
	key := out.Key
	keyID := out.KeyID
	if keyID == "" {
		key = h.master
		keyID = h.masterKeyID
	}
	class := domaincloud.Class(out.Class)
	if class == "" {
		class = domaincloud.ClassCtl
	}
	now := time.Now()
	if h.nowFn != nil {
		now = h.nowFn()
	}
	env, err := domaincloud.Seal(out.Payload, domaincloud.SealParams{
		Ch: out.Channel, Seq: seq, Ts: uint64(now.UnixMilli()), Class: class,
		KeyID: keyID, Sender: h.machineID, Key: key, Signer: h.signer,
	})
	if err != nil {
		return 0, err
	}
	sealed, err := env.CanonicalJSON()
	if err != nil {
		return 0, err
	}
	h.rows[seq] = fakeSpoolRow{
		Seq: seq, Channel: out.Channel, Class: out.Class,
		Sealed: sealed, Plain: append([]byte(nil), out.Payload...), Out: out,
	}
	h.rowOrder = append(h.rowOrder, seq)
	return seq, nil
}

func (h *fakeTerminalHost) Row(seq uint64) (fakeSpoolRow, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, ok := h.rows[seq]
	return r, ok
}

func (h *fakeTerminalHost) PendingRows() []fakeSpoolRow {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []fakeSpoolRow
	for _, seq := range h.rowOrder {
		if !h.settled[seq] {
			out = append(out, h.rows[seq])
		}
	}
	return out
}

func (h *fakeTerminalHost) MarkSettled(seq uint64) {
	h.mu.Lock()
	h.settled[seq] = true
	h.mu.Unlock()
}

func (h *fakeTerminalHost) LastSeq() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.seq
}

func (h *fakeTerminalHost) NextSequence() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.seq
}

func (h *fakeTerminalHost) BurnPending(s *Service) int {
	rows := h.PendingRows()
	for _, r := range rows {
		h.MarkSettled(r.Seq)
		s.ReceiptSettled(r.Channel, r.Seq, cloudport.SettleBurned)
	}
	return len(rows)
}

func (h *fakeTerminalHost) SettleAllDelivered(s *Service) int {
	rows := h.PendingRows()
	for _, r := range rows {
		h.MarkSettled(r.Seq)
		s.ReceiptSettled(r.Channel, r.Seq, cloudport.SettleDelivered)
	}
	return len(rows)
}

func (h *fakeTerminalHost) SealSigner() (domaincloud.DeviceKey, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.hasRelay {
		return domaincloud.DeviceKey{}, false
	}
	return h.signer, true
}

func (h *fakeTerminalHost) SealCarrierMaterial() (domaincloud.DeviceKey, domaincloud.ContentKey, string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.hasRelay {
		return domaincloud.DeviceKey{}, domaincloud.ContentKey{}, "", false
	}
	return h.signer, h.master, h.masterKeyID, true
}

func (h *fakeTerminalHost) UseContentKey(fn func(domaincloud.ContentKeyState) error) (bool, error) {
	h.mu.Lock()
	epoch := h.contentEpoch
	h.mu.Unlock()
	if epoch == nil {
		return false, nil
	}
	return true, epoch.Use(fn)
}

func (h *fakeTerminalHost) TerminalConnection(ctx context.Context, action, viewer, connection string, expires time.Time) error {
	h.mu.Lock()
	fn := h.terminalConnFn
	hasTr := h.hasTransport
	h.mu.Unlock()
	if fn != nil {
		return fn(ctx, action, viewer, connection, expires)
	}
	if !hasTr {
		return cloudport.ErrRelayNotReady
	}
	return nil
}

func (h *fakeTerminalHost) AcceptDirect(viewer string, raw []byte) bool {
	h.mu.Lock()
	fn := h.acceptDirectFn
	hasTr := h.hasTransport
	master := h.master
	replay := h.replay
	onIn := h.onDirectIn
	pub := h.viewerPubKeys[viewer]
	h.mu.Unlock()
	if fn != nil {
		return fn(viewer, raw)
	}
	if !hasTr || len(pub) == 0 {
		return false
	}
	env, err := domaincloud.DecodeEnvelope(raw)
	if err != nil || env.Sender != viewer {
		return false
	}
	plain, err := env.Open(master, func(sender string) (ed25519.PublicKey, bool) {
		return pub, sender == viewer
	})
	if err != nil {
		return false
	}
	if replay != nil && replay.Claim(env.Sender, env.Seq) != domaincloud.ReplayAccepted {
		return false
	}
	if onIn != nil {
		onIn(env, plain, pub)
	}
	return true
}

func (h *fakeTerminalHost) TerminalService() (*terminals.Service, error) {
	h.mu.Lock()
	fn := h.terminalSvcFn
	h.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil, nil
}

func (h *fakeTerminalHost) TerminalProject(ctx context.Context, id string) (string, bool) {
	h.mu.Lock()
	fn := h.terminalProjFn
	h.mu.Unlock()
	if fn != nil {
		return fn(ctx, id)
	}
	return "", false
}

func (h *fakeTerminalHost) setNow(fn func() time.Time) {
	h.mu.Lock()
	h.nowFn = fn
	h.mu.Unlock()
}

func (h *fakeTerminalHost) Now() time.Time {
	h.mu.Lock()
	fn := h.nowFn
	h.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

func (h *fakeTerminalHost) Logf(format string, args ...any) {
	h.mu.Lock()
	fn := h.logFn
	h.mu.Unlock()
	if fn != nil {
		fn(format, args...)
	}
}

// stillCloudHost is a minimal fake terminals.Host for Cloud terminal tests.
type stillCloudHost struct{ ports.OwnedTerminals }

func (*stillCloudHost) Frame(context.Context, terminal.ID) (terminal.Frame, error) {
	return terminal.Frame{Rev: "still", At: time.Now(), Cols: 80, Rows: 24, Lines: []string{"$ "}}, nil
}

func (*stillCloudHost) Changed(context.Context, terminal.ID) (<-chan struct{}, func(), error) {
	return make(chan struct{}), func() {}, nil
}

func openFakeReceipt(t *testing.T, row fakeSpoolRow, key domaincloud.ContentKey, signer domaincloud.DeviceKey) map[string]any {
	t.Helper()
	env, err := domaincloud.DecodeEnvelope(row.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := env.Open(key, func(string) (ed25519.PublicKey, bool) { return signer.PublicKey(), true })
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(plain, &out); err != nil {
		t.Fatal(err)
	}
	return out
}
