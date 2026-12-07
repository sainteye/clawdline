package configops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/retryonce"
	"github.com/sainteye/clawdline/internal/productcopy"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The /v1/push/* routes, which are the Swift app's (`RemoteServer.swift`, the
// four cases under "Subscribing is read-level, deliberately").
//
// **Subscribing does not go through the write gate.** That gate is about typing
// into somebody's session, and asking to be told when one needs an answer is
// the opposite of that: it is the reading half arriving by a different road. A
// phone paired read-only is exactly the device this feature exists for.
//
// Everything a browser hands over is checked before it is believed. `endpoint`
// is a URL this machine will POST to from inside its own network whenever a
// session changes state, so an unchecked one is a request-forgery primitive
// handed to whoever holds a token. The checking is in
// internal/adapters/push.FromBrowser, beside the reason for it.

const (
	// A test notification keeps the product name as its title.
	pushTestTitle = "Clawdline"

	// pushSendDeadline is how long a route that owes its caller a delivery
	// result will wait for the fan-out. Every individual request already has
	// its own timeout and the retry budget bounds the rest; this is the outer
	// edge, so a push service having a very bad afternoon cannot hold a
	// browser's request open indefinitely.
	pushSendDeadline = 40 * time.Second
)

// pushState is one Store and Sender per state directory, made on first use.
//
// Per directory rather than per Server for the reason gate.go gives: the
// authority behind it is the only writer of that directory's files, and a
// second one would be a second writer.
//
// Only an opened store is kept. A failed open is not: until 2026-11-24 the
// error was held for the life of the daemon, so one transient read or mkdir
// failure refused every /v1/push/ route and stopped phone notifications until a
// restart. retryonce.Keyed runs one open per directory at a time and retries
// after any failure without blocking unrelated directories.
var pushStores retryonce.Keyed[string, *adapterpush.Store]

func (s *Service) push() (*adapterpush.Store, error) {
	return pushStores.Do(s.stateDir, func() (*adapterpush.Store, error) {
		store, err := adapterpush.Open(s.stateDir, daemonports.ReservedStateDirs()...)
		if err != nil {
			log.Printf("push: the store at %s could not be opened; the next request tries again: %v", s.stateDir, err)
			return nil, err
		}
		// A new subscription is refused at the register's limit.
		store.SetLimit(httptransport.CapacityLimit(capacity.PushSubscriptions))
		return store, nil
	})
}

// pushRoute is every /v1/push/ path. One handler rather than four
// registrations, so the four names are read in one place and an unknown one is
// a 404 rather than a prefix match on the nearest.
func (s *Service) pushRoute(w http.ResponseWriter, r *http.Request) {
	p := httptransport.RoutePath(r)
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	post := r.Method == http.MethodPost
	switch {
	case get && p == "/v1/push/key":
		s.pushKeyRoute(w, r)
	case post && p == "/v1/push/subscribe":
		s.pushSubscribeRoute(w, r)
	case post && p == "/v1/push/test":
		s.pushTestRoute(w, r)
	case post && p == "/v1/push/unsubscribe":
		s.pushUnsubscribeRoute(w, r)
	default:
		httptransport.WriteNoSuchRoute(w, r)
	}
}

// pushKeyRoute hands over the application server key.
//
// Asking for it is what mints one, and that is deliberate: the key is an
// identity, and a machine nobody has ever asked to be notified by should not be
// growing key material. The page asks for it at the moment somebody presses
// "notify me", and not before.
func (s *Service) pushKeyRoute(w http.ResponseWriter, r *http.Request) {
	store, err := s.push()
	if err != nil {
		writePushStoreFailure(w, err)
		return
	}
	key, err := store.VAPIDKey()
	if err != nil {
		writePushStoreFailure(w, err)
		return
	}
	httptransport.WriteJSON(w, contract.PushKey{Key: key.PublicKey()})
}

func (s *Service) pushSubscribeRoute(w http.ResponseWriter, r *http.Request) {
	device, ok := pushDevice(w, r)
	if !ok {
		return
	}
	store, err := s.push()
	if err != nil {
		writePushStoreFailure(w, err)
		return
	}
	// Validated rather than stored as given. See FromBrowser.
	subscription, ok := adapterpush.FromBrowser(httptransport.ReadObjectBody(r), newPushID(), device,
		pushWebAppOrigin(r))
	if !ok {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "That is not a usable push subscription.")
		return
	}
	if err := store.Add(subscription); err != nil {
		writePushStoreFailure(w, err)
		return
	}
	// In the audit log with everything else: a new subscription is a new
	// destination for notices about what somebody is working on, which is
	// exactly the kind of change the question "what did they do while they
	// were in" needs an answer for.
	fields := map[string]string{"id": subscription.ID, "device": device, "host": subscription.Host()}
	if subscription.Cloud() {
		fields["cloud_subscription_id"] = subscription.CloudID
	}
	s.auditPush("push.subscribe", fields)
	httptransport.WriteJSON(w, contract.PushSubscribed{OK: true, ID: subscription.ID})
}

// pushWebAppOrigin is the web app this subscription belongs to — the page that
// will be opened when somebody taps a notification sent to it, months from
// now.
//
// **That is not the same question as "where did this request come from", even
// though one header was answering both.** For a browser they coincide: the
// page asking to be notified is the page the person is looking at, and its
// Origin says so. For a Cloud viewer they do not. The request is dispatched in
// this process on the person's behalf, and `internal/transport/cloud`'s
// `LocalAuthorizer` stamps `Origin: http://127.0.0.1` on it, which is the
// truthful answer to the CSRF question and the wrong answer to this one: the
// person is looking at `app.clawdline.com` on a phone, where `127.0.0.1` opens
// nothing. Stored, that address goes into every notification this daemon later
// sends — an iPhone's endpoint is `push.apple.com`, so a row with an origin
// takes Apple's declarative envelope and its `navigate` is resolved against
// exactly this value, and WebKit never wakes `sw.js` to give the tap a second
// chance.
//
// So the Cloud line says which console it is answering for, in the request's
// context where nothing arriving over a socket can put it (`WithAppOrigin`),
// and it is the settings' `cloud_app_origin` — a person who pointed this
// machine at their own console is followed there. Every other request is a
// browser speaking for itself and is read exactly as before.
func pushWebAppOrigin(r *http.Request) string {
	if console := cloudtransport.AppOriginOf(r.Context()); console != "" {
		return console
	}
	return r.Header.Get("Origin")
}

// pushTestRoute sends one notification to the asking device, and waits for the
// receipt.
//
// Read-level, like subscribing: this reaches nobody but the person who asked,
// and it is the only way to answer "did that work" without waiting for a
// session to need you — which is a long way to go to find out whether a key was
// minted correctly.
func (s *Service) pushTestRoute(w http.ResponseWriter, r *http.Request) {
	device, ok := pushDevice(w, r)
	if !ok {
		return
	}
	store, err := s.push()
	if err != nil {
		writePushStoreFailure(w, err)
		return
	}
	mine, err := store.ForDevice(device)
	if err != nil {
		writePushStoreFailure(w, err)
		return
	}
	if len(mine) == 0 {
		httptransport.WriteAuthRefusal(w, http.StatusConflict, "not_subscribed",
			"This device has not asked for notifications yet.")
		return
	}
	// The words are what keeps a test a test: a phone shows `Clawdline` over
	// the test sentence, which no session has ever been called. **Only the
	// address moves.** What an optional session_id buys is the other half of
	// the question this route exists to answer — not only *did a notification
	// arrive* but *does tapping one get me back to my session* — and that half
	// was unaskable while every test push went to the list.
	body := httptransport.ReadObjectBody(r)
	asked, _ := body["session_id"].(string)
	url := s.pushSessionURL(r.Context(), asked)

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), pushSendDeadline)
	defer cancel()
	sender := &adapterpush.Sender{Store: store, Cloud: s.pushCourier()}
	// No tag, and no mark. A test that arrived must never be mistaken for a
	// session that needs you, so it carries no project and nothing that would
	// replace a real notification already on the phone.
	delivery, err := sender.Send(ctx, adapterpush.Notification{
		Title: pushTestTitle, Body: productcopy.Format(daemonports.ProductLanguage(s.stateDir), "push.test", nil), URL: url,
	}, device)
	if err != nil {
		writePushStoreFailure(w, err)
		return
	}
	s.auditPush("push.test", map[string]string{"device": device, "url": url})
	httptransport.WriteJSON(w, contract.PushSent{
		OK: delivery.Sent > 0, Sent: int64(delivery.Sent), Failed: int64(delivery.Failed),
	})
}

// pushUnsubscribeRoute takes a subscription back.
//
// The id names a row this machine wrote, and it is only removed when it belongs
// to the device asking — otherwise one paired browser could quietly stop
// another one's notifications by naming its id. This machine's own token is
// exempt, because it is how a script cleans up after itself.
func (s *Service) pushUnsubscribeRoute(w http.ResponseWriter, r *http.Request) {
	device, ok := pushDevice(w, r)
	if !ok {
		return
	}
	store, err := s.push()
	if err != nil {
		writePushStoreFailure(w, err)
		return
	}
	id, _ := httptransport.ReadObjectBody(r)["id"].(string)
	if id == "" {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "That needs an id.")
		return
	}
	rows, err := store.Subscriptions()
	if err != nil {
		writePushStoreFailure(w, err)
		return
	}
	local := httptransport.AccessOf(r).Verdict().Local
	for _, row := range rows {
		if row.ID != id {
			continue
		}
		if row.Device != device && !local {
			// Answered as though it were not there, because it is not this
			// device's: telling one browser that another one's subscription
			// exists is the disclosure, not the removal.
			break
		}
		if _, _, err := store.Remove(id); err != nil {
			writePushStoreFailure(w, err)
			return
		}
		s.auditPush("push.unsubscribe", map[string]string{"id": id, "device": row.Device})
		break
	}
	// Ok either way. Unsubscribing twice is what a reload of the page looks
	// like, and a browser that has already dropped its own subscription must
	// not be told its cleanup failed.
	httptransport.WriteJSON(w, contract.PushOK{OK: true})
}

// PushSend is the seam for everything that is not the test button: a session
// that started waiting, a schedule that failed, a task that was delivered.
//
// It is here rather than in the adapter because the decision "who is told" is
// this daemon's and not the transport's, and because nothing else may mint the
// store. Callers pass a session id when the notification is about one, so the
// tap lands on that session rather than on the list.
func (s *Service) PushSend(ctx context.Context, title, body, sessionID, tag, icon string) (adapterpush.Delivery, error) {
	store, err := s.push()
	if err != nil {
		return adapterpush.Delivery{}, err
	}
	url := s.pushDestinationURL(ctx, sessionID)
	sender := &adapterpush.Sender{Store: store, Cloud: s.pushCourier()}
	return sender.Send(ctx, adapterpush.Notification{
		Title: title, Body: body, URL: url, Tag: tag, Icon: icon, Silent: adapterpush.QuietFromContext(ctx),
	}, "")
}

func (s *Service) pushDestinationURL(ctx context.Context, sessionID string) string {
	if bot, conversation := adapterpush.BotDestinationFromContext(ctx); bot != "" && conversation != "" {
		url := adapterpush.BotDestinationURL(bot, conversation, s.runtime.BotPushMachine())
		if decision := adapterpush.BotDecisionFromContext(ctx); decision != "" {
			url += "&decision=" + neturl.QueryEscape(decision)
		}
		if message := adapterpush.BotMessageFromContext(ctx); message != "" {
			url += "&message=" + neturl.QueryEscape(message)
		}
		return url
	}
	return s.pushSessionURL(ctx, sessionID)
}

// pushCourier is Cloud's `POST /v1/push/send` for this state directory, or nil
// when no link is registered or the link has no enrolled identity. nil is not
// an error: a subscription made against this machine's own key never needs it,
// and one made against Cloud's is then counted as undeliverable (docs/push.md).
func (s *Service) pushCourier() adapterpush.CloudCourier {
	if s.runtime.CloudPushClient == nil {
		return nil
	}
	client, ok := s.runtime.CloudPushClient()
	if !ok {
		return nil
	}
	return cloudCourier{client}
}

// cloudCourier puts the push package's words on the Cloud adapter's.
type cloudCourier struct{ client adaptercloud.PushClient }

func (c cloudCourier) Forward(ctx context.Context, m adapterpush.CloudMessage) (adapterpush.CloudReply, error) {
	reply, err := c.client.Send(ctx, adaptercloud.PushSendRequest{
		SubscriptionID: m.SubscriptionID, Ciphertext: m.Ciphertext, ContentType: m.ContentType,
		TTL: m.TTL, Urgency: m.Urgency, Topic: m.Topic,
	})
	return adapterpush.CloudReply{Status: reply.Status, Code: reply.Code,
		PushStatus: reply.PushStatus, RetryAfter: reply.RetryAfter}, err
}

// pushSessionURL is the Swift app's `Orchestrator.pushURL(forSessionID:watching:)`:
// the address of a session this machine is actually watching, and otherwise the
// list.
//
// Checked before it is promised. The id comes from a browser naming what it
// happens to have open, and an address that opens nothing would be a worse
// answer than the list.
func (s *Service) pushSessionURL(ctx context.Context, id string) string {
	if id == "" {
		return "/"
	}
	read, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if s.runtime.SessionGeneration != nil {
		if generation, ok := s.runtime.SessionGeneration(read, id); ok {
			return adapterpush.SessionDestinationURL(id, s.runtime.ExecutionMachine(), generation)
		}
	}
	return "/"
}

// pushDevice is the paired device asking, or a refusal in the Swift app's
// words. Every one of these routes needs one: the gate has already required a
// token, and this is the name behind it.
//
// A Cloud viewer is its own device here (`httptransport.ActorOf`), so two phones on the
// account keep a subscription each, and neither can remove or test the
// other's — nor this machine's own console's.
func pushDevice(w http.ResponseWriter, r *http.Request) (string, bool) {
	v := httptransport.AccessOf(r).Verdict()
	if !v.Allowed || v.Device == "" {
		httptransport.WriteAuthRefusal(w, http.StatusUnauthorized, "unauthorized", "This needs a paired device.")
		return "", false
	}
	return httptransport.ActorOf(r), true
}

// newPushID names one stored subscription. It is this machine's name for a row
// and never a secret: the capability is the endpoint, which stays on this disk.
func newPushID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// A machine whose randomness has failed must not fall back to a
		// guessable name; there is nothing useful left to do here.
		return time.Now().UTC().Format("20060102150405.000000000")
	}
	return hex.EncodeToString(b)
}

// writePushStoreFailure is the refusal for a push store that could not be read
// or written. It never repeats the underlying path or error to a browser — that
// is what the log is for — and it is deliberately not a 404: "there is nothing
// subscribed" and "this machine cannot tell" are different answers.
func writePushStoreFailure(w http.ResponseWriter, err error) {
	log.Printf("push: %v", err)
	switch {
	case errors.Is(err, adapterpush.ErrSubscriptionsFull), errors.Is(err, adapterpush.ErrSubscriptionsTooLarge):
		// Full, not broken: the register's `push.subscriptions` row, which
		// only a person makes room in.
		httptransport.WriteAuthRefusal(w, http.StatusInsufficientStorage, "subscriptions_full",
			"This machine already notifies as many devices as it keeps. Turn notifications off on one you no longer use, then try again.")
	case errors.Is(err, adapterpush.ErrNotRegular), errors.Is(err, adapterpush.ErrUnreadable),
		errors.Is(err, adapterpush.ErrForeignDir):
		httptransport.WriteAuthRefusal(w, http.StatusServiceUnavailable, "store_unavailable",
			"The notification store could not be read.")
	default:
		httptransport.WriteAuthRefusal(w, http.StatusInternalServerError, "internal",
			"That could not be done.")
	}
}

func (s *Service) auditPush(event string, fields map[string]string) {
	if s.runtime.Audit != nil {
		s.runtime.Audit(event, fields)
	}
}

// PushReading supplies the live measurement in the daemon capacity report.
func (s *Service) PushReading() capacity.Reading {
	// Measuring does not make the push directory: a machine nobody
	// has asked to notify them holds no subscriptions, and that is a
	// known zero rather than a store opened to find out.
	if _, held := pushStores.Value(s.stateDir); !held {
		_, err := os.Lstat(filepath.Join(s.stateDir, adapterpush.DirName, adapterpush.SubscriptionsFile))
		if errors.Is(err, os.ErrNotExist) {
			return capacity.Reading{Known: true, Note: "nothing has subscribed on this machine"}
		}
	}
	store, err := s.push()
	if err != nil {
		return capacity.Unmeasured(err.Error())
	}
	reading := store.Reading()
	// A subscription made against Cloud's key can only be delivered
	// through Cloud, and a machine that is not signed in never falls
	// back to its own key, so it says here that it is holding rows it
	// cannot send to.
	if n := store.CloudSubscriptions(); n > 0 && s.pushCourier() == nil {
		reading.Note = fmt.Sprintf("%d subscription(s) made through Clawdline Cloud are undeliverable: this machine is not signed in to Cloud", n)
	}
	return reading
}
