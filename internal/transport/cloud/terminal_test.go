package cloud

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const testConnection = "AAAAAAAAAAAAAAAAAAAAAA"
const testKeyID = "rk-AQEBAQEBAQEBAQEBAQEBAQ"

var testRequestID = strings.Join([]string{"12345678", "1234", "4123", "8123", "123456789abc"}, "-")

func TestTerminalAdmissionUsesCommandKeyPinAndFreshRoster(t *testing.T) {
	dir := t.TempDir()
	file := nextconfig.Open(dir)
	if _, err := file.Set(map[string]any{domaincloud.KeyEnabled: true}); err != nil {
		t.Fatal(err)
	}
	pinned := adaptercloud.NewPinnedStore(filepath.Join(dir, "pins"))
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := pinned.Pin("account", domaincloud.PinnedDevice{DeviceID: "viewer", PublicKey: base64.StdEncoding.EncodeToString(pub)}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	row := adaptercloud.RosterDevice{ID: "viewer", PublicKey: base64.StdEncoding.EncodeToString(pub), Caps: []string{"send_prompt"}}
	failed := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		current, fail := row, failed
		mu.Unlock()
		if fail {
			http.Error(w, "unavailable", http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []adaptercloud.RosterDevice{current}})
	}))
	defer server.Close()
	l := &Link{opts: LinkOptions{Now: time.Now}, readSettings: testReadSettingsFile(file),
		settings: cloudport.Settings{Enabled: true}, pinned: wrapTestPinned(pinned),
		roster: wrapTestRoster(adaptercloud.NewRoster(server.URL, "credential", time.Now))}
	if err := l.TerminalViewerAccess("viewer"); err != nil {
		t.Fatalf("exact pin was refused: %v", err)
	}
	if err := l.TerminalViewerAccess("another-viewer"); err == nil {
		t.Fatal("another viewer inherited the authorized viewer connection")
	}
	if err := pinned.SetScope("viewer", domaincloud.ScopeReadOnly); err != nil {
		t.Fatal(err)
	}
	if err := l.TerminalViewerAccess("viewer"); err != nil {
		t.Fatalf("readonly screen access: %v", err)
	}
	if code, _ := terminal.CodeOf(l.TerminalViewerOperate("viewer")); code != "viewer_read_only" {
		t.Fatalf("readonly effects: %v", code)
	}
	l.pinned = wrapTestPinned(adaptercloud.NewPinnedStore(filepath.Join(dir, "pins")))
	if code, _ := terminal.CodeOf(l.TerminalViewerOperate("viewer")); code != "viewer_read_only" {
		t.Fatalf("restart elevated viewer: %v", code)
	}
	if a := l.accessPolicy().authority(context.Background(), "viewer", pub, true); !a.ViewerReadOnly || !a.RosterAllowsSender || !a.WriteGateAllows {
		t.Fatalf("readonly authority: %+v", a)
	}
	if a := l.accessPolicy().authority(context.Background(), "viewer", pub, false); a.ViewerReadOnly || !a.RosterAllowsSender {
		t.Fatalf("readonly read authority: %+v", a)
	}
	if err := l.pinned.SetScope("viewer", domaincloud.ScopeOperate); err != nil {
		t.Fatal(err)
	}
	if err := l.TerminalViewerOperate("viewer"); err != nil {
		t.Fatalf("operator: %v", err)
	}
	mu.Lock()
	row.Caps = []string{"read_sessions", "read_transcript"}
	mu.Unlock()
	l.rosterReads.reset()
	if err := l.TerminalViewerAccess("viewer"); err != nil {
		t.Fatalf("legacy read-only viewer was refused: %v", err)
	}
	if err := l.TerminalViewerOperate("viewer"); err != nil {
		t.Fatalf("stale account send bit refused a local operator: %v", err)
	}
	if err := l.pinned.SetScope("viewer", domaincloud.ScopeReadOnly); err != nil {
		t.Fatal(err)
	}
	if a := l.accessPolicy().transcriptAuthority(context.Background(), "viewer", pub); !a.RosterAllowsSender || !a.ReadTranscriptAllows {
		t.Fatalf("readonly Session/image/document content: %+v", a)
	}
	if err := l.pinned.SetScope("viewer", domaincloud.ScopeOperate); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	row.Caps = []string{"send_prompt"}
	row.PublicKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	mu.Unlock()
	l.rosterReads.reset()
	if err := l.TerminalViewerAccess("viewer"); err == nil {
		t.Fatal("roster key substitution beat the local pin")
	}
	mu.Lock()
	failed = true
	mu.Unlock()
	l.rosterReads.reset()
	if err := l.TerminalViewerAccess("viewer"); err == nil {
		t.Fatal("failed roster refresh kept terminal authority")
	}
	mu.Lock()
	failed = false
	row.PublicKey = base64.StdEncoding.EncodeToString(pub)
	mu.Unlock()
	legacy := &Link{opts: LinkOptions{Now: time.Now}, readSettings: testReadSettingsFile(file),
		settings: cloudport.Settings{Enabled: true},
		pinned:   wrapTestPinned(adaptercloud.NewPinnedStore(filepath.Join(dir, "legacy-pins"))),
		roster:   wrapTestRoster(adaptercloud.NewRoster(server.URL, "credential", time.Now))}
	if err := legacy.TerminalViewerAccess("viewer"); err == nil {
		t.Fatal("a roster-only viewer gained terminal access without a decrypted envelope")
	}
	if revoked, err := pinned.Revoke("viewer", time.Now()); err != nil || !revoked {
		t.Fatalf("revoke pinned viewer: changed=%v err=%v", revoked, err)
	}
	l.rosterReads.reset()
	if err := l.TerminalViewerAccess("viewer"); err == nil {
		t.Fatal("local revocation did not beat the roster fallback")
	}
}

