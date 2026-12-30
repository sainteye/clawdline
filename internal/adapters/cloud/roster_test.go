package cloud

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestShortRosterReadRetriesAStalledConnectionWithinAuthorityDeadline(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"devices":[]}`))
	}))
	defer server.Close()
	roster := NewRoster(server.URL, "machine-credential", time.Now)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := roster.Refresh(ctx); err != nil {
		t.Fatalf("a fresh connection did not recover the read: %v", err)
	}
	if got := reads.Load(); got != 2 {
		t.Fatalf("roster reads = %d, want two", got)
	}
	if readable, _ := roster.Readable(); !readable {
		t.Fatal("successful retry did not establish a readable roster")
	}
}

func TestShortRosterReadStillFailsClosedWhenBothConnectionsStall(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		<-r.Context().Done()
	}))
	defer server.Close()
	roster := NewRoster(server.URL, "machine-credential", time.Now)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := roster.Refresh(ctx); err == nil {
		t.Fatal("two stalled connections admitted an unreadable roster")
	}
	if got := reads.Load(); got != 2 {
		t.Fatalf("roster reads = %d, want two bounded attempts", got)
	}
	if readable, _ := roster.Readable(); readable {
		t.Fatal("a failed retry made the roster readable")
	}
}

func TestShortRosterReadDoesNotRetryAnHTTPRefusal(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	roster := NewRoster(server.URL, "machine-credential", time.Now)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := roster.Refresh(ctx); err == nil {
		t.Fatal("a refusal was accepted")
	}
	if got := reads.Load(); got != 1 {
		t.Fatalf("an HTTP refusal caused %d requests, want one", got)
	}
}

// The roster is what stands between "this device is paired" and every inbound
// envelope being counted `unknown_sender`, so what it does with each shape of
// answer is worth pinning.

func TestARevokedDeviceIsNotOnTheRoster(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer machine-credential" {
			t.Errorf("the roster asked without this machine's credential: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"devices":[
          {"id":"web_live","kind":"browser","name":"Web browser","caps":["read_sessions","send_prompt"],
           "public_key":"7VtRINFXV/rWD1nwMh0SXHbBpYo+hIrqpMHLVLFfd9A=","key_fingerprint":"AAAA-BBBB","revoked_at":null},
          {"id":"web_gone","kind":"browser","name":"Old phone","caps":["read_sessions"],
           "public_key":"7VtRINFXV/rWD1nwMh0SXHbBpYo+hIrqpMHLVLFfd9A=","key_fingerprint":"CCCC-DDDD","revoked_at":"2026-09-01T00:00:00Z"},
          {"id":"web_unreadable","kind":"browser","name":"Broken","caps":[],
           "public_key":"not base64","key_fingerprint":"","revoked_at":null}]}`))
	}))
	defer server.Close()

	roster := NewRoster(server.URL, "machine-credential", time.Now)
	if err := roster.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, ok := roster.PublicKeyFor("web_live"); !ok {
		t.Error("the live device was not admitted")
	}
	if _, ok := roster.PublicKeyFor("web_gone"); ok {
		t.Error("a revoked device was admitted")
	}
	// One malformed row must not lock out the others: it is left out, and the
	// roster is still readable.
	if _, ok := roster.PublicKeyFor("web_unreadable"); ok {
		t.Error("a device whose key does not decode was admitted")
	}
	if readable, err := roster.Readable(); !readable || err != nil {
		t.Errorf("the roster should be readable: %v %v", readable, err)
	}
	if _, ok := roster.PublicKeyFor("web_never_seen"); ok {
		t.Error("a device that is not on the roster was admitted")
	}
}

func TestAnUnreadableRosterIsNotAnEmptyOne(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	roster := NewRoster(server.URL, "machine-credential", time.Now)
	if err := roster.Refresh(context.Background()); err == nil {
		t.Fatal("a 503 was reported as a successful read")
	}
	readable, err := roster.Readable()
	if readable || err == nil {
		t.Errorf("an unreadable roster reported itself readable: %v %v", readable, err)
	}
	if len(roster.Devices()) != 0 {
		t.Error("a failed fetch invented devices")
	}
}

func TestAFailedRefreshKeepsTheLastGoodAnswer(t *testing.T) {
	answer := `{"devices":[{"id":"web_live","public_key":"7VtRINFXV/rWD1nwMh0SXHbBpYo+hIrqpMHLVLFfd9A=","revoked_at":null}]}`
	fail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fail {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()

	roster := NewRoster(server.URL, "machine-credential", time.Now)
	if err := roster.Refresh(context.Background()); err != nil {
		t.Fatalf("first refresh: %v", err)
	}
	fail = true
	_ = roster.Refresh(context.Background())
	// A viewer admitted a second ago must not stop being admitted because the
	// control plane hiccuped.
	if _, ok := roster.PublicKeyFor("web_live"); !ok {
		t.Error("a failed refresh forgot a device it had already admitted")
	}
	if readable, _ := roster.Readable(); readable {
		t.Error("a failed refresh still reported the roster readable")
	}
}

func TestARosterWithNoCredentialAsksNobody(t *testing.T) {
	asked := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked = true
		_, _ = w.Write([]byte(`{"devices":[]}`))
	}))
	defer server.Close()

	roster := NewRoster(server.URL, "", time.Now)
	if err := roster.Refresh(context.Background()); err == nil {
		t.Error("a roster with no credential reported a successful read")
	}
	if asked {
		t.Error("a roster with no credential still made a request")
	}
}

func TestPublicKeyForRefreshesKnownSenderInBackgroundWithoutBlocking(t *testing.T) {
	var requests atomic.Int32
	bgStarted := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := requests.Add(1)
		if n == 2 {
			close(bgStarted)
			<-release
			_, _ = w.Write([]byte(`{"devices":[{"id":"web_live","public_key":"7VtRINFXV/rWD1nwMh0SXHbBpYo+hIrqpMHLVLFfd9A=","revoked_at":"2026-12-30T00:00:00Z"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"devices":[{"id":"web_live","public_key":"7VtRINFXV/rWD1nwMh0SXHbBpYo+hIrqpMHLVLFfd9A=","revoked_at":null}]}`))
	}))
	defer server.Close()

	now := time.Unix(1000, 0)
	roster := NewRoster(server.URL, "machine-credential", func() time.Time { return now })
	if err := roster.Refresh(context.Background()); err != nil {
		t.Fatalf("initial refresh: %v", err)
	}

	// Expire RosterRefresh so PublicKeyFor must refresh.
	now = now.Add(RosterRefresh + time.Second)

	started := time.Now()
	if _, ok := roster.PublicKeyFor("web_live"); !ok {
		t.Fatal("cached known sender should be admitted immediately while stale refresh runs in background")
	}
	if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
		t.Fatalf("PublicKeyFor blocked for %v while server was stalled", elapsed)
	}
	// A second lookup while the background refresh is still in flight must not start a duplicate fetch.
	if _, ok := roster.PublicKeyFor("web_live"); !ok {
		t.Fatal("second cached lookup failed")
	}
	select {
	case <-bgStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("background refresh did not start")
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests while in flight = %d, want 2", got)
	}
	close(release)

	// Wait until the background refresh lands and revokes web_live in cache.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := roster.PublicKeyFor("web_live"); !ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("background refresh did not update cached roster")
}
