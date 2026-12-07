package configops

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func browserSubscription(t *testing.T, endpoint string) string {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	secret := make([]byte, adapterpush.AuthSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		t.Fatalf("auth: %v", err)
	}
	body, err := json.Marshal(map[string]any{
		"endpoint": endpoint,
		"keys": map[string]any{
			"p256dh": adapterpush.EncodeBase64URL(key.PublicKey().Bytes()),
			"auth":   adapterpush.EncodeBase64URL(secret),
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(body)
}

func pushServer(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, t.TempDir())
	t.Cleanup(func() { pushStores.Delete(f.stateDir) })
	return f
}

func (f *fixture) pushCall(method, path, body, device string, local bool) *httptest.ResponseRecorder {
	token := f.readOnly
	if local {
		token = f.local
	} else if device == "laptop" {
		token = f.sender
	}
	return f.call(method, path, body, token)
}

func refusalCode(rec *httptest.ResponseRecorder) string {
	return httptransport.ExtractRefusalCode(rec.Body.Bytes())
}

// TestThePushRoutesAreTheFourTheyAre. An unknown one is 501 not_implemented
// (writeNoSuchRoute) rather than a prefix match on the nearest.
func TestThePushRoutesAreTheFourTheyAre(t *testing.T) {
	s := pushServer(t)
	for _, call := range []struct{ method, path string }{
		{http.MethodGet, "/v1/push/nope"},
		{http.MethodPost, "/v1/push/"},
		{http.MethodPost, "/v1/push/key"},
		{http.MethodGet, "/v1/push/subscribe"},
		{http.MethodGet, "/v1/push/test"},
	} {
		rec := s.pushCall(call.method, call.path, "", "phone", true)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("%s %s: %d %s", call.method, call.path, rec.Code, rec.Body)
		}
	}
}

// TestAskingForTheKeyIsWhatMintsOne, and the same one comes back next time.
func TestAskingForTheKeyIsWhatMintsOne(t *testing.T) {
	s := pushServer(t)
	rec := s.pushCall(http.MethodGet, "/v1/push/key", "", "phone", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("key: %d %s", rec.Code, rec.Body)
	}
	var first contract.PushKey
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatalf("key: %v", err)
	}
	if first.Key == "" {
		t.Fatal("an empty application server key")
	}
	raw, err := adapterpush.DecodeBase64URL(first.Key)
	if err != nil || len(raw) != adapterpush.SubscriberKeyBytes || raw[0] != 0x04 {
		t.Fatalf("the key is not an uncompressed point: %d octets, %v", len(raw), err)
	}

	rec = s.pushCall(http.MethodGet, "/v1/push/key", "", "phone", false)
	var again contract.PushKey
	_ = json.Unmarshal(rec.Body.Bytes(), &again)
	if again.Key != first.Key {
		t.Error("the identity changed between two reads")
	}
}

// TestASubscriptionIsCheckedAtTheRoute, in the Swift app's words.
func TestASubscriptionIsCheckedAtTheRoute(t *testing.T) {
	s := pushServer(t)
	for name, body := range map[string]string{
		"nothing at all":  "",
		"an empty object": "{}",
		"plain http":      browserSubscription(t, "http://fcm.googleapis.com/x"),
		"a local scheme":  browserSubscription(t, "file:///etc/passwd"),
	} {
		rec := s.pushCall(http.MethodPost, "/v1/push/subscribe", body, "phone", false)
		if rec.Code != http.StatusBadRequest || refusalCode(rec) != "bad_request" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}

	rec := s.pushCall(http.MethodPost, "/v1/push/subscribe",
		browserSubscription(t, "https://fcm.googleapis.com/fcm/send/abc"), "phone", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("a real subscription: %d %s", rec.Code, rec.Body)
	}
	var subscribed contract.PushSubscribed
	if err := json.Unmarshal(rec.Body.Bytes(), &subscribed); err != nil || !subscribed.OK || subscribed.ID == "" {
		t.Fatalf("subscribe answered %s (%v)", rec.Body, err)
	}
}

