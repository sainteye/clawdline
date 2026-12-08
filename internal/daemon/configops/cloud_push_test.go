package configops

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/domain/cloudvocab"
	"github.com/sainteye/clawdline/internal/transport/cloud"
)

// The four words a phone needs before it can be notified at all, end to end
// and in one process: the plaintext the console seals, decoded by the bridge,
// carried by the in-process router with this daemon's own credentials stamped
// on it — and therefore through the gate, the capability checks and the exact
// routes a paired browser on this machine's own network reaches.
//
// Nothing here is a fake but the transport and the push service's address. The
// store is real, the key is really minted, and the subscriptions are really
// written and read back.

// pushStandIn is this daemon's own handler over a fresh state directory, the
// bridge a Cloud viewer is answered through, and the two credentials these
// tests are about: this machine's own token, which is what an in-process Cloud
// request arrives holding, and one read-only paired device, which is what a
// phone on this machine's own network is.
type pushStandIn struct {
	service *Service
	handler http.Handler
	bridge  cloudops.Bridge
	local   string
	phone   string
}

func newPushStandIn(t *testing.T) *pushStandIn {
	t.Helper()
	return newPushStandInFor(t, domaincloud.DefaultAppOrigin)
}

// newPushStandInFor is the same machine answering for a named console, which
// is what `cloud_app_origin` in the settings file decides: the default is
// `app.clawdline.com`, and a person who put their own console there is
// followed to it. The link reads that key once and hands it to the router
// (`internal/transport/cloud`'s `wire`), so this argument is that settings
// value arriving where the routes can see it.
func newPushStandInFor(t *testing.T, appOrigin string) *pushStandIn {
	t.Helper()
	f := pushServer(t)
	machineToken, err := f.gate.MachineToken()
	if err != nil {
		t.Fatal(err)
	}
	return &pushStandIn{
		service: f.Service,
		handler: f.handler,
		bridge: cloudops.Bridge{MachineID: "mac-01",
			Router: cloud.Router{Handler: f.handler,
				Authorize: cloud.LocalAuthorizer(f.local, machineToken),
				AppOrigin: appOrigin},
			// Deliberately off: these three words are read-level, and a Mac
			// with remote writes switched off still lets a phone ask to be
			// notified.
			AllowCommands: func() bool { return false }},
		local: f.local,
		phone: f.readOnly,
	}
}

// ask seals nothing and decrypts nothing: it hands the bridge the plaintext a
// viewer's envelope would have carried.
func (p *pushStandIn) ask(t *testing.T, seq uint64, body map[string]any) (cloudops.Answer, map[string]any) {
	t.Helper()
	return p.askAs(t, "web_viewer-01", seq, body)
}

// askAs is ask from a named viewer: the envelope's verified sender, which is
// the one thing that tells two phones on the same account apart here.
func (p *pushStandIn) askAs(t *testing.T, sender string, seq uint64, body map[string]any) (cloudops.Answer, map[string]any) {
	t.Helper()
	plaintext, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	answer := p.bridge.Handle(context.Background(), cloudops.Command{
		Channel: "ctl/mac-01", Class: cloudops.ClassCtl, Sender: sender,
		Sequence: seq, Plaintext: plaintext})
	var payload map[string]any
	if len(answer.Payload) > 0 {
		if err := json.Unmarshal(answer.Payload, &payload); err != nil {
			t.Fatalf("payload %s: %v", answer.Payload, err)
		}
	}
	return answer, payload
}

// call is the same request over this machine's own network, which is the road
// the actor header is about.
func (p *pushStandIn) call(t *testing.T, token, path, body string, actor bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if actor {
		req.Header.Set(cloudvocab.ActorHeader, cloudvocab.ActorDevice)
	}
	rec := httptest.NewRecorder()
	p.handler.ServeHTTP(rec, req)
	return rec
}