func TestTerminalReceiptUsesOnlyViewerConnectionKey(t *testing.T) {
	spool, err := adaptercloud.NewSpool(adaptercloud.DefaultSpoolLimits(), nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	master, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	connectionKey, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &Relay{Transport: wrapTestTransport(&adaptercloud.Transport{}), Spool: wrapTestSpool(spool), MachineID: "machine", Signer: signer,
		Secret: master, KeyID: domaincloud.MasterKeyID}
	payload := []byte(`{"v":1,"type":"terminal_receipt","status":"ok"}`)
	if err := r.Publish(context.Background(), Outbound{Channel: "termr/machine/viewer/" + testConnection,
		Class: string(domaincloud.ClassCtl), Payload: payload, Key: connectionKey, KeyID: testKeyID}); err != nil {
		t.Fatal(err)
	}
	disposition := spool.SendNext()
	if disposition.Row == nil {
		t.Fatalf("no sealed receipt: %+v", disposition)
	}
	envelope, err := domaincloud.DecodeEnvelope(disposition.Row.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	if envelope.KeyID != testKeyID {
		t.Fatalf("key_id: %s", envelope.KeyID)
	}
	pin := func(string) (ed25519.PublicKey, bool) { return signer.PublicKey(), true }
	plain, err := envelope.Open(connectionKey, pin)
	if err != nil || string(plain) != string(payload) {
		t.Fatalf("connection decrypt: %s %v", plain, err)
	}
	if _, err := envelope.Open(master, pin); err == nil {
		t.Fatal("account master key opened private receipt")
	}
	otherKey, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envelope.Open(otherKey, pin); err == nil {
		t.Fatal("another viewer connection key opened private receipt")
	}
}

func TestTerminalRosterReadIsDatedFromItsStart(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	now := time.Now()
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		mu.Lock()
		now = now.Add(1500 * time.Millisecond)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []adaptercloud.RosterDevice{{ID: "viewer",
			PublicKey: base64.StdEncoding.EncodeToString(pub), Caps: []string{"send_prompt"}}}})
	}))
	defer server.Close()
	l := &Link{opts: LinkOptions{Now: clock}, roster: wrapTestRoster(adaptercloud.NewRoster(server.URL, "credential", clock))}
	if !(l.rosterReads.read(l.opts.Now, l.roster.Refresh, l.logf) == nil) {
		t.Fatal("first read failed")
	}
	mu.Lock()
	now = now.Add(CloudTerminalRosterRefreshLimit*time.Second - 1400*time.Millisecond)
	mu.Unlock()
	_ = l.rosterReads.read(l.opts.Now, l.roster.Refresh, l.logf)
	if reads.Load() != 2 {
		t.Fatalf("a read that began %v ago was still trusted", CloudTerminalRosterRefreshLimit*time.Second+100*time.Millisecond)
	}
}

func TestDirectLocalNetworkReadsPersistedSettingsWithoutReload(t *testing.T) {
	file := nextconfig.Open(t.TempDir())
	l := &Link{readSettings: testReadSettingsFile(file)}
	host := l.TerminalHost()
	if host.DirectLocalNetworkEnabled() {
		t.Fatal("DirectLocalNetworkEnabled was true before opt-in")
	}
	if err := adaptercloud.SetDirectLocalNetwork(file, true); err != nil {
		t.Fatal(err)
	}
	if !host.DirectLocalNetworkEnabled() {
		t.Fatal("persisted enable did not reach TerminalHost without reload")
	}
	if err := adaptercloud.SetDirectLocalNetwork(file, false); err != nil {
		t.Fatal(err)
	}
	if host.DirectLocalNetworkEnabled() {
		t.Fatal("persisted disable did not reach TerminalHost without reload")
	}
}

func TestRelayMirrorStatusChannelFilter(t *testing.T) {
	spool, err := adaptercloud.NewSpool(adaptercloud.DefaultSpoolLimits(), nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	master, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var mirrored []string
	r := &Relay{
		Transport:    wrapTestTransport(&adaptercloud.Transport{}),
		Spool:        wrapTestSpool(spool),
		MachineID:    "machine",
		Signer:       signer,
		Secret:       master,
		KeyID:        domaincloud.MasterKeyID,
		MirrorStatus: func(channel string, _ []byte) { mirrored = append(mirrored, channel) },
	}
	for _, ch := range []string{"s/machine/session", "ss/machine/session", "s/machine/" + domaincloud.InventorySessionID, "orch/machine"} {
		if _, err := r.PublishTracked(context.Background(), Outbound{
			Channel: ch, Class: string(domaincloud.ClassStream), Payload: []byte(`{"at":1}`),
		}); err != nil {
			t.Fatalf("%s: %v", ch, err)
		}
	}
	if len(mirrored) != 1 || mirrored[0] != "s/machine/session" {
		t.Fatalf("mirrored = %v, want [s/machine/session]", mirrored)
	}
}