// TestATestSendNeedsSomethingToSendTo, and says so with a code the page can
// turn into one sentence.
func TestATestSendNeedsSomethingToSendTo(t *testing.T) {
	s := pushServer(t)
	rec := s.pushCall(http.MethodPost, "/v1/push/test", "{}", "phone", false)
	if rec.Code != http.StatusConflict || refusalCode(rec) != "not_subscribed" {
		t.Fatalf("test: %d %s", rec.Code, rec.Body)
	}
	// And another device's subscription is not this device's reason to send.
	if code := s.pushCall(http.MethodPost, "/v1/push/subscribe",
		browserSubscription(t, "https://fcm.googleapis.com/fcm/send/abc"), "laptop", false).Code; code != http.StatusOK {
		t.Fatalf("subscribe: %d", code)
	}
	rec = s.pushCall(http.MethodPost, "/v1/push/test", "{}", "phone", false)
	if rec.Code != http.StatusConflict || refusalCode(rec) != "not_subscribed" {
		t.Fatalf("another device's row was counted: %d %s", rec.Code, rec.Body)
	}
}

// TestOneBrowserCannotUnsubscribeAnother.
//
// The id is not a secret — it is this machine's name for a row, and it comes
// back to the page that made it. What stops it being a lever is that a row is
// only removed for the device that owns it.
func TestOneBrowserCannotUnsubscribeAnother(t *testing.T) {
	s := pushServer(t)
	rec := s.pushCall(http.MethodPost, "/v1/push/subscribe",
		browserSubscription(t, "https://fcm.googleapis.com/fcm/send/abc"), "laptop", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("subscribe: %d %s", rec.Code, rec.Body)
	}
	var subscribed contract.PushSubscribed
	_ = json.Unmarshal(rec.Body.Bytes(), &subscribed)

	store, err := s.push()
	if err != nil {
		t.Fatalf("store: %v", err)
	}

	// A body with no id at all is the one refusal here.
	rec = s.pushCall(http.MethodPost, "/v1/push/unsubscribe", "{}", "phone", false)
	if rec.Code != http.StatusBadRequest || refusalCode(rec) != "bad_request" {
		t.Fatalf("no id: %d %s", rec.Code, rec.Body)
	}

	// Another device naming it is answered as though it were not there.
	body, _ := json.Marshal(map[string]string{"id": subscribed.ID})
	rec = s.pushCall(http.MethodPost, "/v1/push/unsubscribe", string(body), "phone", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("another device: %d %s", rec.Code, rec.Body)
	}
	if rows, _ := store.Subscriptions(); len(rows) != 1 {
		t.Fatal("one browser unsubscribed another")
	}

	// Its own device takes it back, and so may this machine's own token.
	rec = s.pushCall(http.MethodPost, "/v1/push/unsubscribe", string(body), "laptop", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("its own device: %d %s", rec.Code, rec.Body)
	}
	if rows, _ := store.Subscriptions(); len(rows) != 0 {
		t.Fatal("a device could not take back its own subscription")
	}

	// Unsubscribing twice is what a reload of the page looks like.
	rec = s.pushCall(http.MethodPost, "/v1/push/unsubscribe", string(body), "laptop", false)
	if rec.Code != http.StatusOK {
		t.Errorf("a second unsubscribe: %d %s", rec.Code, rec.Body)
	}
}