func (p *pushStandIn) rows(t *testing.T) []adapterpush.Subscription {
	t.Helper()
	held, err := p.service.push()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := held.Subscriptions()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// cloudSubscription is what a browser's `PushSubscription.toJSON()` hands the
// page, with a real P-256 point and a real 16-octet secret: `FromBrowser`
// checks both before anything is stored, so a made-up pair would be refused
// for the wrong reason.
func cloudSubscription(t *testing.T, endpoint string) map[string]any {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	secret := make([]byte, adapterpush.AuthSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		t.Fatalf("auth: %v", err)
	}
	return map[string]any{
		"endpoint": endpoint,
		"keys": map[string]any{
			"p256dh": adapterpush.EncodeBase64URL(key.PublicKey().Bytes()),
			"auth":   adapterpush.EncodeBase64URL(secret),
		},
	}
}

// TestACloudViewerRegistersForNotifications walks the registration the phone
// could not finish: the key, the subscription, and taking it back again.
//
// The test button is not pressed here. `push-test` reaches a push service over
// the network, which a test must not, and what this exercise is about is the
// three requests in front of it — the ones that never left the browser.
func TestACloudViewerRegistersForNotifications(t *testing.T) {
	s := newPushStandIn(t)

	answer, payload := s.ask(t, 1, map[string]any{"type": "push-key",
		"session": cloudops.MachineReplySession, "request": "req-key"})
	if !answer.OK() {
		t.Fatalf("the viewer could not ask for the key: %d/%q %s",
			answer.Status, answer.Code, answer.Payload)
	}
	key, _ := bodyOf(t, payload)["key"].(string)
	raw, err := adapterpush.DecodeBase64URL(key)
	if err != nil || len(raw) != adapterpush.SubscriberKeyBytes || raw[0] != 0x04 {
		t.Fatalf("the key that crossed is not an uncompressed point: %q (%d octets, %v)",
			key, len(raw), err)
	}

	subscription := cloudSubscription(t, "https://web.push.apple.com/QWxpY2U")
	answer, payload = s.ask(t, 2, map[string]any{"type": "push-subscribe",
		"session": cloudops.MachineReplySession, "request": "req-sub",
		"subscription": subscription})
	if !answer.OK() {
		t.Fatalf("the viewer could not subscribe: %d/%q %s",
			answer.Status, answer.Code, answer.Payload)
	}
	body := bodyOf(t, payload)
	id, _ := body["id"].(string)
	if body["ok"] != true || id == "" {
		t.Fatalf("the answer names no subscription: %v", body)
	}
	if rows := s.rows(t); len(rows) != 1 {
		t.Fatalf("one registration wrote %d subscriptions", len(rows))
	}

	// A retry is not a second phone being notified. **The mechanism is not a
	// receipt**: `/v1/push/subscribe` keeps none, so the Idempotency-Key this
	// bridge carries reaches a route that does not read it, and the retry runs
	// again and answers a new row id. What holds is the store — `Store.Add`
	// replaces any row for the same endpoint — so what the phone would receive
	// is right and only the id the page holds is stale.
	again, payloadAgain := s.ask(t, 3, map[string]any{"type": "push-subscribe",
		"session": cloudops.MachineReplySession, "request": "req-sub",
		"subscription": subscription})
	if !again.OK() {
		t.Fatalf("the retry was refused: %d/%q", again.Status, again.Code)
	}
	if rows := s.rows(t); len(rows) != 1 {
		t.Fatalf("a retried registration left %d subscriptions", len(rows))
	}
	id, _ = bodyOf(t, payloadAgain)["id"].(string)

	// And taking it back, which is what the page does when somebody turns
	// notifications off.
	answer, payload = s.ask(t, 4, map[string]any{"type": "push-unsubscribe",
		"session": cloudops.MachineReplySession, "request": "req-drop", "id": id})
	if !answer.OK() {
		t.Fatalf("the viewer could not unsubscribe: %d/%q %s",
			answer.Status, answer.Code, answer.Payload)
	}
	if bodyOf(t, payload)["ok"] != true {
		t.Fatalf("the removal did not answer ok: %v", payload)
	}
	if rows := s.rows(t); len(rows) != 0 {
		t.Fatalf("the subscription survived being taken back: %d rows", len(rows))
	}

	// A subscription the route will not have is its own refusal, carried with
	// its own code — not silence, and not a shrug.
	answer, payload = s.ask(t, 5, map[string]any{"type": "push-subscribe",
		"session": cloudops.MachineReplySession, "request": "req-bad",
		"subscription": map[string]any{"endpoint": "http://not-https.example/x"}})
	if answer.Status != http.StatusBadRequest || answer.Code != "bad_request" {
		t.Fatalf("answered %d/%q, wanted 400/bad_request", answer.Status, answer.Code)
	}
	if failure, _ := payload["error"].(map[string]any); failure["layer"] != "mac_route" {
		t.Fatalf("the refusal was not the route's: %v", payload)
	}
}

// TestEachCloudViewerKeepsItsOwnSubscription is the contract these words are
// advertised with: every phone and browser on the account is its own device to
// the push store.
//
// The in-process request still carries this machine's own local credential,
// so the gate's verdict names the same device for every Cloud viewer. What
// tells them apart is the envelope's verified sender, which the bridge carries
// to the route in the request's context (`cloud.CloudViewerOf`), and which the
// push routes own their rows by. `Store.Add` keeps one row per device, so two
// viewers keep a row each — and neither takes the place of this machine's own
// console, which used to share their device.
func TestEachCloudViewerKeepsItsOwnSubscription(t *testing.T) {
	s := newPushStandIn(t)

	console, err := json.Marshal(cloudSubscription(t, "https://updates.push.services.mozilla.com/wpush/v2/Q29uc29sZQ"))
	if err != nil {
		t.Fatal(err)
	}
	if rec := s.call(t, s.local, "/v1/push/subscribe", string(console), false); rec.Code != http.StatusOK {
		t.Fatalf("this machine's own console could not subscribe: %d %s", rec.Code, rec.Body)
	}
	for i, viewer := range []struct{ sender, endpoint string }{
		{"web_viewer-a", "https://web.push.apple.com/QWxpY2U"},
		{"web_viewer-b", "https://fcm.googleapis.com/fcm/send/Qm9i"},
	} {
		answer, _ := s.askAs(t, viewer.sender, uint64(i+1), map[string]any{"type": "push-subscribe",
			"session": cloudops.MachineReplySession, "request": "req-sub",
			"subscription": cloudSubscription(t, viewer.endpoint)})
		if !answer.OK() {
			t.Fatalf("%s was refused: %d/%q", viewer.sender, answer.Status, answer.Code)
		}
	}
	rows := s.rows(t)
	if len(rows) != 3 {
		t.Fatalf("the console and two Cloud viewers left %d subscriptions, want 3: %+v", len(rows), rows)
	}
	devices := map[string]string{}
	for _, row := range rows {
		devices[row.Endpoint] = row.Device
	}
	a := devices["https://web.push.apple.com/QWxpY2U"]
	b := devices["https://fcm.googleapis.com/fcm/send/Qm9i"]
	local := devices["https://updates.push.services.mozilla.com/wpush/v2/Q29uc29sZQ"]
	if a == "" || b == "" || local == "" || a == b || a == local || b == local {
		t.Fatalf("the rows are not owned apart: viewer a %q, viewer b %q, console %q", a, b, local)
	}
	for _, row := range rows {
		if row.Device != local && row.Origin != domaincloud.DefaultAppOrigin {
			t.Fatalf("the stored origin is %q, want the hosted console's %q",
				row.Origin, domaincloud.DefaultAppOrigin)
		}
	}
}

// TestACloudViewerActsOnlyOnItsOwnSubscription is the other half of owning a
// row: one viewer cannot take another viewer's notifications away, nor this
// machine's console's, by naming an id — and its test button reaches only what
// it subscribed itself.
func TestACloudViewerActsOnlyOnItsOwnSubscription(t *testing.T) {
	s := newPushStandIn(t)

	console, err := json.Marshal(cloudSubscription(t, "https://updates.push.services.mozilla.com/wpush/v2/Q29uc29sZQ"))
	if err != nil {
		t.Fatal(err)
	}
	if rec := s.call(t, s.local, "/v1/push/subscribe", string(console), false); rec.Code != http.StatusOK {
		t.Fatalf("this machine's own console could not subscribe: %d %s", rec.Code, rec.Body)
	}
	ids := map[string]string{}
	for i, viewer := range []struct{ sender, endpoint string }{
		{"web_viewer-a", "https://web.push.apple.com/QWxpY2U"},
		{"web_viewer-b", "https://fcm.googleapis.com/fcm/send/Qm9i"},
	} {
		answer, payload := s.askAs(t, viewer.sender, uint64(i+1), map[string]any{"type": "push-subscribe",
			"session": cloudops.MachineReplySession, "request": "req-sub",
			"subscription": cloudSubscription(t, viewer.endpoint)})
		if !answer.OK() {
			t.Fatalf("%s was refused: %d/%q", viewer.sender, answer.Status, answer.Code)
		}
		ids[viewer.sender], _ = bodyOf(t, payload)["id"].(string)
	}
	for _, row := range s.rows(t) {
		if row.Endpoint == "https://updates.push.services.mozilla.com/wpush/v2/Q29uc29sZQ" {
			ids["console"] = row.ID
		}
	}

	// Viewer C has subscribed nothing, so its test button has nobody to reach,
	// whoever else on the account has.
	answer, _ := s.askAs(t, "web_viewer-c", 1, map[string]any{"type": "push-test",
		"session": cloudops.MachineReplySession, "request": "req-test", "target": ""})
	if answer.Status != http.StatusConflict || answer.Code != "not_subscribed" {
		t.Fatalf("a viewer with no subscription was answered %d/%q, want 409/not_subscribed",
			answer.Status, answer.Code)
	}

	// Viewer A names B's row and the console's: answered as though they were
	// not there, and both survive.
	for i, other := range []string{ids["web_viewer-b"], ids["console"]} {
		answer, _ := s.askAs(t, "web_viewer-a", uint64(10+i), map[string]any{"type": "push-unsubscribe",
			"session": cloudops.MachineReplySession, "request": "req-drop-" + other, "id": other})
		if !answer.OK() {
			t.Fatalf("unsubscribe of another's row: %d/%q", answer.Status, answer.Code)
		}
	}
	if left := s.rows(t); len(left) != 3 {
		t.Fatalf("viewer a removed a subscription that is not its own: %d rows left", len(left))
	}

	// Its own goes.
	answer, _ = s.askAs(t, "web_viewer-a", 20, map[string]any{"type": "push-unsubscribe",
		"session": cloudops.MachineReplySession, "request": "req-drop-own", "id": ids["web_viewer-a"]})
	if !answer.OK() {
		t.Fatalf("viewer a could not unsubscribe its own row: %d/%q", answer.Status, answer.Code)
	}
	left := s.rows(t)
	if len(left) != 2 {
		t.Fatalf("after viewer a took its own back, %d rows are left, want 2", len(left))
	}
	for _, row := range left {
		if row.ID == ids["web_viewer-a"] {
			t.Fatalf("viewer a's own row survived its unsubscribe")
		}
	}
}

// TestACloudViewerDoesNotInheritThisMachinesOwnExemption is the one
// authorisation rule these words add, and the reason the three push writes
// carry `X-Clawdline-Actor: device`.
//
// `/v1/push/unsubscribe` removes a row only when it belongs to the device
// asking — otherwise one paired browser could quietly stop another one's
// notifications by naming its id. This machine's own token is exempt, because
// that exemption is how a script cleans up after itself.
//
// A Cloud viewer reaches these routes in process holding exactly that token
// (`internal/transport/cloud.LocalAuthorizer`), so without a word from the
// request itself a person on their phone would arrive wearing the script's
// exemption. The header takes it away and grants nothing: it cannot name a
// device, a capability or a sender.
func TestACloudViewerDoesNotInheritThisMachinesOwnExemption(t *testing.T) {
	s := newPushStandIn(t)

	// One subscription, made by the paired phone over this machine's own
	// network. It belongs to that device and to nobody else.
	subscription, err := json.Marshal(cloudSubscription(t, "https://web.push.apple.com/QWxpY2U"))
	if err != nil {
		t.Fatal(err)
	}
	rec := s.call(t, s.phone, "/v1/push/subscribe", string(subscription), false)
	if rec.Code != http.StatusOK {
		t.Fatalf("the phone could not subscribe: %d %s", rec.Code, rec.Body)
	}
	var subscribed struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &subscribed); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if subscribed.ID == "" {
		t.Fatalf("the answer names no subscription: %s", rec.Body)
	}
	drop := `{"id":"` + subscribed.ID + `"}`

	// This machine's own token, saying it is a device: judged as one, and a
	// row that is not its own is answered as though it were not there.
	if rec := s.call(t, s.local, "/v1/push/unsubscribe", drop, true); rec.Code != http.StatusOK {
		t.Fatalf("unsubscribe as a device: %d %s", rec.Code, rec.Body)
	}
	if left := s.rows(t); len(left) != 1 {
		t.Fatalf("a Cloud viewer removed a subscription that is not its own: %d rows left", len(left))
	}

	// The same token without that word is this machine, and the script's
	// exemption is still there.
	if rec := s.call(t, s.local, "/v1/push/unsubscribe", drop, false); rec.Code != http.StatusOK {
		t.Fatalf("unsubscribe as this machine: %d %s", rec.Code, rec.Body)
	}
	if left := s.rows(t); len(left) != 0 {
		t.Fatalf("this machine's own token could not clean up after itself: %d rows left", len(left))
	}
}

