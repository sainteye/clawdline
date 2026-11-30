package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
)

func TestScheduleWebhookClientUsesMachineCredentialAndIdempotencyKeys(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/schedule-webhooks/swh_test/activate", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer machine-secret" || r.Header.Get("Idempotency-Key") != "request-1" {
			t.Errorf("activation headers: %v", r.Header)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["expected_revision"] != float64(0) {
			t.Errorf("activation body: %v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"schema": "clawdline.schedule_webhook.management.v1",
			"hook": map[string]any{"hook_id": "swh_test", "state": "active", "revision": 1}})
	})
	mux.HandleFunc("/v1/schedule-webhook-deliveries/claim", func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request["protocol"] != "clawdline.schedule_webhook.v2" {
			t.Errorf("claim protocol: %v", request)
		}
		if r.Header.Get("Authorization") != "Bearer machine-secret" {
			t.Errorf("claim authorization: %v", r.Header)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"schema": schedulewebhook.ClaimSchema,
			"delivery": nil, "server_time": "2026-09-21T00:00:00Z", "poll_after_ms": 250})
	})
	mux.HandleFunc("/v1/schedule-webhook-deliveries/swd_test/receipts", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Idempotency-Key") != "receipt:swd_test:1" {
			t.Errorf("receipt headers: %v", r.Header)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["task_id"]; !ok || body["task_id"] != nil {
			t.Errorf("receipt must carry task_id:null: %v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"schema": "clawdline.schedule_webhook.receipt_ack.v1",
			"delivery_id": "swd_test", "receipt_version": 1, "state": "accepted",
			"acknowledged_at": "2026-09-21T00:00:00Z", "duplicate": false})
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client := ScheduleWebhookClient{Client: NewAccountClient(server.URL), Credential: "machine-secret"}
	if revision, err := client.Activate(context.Background(), "swh_test", "request-1", 0); err != nil || revision != 1 {
		t.Fatalf("activate: %d %v", revision, err)
	}
	if claim, err := client.Claim(context.Background(), 20); err != nil || claim.Delivery != nil || claim.PollAfter.Milliseconds() != 250 {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	receipt := schedulewebhook.Receipt{Schema: schedulewebhook.ReceiptSchema, ReceiptVersion: 1,
		Kind: "mac_durable_accepted", OccurredAt: "2026-09-21T00:00:00Z", MacBuild: "test"}
	if ack, err := client.Receipt(context.Background(), "swd_test", receipt); err != nil || ack.ReceiptVersion != 1 {
		t.Fatalf("receipt: %+v %v", ack, err)
	}
}

func TestInvestigationBundleReadIsLeasedBoundedAndNeverRedirected(t *testing.T) {
	for _, mode := range []string{"ok", "too_large", "refused", "redirect", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "GET" || r.URL.Path != "/v1/schedule-webhook-deliveries/swd_fixture/investigation-bundle" || r.Header.Get("X-Clawdline-Lease") != "fixture-lease" || r.Header.Get("Authorization") != "Bearer fixture-machine" {
					t.Error("wrong machine lease transport")
				}
				switch mode {
				case "too_large":
					_, _ = w.Write([]byte(strings.Repeat(" ", schedulewebhook.MaxInvestigationBundleBytes+1)))
				case "refused":
					w.WriteHeader(404)
					_, _ = w.Write([]byte(`{"error":{"code":"investigation_unavailable","message":"Unavailable"}}`))
				case "redirect":
					w.Header().Set("Location", "/credential-sink")
					w.WriteHeader(302)
				case "timeout":
					<-r.Context().Done()
				default:
					_, _ = w.Write([]byte(`{"schema":"fixture"}`))
				}
			}))
			defer server.Close()
			client := NewScheduleWebhookClient(server.URL, "fixture-machine")
			ctx := context.Background()
			if mode == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 20*time.Millisecond)
				defer cancel()
			}
			raw, err := client.InvestigationBundle(ctx, schedulewebhook.Claim{DeliveryID: "swd_fixture", Lease: schedulewebhook.Lease{Token: "fixture-lease"}})
			if mode == "ok" {
				if err != nil || string(raw) != `{"schema":"fixture"}` {
					t.Fatalf("%s %v", raw, err)
				}
			} else if err == nil {
				t.Fatal("accepted failed/oversized/redirected read")
			}
			if calls != 1 {
				t.Fatalf("made %d requests, want exactly one", calls)
			}
		})
	}
}

func TestScheduleWebhookClientOutlivesTheProtocolLongPoll(t *testing.T) {
	client := NewScheduleWebhookClient("https://api.example.test", "credential")
	if client.Client.HTTP.Timeout <= 25*time.Second {
		t.Fatalf("webhook timeout %s cannot outlive a 25s server wait", client.Client.HTTP.Timeout)
	}
}