// TestAnUnjudgedRequestIsRefused. Every one of these routes needs a paired
// device; the gate has already required a token, and this is the name behind it.
func TestAnUnjudgedRequestIsRefused(t *testing.T) {
	s := pushServer(t)
	for _, path := range []string{"/v1/push/subscribe", "/v1/push/test", "/v1/push/unsubscribe"} {
		rec := s.call(http.MethodPost, path, "{}", "")
		if rec.Code != http.StatusUnauthorized || refusalCode(rec) != "unauthorized" {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

// A browser at `http://127.0.0.1:7727`, or at a tunnel's name, sends a real
// Origin header naming the page the person is looking at — and that page is
// the one a notification should open. Only a request dispatched in process by
// the Cloud line is answered for a console somewhere else, and only because
// nothing on that road can speak for itself. A change that read the hosted
// console's origin for every subscription would send a phone paired over the
// tunnel to `app.clawdline.com`, where it has never signed in.
func TestABrowserOnThisMachinesOwnNetworkKeepsItsOwnOrigin(t *testing.T) {
	for _, origin := range []string{
		"http://127.0.0.1:7757",
		// No Origin at all is no origin stored, which is what keeps an old row
		// on the service worker's payload rather than a guessed address.
		"",
	} {
		s := pushServer(t)
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7757/v1/push/subscribe",
			strings.NewReader(browserSubscription(t, "https://web.push.apple.com/QWxpY2U")))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		req.Header.Set("Authorization", "Bearer "+s.readOnly)
		s.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: subscribe answered %d %s", origin, rec.Code, rec.Body)
		}
		store, err := s.push()
		if err != nil {
			t.Fatal(err)
		}
		rows, err := store.Subscriptions()
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 {
			t.Fatalf("%q: %d subscriptions", origin, len(rows))
		}
		if rows[0].Origin != origin {
			t.Errorf("a browser at %q had its subscription stored as %q", origin, rows[0].Origin)
		}
	}
	remote := httptest.NewRequest(http.MethodPost, "https://machine.tailnet-example.ts.net/v1/push/subscribe", nil)
	remote.Header.Set("Origin", "https://machine.tailnet-example.ts.net")
	if got := pushWebAppOrigin(remote); got != remote.Header.Get("Origin") {
		t.Fatalf("remote browser origin = %q", got)
	}
}

// A read-only phone can manage its own notifications without gaining a
// machine-operation grant. Exercise the real router and gate; handler-only
// push tests already cover delivery and endpoint validation.
func TestDirectReadOnlyPushRemainsReadLevel(t *testing.T) {
	f := pushServer(t)
	id, token, err := f.gate.Authority().AddDeviceWithPermission("synthetic reader", true)
	if err != nil {
		t.Fatal(err)
	}
	// An unsubscribed test has a typed response and performs no network send.
	if got := f.call(http.MethodPost, "/v1/push/test", `{}`, token); got.Code != http.StatusConflict || refusalCode(got) != "not_subscribed" {
		t.Fatalf("push test route: status=%d want=409 body=%s", got.Code, got.Body)
	}
	got := f.call(http.MethodPost, "/v1/push/subscribe", browserSubscription(t, "https://fcm.googleapis.com/fcm/send/synthetic-reader"), token)
	if got.Code != http.StatusOK {
		t.Fatalf("reader subscribe: %d %s", got.Code, got.Body)
	}
	var subscribed struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &subscribed); err != nil || subscribed.ID == "" {
		t.Fatalf("subscribe result: %v %s", err, got.Body)
	}
	store, err := f.push()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := store.ForDevice(id)
	if err != nil || len(rows) != 1 {
		t.Fatalf("reader subscription was not stored: count=%d err=%v", len(rows), err)
	}
	body, _ := json.Marshal(map[string]string{"id": subscribed.ID})
	if got := f.call(http.MethodPost, "/v1/push/unsubscribe", string(body), token); got.Code != http.StatusOK {
		t.Fatalf("reader unsubscribe: %d %s", got.Code, got.Body)
	}
	if rows, err := store.ForDevice(id); err != nil || len(rows) != 0 {
		t.Fatalf("reader subscription was not removed: count=%d err=%v", len(rows), err)
	}
	for _, path := range []string{"/v1/push/subscribe", "/v1/push/unsubscribe", "/v1/push/test"} {
		if got := f.call(http.MethodPost, path, `{}`, ""); got.Code != http.StatusUnauthorized {
			t.Fatalf("unpaired push %s: %d", path, got.Code)
		}
	}
	for _, path := range []string{"/v1/push/future-operation"} {
		if got := f.call(http.MethodPost, path, `{}`, token); got.Code != http.StatusForbidden {
			t.Fatalf("reader operation %s: %d", path, got.Code)
		}
	}
}

func TestPushDestinationsUseTheOwningMachineAndExecution(t *testing.T) {
	s := New(Options{StateDir: t.TempDir()})
	s.BindRuntime(Runtime{
		BotPushMachine:   func() string { return "bot-source" },
		ExecutionMachine: func() string { return "execution-host" },
		SessionGeneration: func(_ context.Context, id string) (string, bool) {
			return "fixture-generation", id == "%1"
		},
	})
	ctx := adapterpush.WithBotDestination(t.Context(), "bot-one", "conversation-one")
	ctx = adapterpush.WithBotMessage(ctx, "message & more")
	ctx = adapterpush.WithBotDecision(ctx, "decision?")
	bot, err := url.Parse(s.pushDestinationURL(ctx, "%1"))
	if err != nil {
		t.Fatal(err)
	}
	q, err := url.ParseQuery(bot.EscapedFragment())
	if err != nil || q.Get("machine") != "bot-source" || q.Get("bot") != "bot-one" ||
		q.Get("conversation") != "conversation-one" || q.Get("message") != "message & more" ||
		q.Get("decision") != "decision?" || q.Has("session") {
		t.Fatalf("bot destination = %s", bot)
	}
	if got, want := s.pushDestinationURL(t.Context(), "%1"), adapterpush.SessionDestinationURL("%1", "execution-host", "fixture-generation"); got != want {
		t.Fatalf("session destination = %q, want %q", got, want)
	}
	if got := s.pushDestinationURL(t.Context(), "%missing"); got != "/" {
		t.Fatalf("unknown session destination = %q", got)
	}
}