// TestACloudSubscriptionOpensTheHostedConsole is the whole of what the origin
// stored with a Cloud registration is for: a notification that arrives on a
// phone has to open the page the person was looking at.
//
// It is measured at the two places the value is used rather than only at the
// column it is written into — the store's row, and the envelope
// `adapterpush.Build` selects from it. An iPhone's endpoint is
// `web.push.apple.com`, so a row with a trustworthy origin takes Apple's
// Declarative Web Push envelope, and `navigate` is resolved against that
// origin. WebKit displays and navigates without waking the service worker, so
// `sw.js`'s `notificationclick` is not a second chance at this: the address in
// the envelope is the address the tap opens.
func TestACloudSubscriptionOpensTheHostedConsole(t *testing.T) {
	s := newPushStandIn(t)

	answer, _ := s.ask(t, 1, map[string]any{"type": "push-subscribe",
		"session": cloudops.MachineReplySession, "request": "req-sub",
		"subscription": cloudSubscription(t, "https://web.push.apple.com/QWxpY2U")})
	if !answer.OK() {
		t.Fatalf("the viewer could not subscribe: %d/%q %s",
			answer.Status, answer.Code, answer.Payload)
	}
	rows := s.rows(t)
	if len(rows) != 1 {
		t.Fatalf("one registration wrote %d subscriptions", len(rows))
	}
	if rows[0].Origin != domaincloud.DefaultAppOrigin {
		t.Errorf("the stored origin is %q, want the hosted console's %q",
			rows[0].Origin, domaincloud.DefaultAppOrigin)
	}

	message, _, ok := adapterpush.Build(adapterpush.Notification{
		Title: "Clawdline", Body: "一個 session 在等你", URL: "/"}, rows[0])
	if !ok {
		t.Fatal("no envelope could be built for this subscription")
	}
	if message.ContentType != "application/notification+json" {
		t.Fatalf("an Apple endpoint with an origin took the %q envelope", message.ContentType)
	}
	var declared struct {
		Notification struct {
			Navigate string `json:"navigate"`
		} `json:"notification"`
	}
	if err := json.Unmarshal(message.Plaintext, &declared); err != nil {
		t.Fatalf("the declarative payload does not parse: %v", err)
	}
	if want := domaincloud.DefaultAppOrigin + "/"; declared.Notification.Navigate != want {
		t.Errorf("tapping the notification opens %q, want %q", declared.Notification.Navigate, want)
	}
}

