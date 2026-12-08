package cloudwiring

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

func TestOnlyAuthoritativeOpenFailuresAreFinal(t *testing.T) {
	final := []error{
		cloudport.ErrNoIdentity,
		adaptercloud.ErrNoIdentity,
		adaptercloud.ErrOtherEnvironment,
		adaptercloud.ErrUnauthorized,
		&adaptercloud.RelayError{Code: "device_revoked"},
	}
	for _, err := range final {
		if !OpenRefusedForGood(err) {
			t.Errorf("%v was retried", err)
		}
	}
	for _, err := range []error{nil, os.ErrPermission, errors.New("input/output error"), &adaptercloud.RelayError{Code: "token_expired"}} {
		if OpenRefusedForGood(err) {
			t.Errorf("%v was treated as final", err)
		}
	}
}

func TestLinkClientWiringHelpers(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []any{}})
	}))
	t.Cleanup(api.Close)

	disabled, _, err := OpenLink(cloudtransport.LinkOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := ScheduleWebhooks(disabled); ok {
		t.Fatal("disabled link should not expose ScheduleWebhooks")
	}
	if _, _, ok := BotRoutineHooks(disabled); ok {
		t.Fatal("disabled link should not expose BotRoutineHooks")
	}
	if _, ok := PushClientFor(disabled); ok {
		t.Fatal("disabled link should not expose PushClient")
	}
	var nilLink *cloudtransport.Link
	if _, ok := PushClientFor(nilLink); ok {
		t.Fatal("typed-nil Link should not expose PushClient")
	}
	if _, _, ok := ScheduleWebhooks(nilLink); ok {
		t.Fatal("nil Link should not expose ScheduleWebhooks")
	}
	if _, _, ok := BotRoutineHooks(nilLink); ok {
		t.Fatal("nil Link should not expose BotRoutineHooks")
	}

	dir, _ := setupEnabledCloudDir(t, api.URL)
	enabled, _, err := OpenLink(cloudtransport.LinkOptions{Dir: dir, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	if id, client, ok := ScheduleWebhooks(enabled); !ok || id.MachineID != "mac-1" || client == nil {
		t.Fatalf("ScheduleWebhooks = (%+v, %v, %v), want active mac-1 client", id, client, ok)
	}
	if id, client, ok := BotRoutineHooks(enabled); !ok || id.MachineID != "mac-1" || client == nil {
		t.Fatalf("BotRoutineHooks = (%+v, %v, %v), want active mac-1 client", id, client, ok)
	}
	if _, ok := PushClientFor(enabled); !ok {
		t.Fatal("enabled link should expose PushClient")
	}
	// Status JSON must never leak the long-lived machine credential.
	statusJSON, err := json.Marshal(enabled.Status())
	if err != nil {
		t.Fatal(err)
	}
	if creds, ok := enabled.MachineCredentials(); !ok || creds.MachineCredential == "" {
		t.Fatalf("MachineCredentials = (%+v, %v), want populated credential", creds, ok)
	} else if strings.Contains(string(statusJSON), creds.MachineCredential) {
		t.Fatal("Status JSON leaked MachineCredential")
	}
}

type stubNonAdapterSpool struct{ cloudport.Spool }
type stubNonAdapterStatus struct{}

func (stubNonAdapterStatus) RawStatusRecorder() any { return "not-a-recorder" }

func TestAdapterLinkBackendRejectsForeignTypesAndMapsCallbacks(t *testing.T) {
	b := DefaultLinkBackend()
	if _, err := b.NewTransport(cloudport.TransportOptions{Spool: stubNonAdapterSpool{}}); err == nil || !strings.Contains(err.Error(), "not adapter-backed") {
		t.Fatalf("foreign spool err = %v, want explicit non-adapter error", err)
	}
	if _, err := b.NewTransport(cloudport.TransportOptions{Status: stubNonAdapterStatus{}}); err == nil || !strings.Contains(err.Error(), "not adapter-backed") {
		t.Fatalf("foreign status recorder err = %v, want explicit non-adapter error", err)
	}

	var frames, acks int
	var gotAck cloudport.AckFrame
	var gotSettle struct {
		ch   string
		seq  uint64
		kind cloudport.SettleKind
	}
	ao, err := buildAdapterTransportOptions(cloudport.TransportOptions{
		RelayURL:  "ws://127.0.0.1:1/v1/connect",
		PeerFrame: func([]byte) { frames++ },
		PeerAck:   func([]byte) { acks++ },
		OnAck:     func(f cloudport.AckFrame) { gotAck = f },
		OnSettled: func(ch string, seq uint64, kind cloudport.SettleKind) {
			gotSettle.ch, gotSettle.seq, gotSettle.kind = ch, seq, kind
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Trigger all 6 peer inbound callbacks and all 4 peer ack/status callbacks.
	for _, fn := range []func([]byte){
		ao.PeerInbound, ao.PeerTaskStartInbound, ao.PeerTaskProbeInbound,
		ao.PeerTaskEventInbound, ao.PeerDiscoveryInbound,
	} {
		fn([]byte("f"))
	}
	for _, fn := range []func([]byte){
		ao.PeerAck, ao.PeerTaskStartAck, ao.PeerTaskProbeAck,
		ao.PeerDiscoveryStatus, ao.PeerTaskEventAck,
	} {
		fn([]byte("a"))
	}
	if frames != 5 || acks != 5 {
		t.Fatalf("peer callback fanout = (%d frames, %d acks), want (5, 5)", frames, acks)
	}
	ao.OnAck(adaptercloud.AckFrame{Type: "ack", Ch: "s/m/1", Seq: 42, Fanout: 3, Status: adaptercloud.AckDelivered})
	if gotAck.Ch != "s/m/1" || gotAck.Seq != 42 || gotAck.Fanout != 3 || gotAck.Status != cloudport.AckDelivered {
		t.Fatalf("OnAck mapping = %+v", gotAck)
	}
	ao.OnSettled("termr/m/v/c", 7, adaptercloud.SettleViewerOffline)
	if gotSettle.ch != "termr/m/v/c" || gotSettle.seq != 7 || gotSettle.kind != cloudport.SettleViewerOffline {
		t.Fatalf("OnSettled mapping = %+v", gotSettle)
	}
}

func TestAdapterLinkBackendDescribeFailureAndConstantsParity(t *testing.T) {
	b := DefaultLinkBackend()
	f := b.DescribeFailure(cloudport.ErrNoIdentity)
	if f.Kind != string(adaptercloud.KindNotSignedIn) || !strings.HasPrefix(f.Message, "not_signed_in (no_identity):") {
		t.Fatalf("DescribeFailure(cloudport.ErrNoIdentity) = %+v", f)
	}
	if cloudport.StateIdle != adaptercloud.StateIdle ||
		cloudport.StateConnected != adaptercloud.StateConnected ||
		cloudport.AckDelivered != adaptercloud.AckDelivered ||
		cloudport.RosterKindInvitedBrowser != adaptercloud.RosterKindInvitedBrowser ||
		cloudport.RosterRefresh != adaptercloud.RosterRefresh ||
		b.PeerFrameBytesLimit() != adaptercloud.PeerFrameBytesLimit {
		t.Fatal("cloudport constants drifted from adaptercloud")
	}
	for _, pair := range [][2]string{
		{string(cloudport.SettleDelivered), string(adaptercloud.SettleDelivered)},
		{string(cloudport.SettleViewerOffline), string(adaptercloud.SettleViewerOffline)},
		{string(cloudport.SettlePeerError), string(adaptercloud.SettlePeerError)},
		{string(cloudport.SettleRateLimited), string(adaptercloud.SettleRateLimited)},
		{string(cloudport.SettleBurned), string(adaptercloud.SettleBurned)},
	} {
		if pair[0] != pair[1] {
			t.Fatalf("SettleKind mismatch: cloudport=%q adapter=%q", pair[0], pair[1])
		}
	}
}

type typedNilBackend struct{ cloudport.LinkBackend }

func TestOpenLinkRejectsTypedNilBackendAndTypedNilDependencies(t *testing.T) {
	var b *typedNilBackend
	if _, _, err := OpenLink(cloudtransport.LinkOptions{Dir: t.TempDir(), Backend: b}); err == nil {
		t.Fatal("OpenLink accepted typed-nil LinkBackend")
	}
	var nilSpool *stubNonAdapterSpool
	if _, err := buildAdapterTransportOptions(cloudport.TransportOptions{Spool: nilSpool}); err == nil {
		t.Fatal("buildAdapterTransportOptions accepted typed-nil Spool")
	}
	var nilStatus *stubNonAdapterStatus
	if _, err := buildAdapterTransportOptions(cloudport.TransportOptions{Status: nilStatus}); err == nil {
		t.Fatal("buildAdapterTransportOptions accepted typed-nil StatusRecorder")
	}
	if BindBotNetwork(nil) != nil {
		t.Fatal("BindBotNetwork(nil) should return nil")
	}
	var got *adaptercloud.Transport
	hook := BindBotNetwork(func(_ context.Context, tr *adaptercloud.Transport) <-chan struct{} {
		got = tr
		done := make(chan struct{})
		close(done)
		return done
	})
	want := &adaptercloud.Transport{}
	<-hook(context.Background(), want)
	if got != want {
		t.Fatalf("BindBotNetwork delivered %p want %p", got, want)
	}
}