// TestOnlyAnInvestigationActivationCarriesThePurpose: an ordinary activation
// sends the body it always sent; the investigation one adds the purpose, the
// same on a retry; and an old Cloud's `unknown_field` is a typed upgrade
// refusal with no second request without the purpose.
func TestOnlyAnInvestigationActivationCarriesThePurpose(t *testing.T) {
	var bodies []string
	old := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, r.Header.Get("Idempotency-Key")+" "+string(raw))
		w.Header().Set("Content-Type", "application/json")
		if old && strings.Contains(string(raw), "binding_purpose") {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"code":"unknown_field","message":"Unknown field binding_purpose"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"schema":"clawdline.schedule_webhook.management.v1","hook":{"hook_id":"swh_test","state":"active","revision":1}}`))
	}))
	defer server.Close()
	client := ScheduleWebhookClient{Client: NewAccountClient(server.URL), Credential: "machine-secret"}
	ctx := context.Background()
	if _, err := client.Activate(ctx, "swh_test", "plain-1", 0); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := client.ActivateInvestigation(ctx, "swh_test", "inv-1", 0); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{`plain-1 {"expected_revision":0}`,
		`inv-1 {"binding_purpose":"health_investigation","expected_revision":0}`,
		`inv-1 {"binding_purpose":"health_investigation","expected_revision":0}`}
	if fmt.Sprint(bodies) != fmt.Sprint(want) {
		t.Fatalf("bodies %q, want %q", bodies, want)
	}

	old, bodies = true, nil
	_, err := client.ActivateInvestigation(ctx, "swh_test", "inv-2", 0)
	if !errors.Is(err, ErrCloudUpgradeRequired) {
		t.Fatalf("an old Cloud answered %v, want ErrCloudUpgradeRequired", err)
	}
	if len(bodies) != 1 {
		t.Fatalf("an old Cloud was asked %d times: %q", len(bodies), bodies)
	}
	// An ordinary activation's 400 is not read as an upgrade: it carries no purpose.
	if _, err := client.Activate(ctx, "swh_test", "plain-2", 0); err != nil {
		t.Fatalf("an ordinary activation on an old Cloud: %v", err)
	}
}

func TestWebhookCreationUsesOnlyThisMachineAndNeverRecoversAReplaySecret(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/schedule-webhooks" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer machine-secret" || r.Header.Get("Idempotency-Key") != "same-key" {
				t.Errorf("invalid creation request")
			}
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["machine_id"] != "mac_self" {
				t.Errorf("unexpected creation body")
			}
			secret := "https://api.example.test/v1/schedule-webhook-trigger/secret"
			if duplicate {
				secret = ""
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"schema": "clawdline.schedule_webhook.management.v1", "hook": map[string]any{"hook_id": "swh_self", "machine_id": "mac_self", "state": "pending_binding"}, "public_url": secret, "secret_available": !duplicate, "duplicate": duplicate})
		}))
		client := NewScheduleWebhookClient(server.URL, "machine-secret")
		made, err := client.Create(context.Background(), "mac_self", "same-key")
		server.Close()
		if err != nil || made.Duplicate != duplicate || made.SecretAvailable == duplicate || (duplicate && made.PublicURL != "") {
			t.Fatalf("creation replay contract failed: %v", err)
		}
	}
}

func TestScheduleClockOwnershipUsesTheBoundMachineAndAnExplicitAnswer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fields  map[string]any
		managed bool
		unknown bool
	}{
		{name: "ordinary webhook", fields: map[string]any{"clock_managed": false}},
		{name: "public Cloud clock", fields: map[string]any{"clock_managed": true}, managed: true},
		{name: "older Cloud clock-only hook", fields: map[string]any{"clock_only": true}, managed: true},
		{name: "older Cloud public hook", unknown: true},
		{name: "another machine's clock", fields: map[string]any{"clock_managed": true, "machine_id": "other"}, unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/schedule-webhooks/swh_test" ||
					r.Header.Get("Authorization") != "Bearer machine-secret" {
					t.Errorf("unexpected ownership request: %v %v", r.Method, r.URL)
				}
				hook := map[string]any{"hook_id": "swh_test", "machine_id": "machine"}
				for key, value := range tc.fields {
					hook[key] = value
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"schema": "clawdline.schedule_webhook.management.v1", "hook": hook,
				})
			}))
			defer server.Close()
			client := NewScheduleWebhookClient(server.URL, "machine-secret")
			managed, err := client.ScheduleClockManaged(context.Background(), "machine", "swh_test")
			if managed != tc.managed || (err != nil) != tc.unknown {
				t.Fatalf("ownership: managed=%v, err=%v", managed, err)
			}
		})
	}
}