// TestACloudSubscriptionFollowsAConsoleSomebodyMoved is the same property for
// a machine pointed at a console of its own.
//
// The value is `cloud_app_origin`, which the link reads at startup and hands
// to its router, so a person running their own console — or a build pointed at
// a staging one — is followed there rather than to the constant. Writing the
// constant into the route would have passed the test above and stranded
// exactly those people.
func TestACloudSubscriptionFollowsAConsoleSomebodyMoved(t *testing.T) {
	const moved = "https://console.example"
	s := newPushStandInFor(t, moved)

	answer, _ := s.ask(t, 1, map[string]any{"type": "push-subscribe",
		"session": cloudops.MachineReplySession, "request": "req-sub",
		"subscription": cloudSubscription(t, "https://web.push.apple.com/QWxpY2U")})
	if !answer.OK() {
		t.Fatalf("the viewer could not subscribe: %d/%q %s",
			answer.Status, answer.Code, answer.Payload)
	}
	rows := s.rows(t)
	if len(rows) != 1 {
		t.Fatalf("one registration wrote %d subscriptions", len(rows))
	}
	if rows[0].Origin != moved {
		t.Errorf("the stored origin is %q, want the console this machine was pointed at, %q",
			rows[0].Origin, moved)
	}
}

// TestTheCSRFAnswerIsUnchanged is the other half of the header this change
// stopped overloading, held still.
//
// `LocalAuthorizer` stamps `Origin: http://127.0.0.1` because for "where did
// this change come from" the answer genuinely is this daemon, and the gate
// refuses a change that cannot say. Nothing here may move that: a Cloud write
// that arrived without a same-origin answer would be refused by the gate, and
// the way to find that out must not be a person's session going quiet.
func TestTheCSRFAnswerIsUnchanged(t *testing.T) {
	var seen *http.Request
	router := cloud.Router{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = r
			w.WriteHeader(http.StatusNoContent)
		}),
		Authorize: cloud.LocalAuthorizer("local-token", "machine-token"),
		AppOrigin: "https://console.example",
	}
	if _, err := router.Do(context.Background(), cloudops.LocalRequest{
		Method: http.MethodPost, Path: "/v1/push/subscribe", Body: []byte("{}")}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if got := seen.Header.Get("Origin"); got != "http://127.0.0.1" {
		t.Errorf("the request came from %q; the gate is told this daemon, and a Cloud "+
			"write with any other answer is refused as cross-origin", got)
	}
	if got := seen.Header.Get("Sec-Fetch-Site"); got != "same-origin" {
		t.Errorf("Sec-Fetch-Site is %q", got)
	}
	// And the console travels beside it, where no socket can put it.
	if got := cloud.AppOriginOf(seen.Context()); got != "https://console.example" {
		t.Errorf("the router named the console %q", got)
	}
	if got := seen.Header.Get("X-Clawdline-App-Origin"); got != "" {
		t.Errorf("the console travelled as a header (%q), which a tunnelled browser could send too", got)
	}
}

// cloudPushLineStandIn supplies a push client pointed at the fake Cloud API.
type cloudPushLineStandIn struct{ api string }

func (l cloudPushLineStandIn) PushClient() (adaptercloud.PushClient, bool) {
	if l.api == "" {
		return adaptercloud.PushClient{}, false
	}
	return adaptercloud.NewPushClient(l.api, "machine-credential-fixture"), true
}

// TestACloudSubscriptionIsSentThroughCloudEndToEnd: a Cloud viewer registers
// with Cloud's id over the relay word, and a notification this machine sends
// is sealed here and handed to Cloud's `POST /v1/push/send` — the endpoint
// itself is never POSTed to from this machine.
func TestACloudSubscriptionIsSentThroughCloudEndToEnd(t *testing.T) {
	const cloudID = "c1000000-0000-4000-8000-000000000001"
	s := newPushStandIn(t)
	endpoint := 0
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		endpoint++
		w.WriteHeader(http.StatusCreated)
	}))
	defer service.Close()
	var sent []map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/push/send" || r.Header.Get("Authorization") != "Bearer machine-credential-fixture" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		sent = append(sent, body)
		_, _ = w.Write([]byte(`{"status":"sent","push_status":201}`))
	}))
	defer api.Close()

	answer, _ := s.ask(t, 1, map[string]any{"type": "push-subscribe",
		"session": cloudops.MachineReplySession, "request": "req-sub",
		"subscription": cloudSubscription(t, service.URL+"/send"), "cloud_subscription_id": cloudID})
	if !answer.OK() {
		t.Fatalf("the viewer could not subscribe: %d/%q %s", answer.Status, answer.Code, answer.Payload)
	}
	if rows := s.rows(t); len(rows) != 1 || rows[0].CloudID != cloudID {
		t.Fatalf("stored %+v", rows)
	}

	// Not signed in: undeliverable, and never sent with this machine's key.
	if s.service.pushCourier() != nil {
		t.Fatal("a courier with no Cloud line")
	}
	delivery, err := s.service.PushSend(context.Background(), "Clawdline", "waiting", "", "", "")
	if err != nil || delivery.Sent != 0 || delivery.Failed != 1 || endpoint != 0 {
		t.Fatalf("without Cloud: %+v, %v, endpoint %d", delivery, err, endpoint)
	}

	s.service.runtime.CloudPushClient = cloudPushLineStandIn{api: api.URL}.PushClient
	delivery, err = s.service.PushSend(context.Background(), "Clawdline", "waiting", "", "", "")
	if err != nil || delivery.Sent != 1 {
		t.Fatalf("through Cloud: %+v, %v", delivery, err)
	}
	if endpoint != 0 {
		t.Fatalf("the endpoint was POSTed to directly %d times", endpoint)
	}
	if len(sent) != 1 || sent[0]["subscription_id"] != cloudID || sent[0]["ciphertext"] == "" {
		t.Fatalf("Cloud received %v", sent)
	}
}

func TestReadonlyCloudPushRegistrationKeepsItsReadLevelContract(t *testing.T) {
	s := newPushStandIn(t)
	s.bridge.Authority = func(_ context.Context, _ string, _ ed25519.PublicKey, write bool) cloudops.Authority {
		return cloudops.Authority{ClockReady: true, RosterReadable: true, RosterAllowsSender: true,
			WriteGateAllows: !write, ViewerReadOnly: write}
	}
	a, payload := s.ask(t, 1, map[string]any{"type": "push-subscribe", "session": cloudops.MachineReplySession,
		"request": "synthetic-readonly-push", "subscription": cloudSubscription(t, "https://fcm.googleapis.com/fcm/send/synthetic-readonly")})
	if !a.OK() {
		t.Fatalf("readonly subscribe: %d %s %s", a.Status, a.Code, a.Payload)
	}
	id, _ := bodyOf(t, payload)["id"].(string)
	if id == "" {
		t.Fatal("readonly subscription has no id")
	}
}

func bodyOf(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	out, ok := payload["body"].(map[string]any)
	if !ok {
		t.Fatalf("that answer carries no body: %v", payload)
	}
	return out
}
