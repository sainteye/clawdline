package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
)

// ScheduleWebhookClient is the machine-credential side of the public webhook
// protocol. Creation returns a one-time trigger URL directly to its caller;
// the secret must never enter this daemon's store or logs.
type ScheduleWebhookClient struct {
	Client     *AccountClient
	Credential string
}

// NewScheduleWebhookClient gives claim's server-side long poll room to return.
// AccountClient's ordinary opening timeout is deliberately shorter than the
// protocol's 20-second wait and would cancel every empty claim first.
func NewScheduleWebhookClient(baseURL, credential string) ScheduleWebhookClient {
	client := NewAccountClient(baseURL)
	client.HTTP = &http.Client{Timeout: 35 * time.Second}
	return ScheduleWebhookClient{Client: client, Credential: credential}
}

// Create returns a credential only on the first response; replay is public-safe.
func (c ScheduleWebhookClient) Create(ctx context.Context, machineID, key string) (schedulewebhook.Created, error) {
	var out schedulewebhook.Created
	if err := c.Client.postWithHeaders(ctx, "/v1/schedule-webhooks", c.Credential,
		map[string]any{"machine_id": machineID}, map[string]string{"Idempotency-Key": key}, &out); err != nil {
		return out, err
	}
	if out.Schema != "clawdline.schedule_webhook.management.v1" || out.Hook.ID == "" || out.Hook.MachineID != machineID {
		return schedulewebhook.Created{}, fmt.Errorf("%w: invalid webhook creation response", ErrIncompatible)
	}
	return out, nil
}

// ScheduleClockManaged reads ownership using the credential of the machine
// bound to the hook. An older Cloud can identify a clock-only hook, but its
// omission of clock_managed cannot distinguish a public clock from a plain hook.
func (c ScheduleWebhookClient) ScheduleClockManaged(ctx context.Context, machineID, hookID string) (bool, error) {
	var out struct {
		Schema string `json:"schema"`
		Hook   struct {
			ID           string `json:"hook_id"`
			MachineID    string `json:"machine_id"`
			ClockOnly    bool   `json:"clock_only"`
			ClockManaged *bool  `json:"clock_managed"`
		} `json:"hook"`
	}
	path := "/v1/schedule-webhooks/" + url.PathEscape(hookID)
	if err := c.Client.getJSON(ctx, path, c.Credential, &out); err != nil {
		return false, err
	}
	if out.Schema != "clawdline.schedule_webhook.management.v1" || out.Hook.ID != hookID || out.Hook.MachineID != machineID {
		return false, fmt.Errorf("%w: invalid webhook ownership response", ErrIncompatible)
	}
	if out.Hook.ClockOnly {
		return true, nil
	}
	if out.Hook.ClockManaged != nil {
		return *out.Hook.ClockManaged, nil
	}
	return false, fmt.Errorf("%w: webhook ownership was not reported", ErrIncompatible)
}

// InvestigationBindingPurpose is the one purpose a machine may declare when it
// activates a hook: it bound the hook to a trigger-only `health_investigation`
// schedule. It names no schedule title, instruction or secret.
const InvestigationBindingPurpose = "health_investigation"

// ErrCloudUpgradeRequired is a Cloud that predates `binding_purpose` refusing
// it. The activation is not retried without the purpose under the same key:
// the hook would be active yet not known as an investigation destination.
var ErrCloudUpgradeRequired = errors.New("the control plane does not yet accept an investigation binding purpose")

// Activate asks Cloud to turn the hook on at expectedRevision, the revision it
// is at. A new hook is at 0; Cloud's `/move` raises it, and Cloud refuses
// `stale_revision` for any other number, so a moved hook is activated at the
// revision the move answered. The answer must be the next revision, active.
// Its body is `{"expected_revision": n}` and nothing else.
func (c ScheduleWebhookClient) Activate(ctx context.Context, hookID, requestID string, expectedRevision int64) (int64, error) {
	return c.activate(ctx, hookID, requestID, expectedRevision, "")
}

// ActivateInvestigation is Activate declaring InvestigationBindingPurpose,
// for a hook bound to a trigger-only investigation schedule. A Cloud that
// refuses the field as unknown answers ErrCloudUpgradeRequired.
func (c ScheduleWebhookClient) ActivateInvestigation(ctx context.Context, hookID, requestID string, expectedRevision int64) (int64, error) {
	return c.activate(ctx, hookID, requestID, expectedRevision, InvestigationBindingPurpose)
}

func (c ScheduleWebhookClient) activate(ctx context.Context, hookID, requestID string, expectedRevision int64, purpose string) (int64, error) {
	if expectedRevision < 0 {
		return 0, fmt.Errorf("%w: negative schedule webhook revision", ErrIncompatible)
	}
	path := "/v1/schedule-webhooks/" + url.PathEscape(hookID) + "/activate"
	var out struct {
		Schema string `json:"schema"`
		Hook   struct {
			HookID   string `json:"hook_id"`
			State    string `json:"state"`
			Revision int64  `json:"revision"`
		} `json:"hook"`
	}
	body := map[string]any{"expected_revision": expectedRevision}
	if purpose != "" {
		body["binding_purpose"] = purpose
	}
	if err := c.Client.postWithHeaders(ctx, path, c.Credential,
		body, map[string]string{"Idempotency-Key": requestID}, &out); err != nil {
		var refusal *APIError
		if purpose != "" && errors.As(err, &refusal) && refusal.Status == 400 && refusal.Code == "unknown_field" {
			return 0, fmt.Errorf("%w: %v", ErrCloudUpgradeRequired, err)
		}
		return 0, err
	}
	if out.Schema != "clawdline.schedule_webhook.management.v1" || out.Hook.HookID != hookID ||
		out.Hook.State != "active" || out.Hook.Revision != expectedRevision+1 {
		return 0, fmt.Errorf("%w: invalid schedule webhook activation", ErrIncompatible)
	}
	return out.Hook.Revision, nil
}

func (c ScheduleWebhookClient) Claim(ctx context.Context, waitSeconds int) (schedulewebhook.ClaimResult, error) {
	if waitSeconds < 0 || waitSeconds > 25 {
		return schedulewebhook.ClaimResult{}, fmt.Errorf("%w: invalid webhook wait", ErrIncompatible)
	}
	var out struct {
		Schema     string                 `json:"schema"`
		Delivery   *schedulewebhook.Claim `json:"delivery"`
		ServerTime string                 `json:"server_time"`
		PollAfter  int                    `json:"poll_after_ms"`
	}
	if err := c.Client.post(ctx, "/v1/schedule-webhook-deliveries/claim", c.Credential,
		map[string]any{"protocol": schedulewebhook.ClaimProtocol, "wait_seconds": waitSeconds}, &out); err != nil {
		return schedulewebhook.ClaimResult{}, err
	}
	if out.Schema != schedulewebhook.ClaimSchema || out.ServerTime == "" || out.PollAfter < 0 || out.PollAfter > 300000 {
		return schedulewebhook.ClaimResult{}, fmt.Errorf("%w: invalid schedule webhook claim", ErrIncompatible)
	}
	return schedulewebhook.ClaimResult{Delivery: out.Delivery, ServerTime: out.ServerTime,
		PollAfter: time.Duration(out.PollAfter) * time.Millisecond}, nil
}

func (c ScheduleWebhookClient) Receipt(ctx context.Context, deliveryID string, receipt schedulewebhook.Receipt) (schedulewebhook.ReceiptAck, error) {
	path := "/v1/schedule-webhook-deliveries/" + url.PathEscape(deliveryID) + "/receipts"
	var out struct {
		Schema         string `json:"schema"`
		DeliveryID     string `json:"delivery_id"`
		ReceiptVersion int    `json:"receipt_version"`
		State          string `json:"state"`
		AcknowledgedAt string `json:"acknowledged_at"`
		Duplicate      bool   `json:"duplicate"`
	}
	key := fmt.Sprintf("receipt:%s:%d", deliveryID, receipt.ReceiptVersion)
	if err := c.Client.postWithHeaders(ctx, path, c.Credential, receipt,
		map[string]string{"Idempotency-Key": key}, &out); err != nil {
		return schedulewebhook.ReceiptAck{}, err
	}
	if out.Schema != "clawdline.schedule_webhook.receipt_ack.v1" || out.DeliveryID != deliveryID ||
		out.ReceiptVersion != receipt.ReceiptVersion || out.State == "" || out.AcknowledgedAt == "" {
		return schedulewebhook.ReceiptAck{}, fmt.Errorf("%w: invalid schedule webhook receipt acknowledgement", ErrIncompatible)
	}
	return schedulewebhook.ReceiptAck{DeliveryID: out.DeliveryID, ReceiptVersion: out.ReceiptVersion,
		State: out.State, AcknowledgedAt: out.AcknowledgedAt, Duplicate: out.Duplicate}, nil
}

// InvestigationBundle reads only through the leased machine transport. There
// is one request per claim, a hard deadline and no transport-level retry.
func (c ScheduleWebhookClient) InvestigationBundle(ctx context.Context, claim schedulewebhook.Claim) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(schedulewebhook.MaxInvestigationReadSeconds)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Client.BaseURL+"/v1/schedule-webhook-deliveries/"+url.PathEscape(claim.DeliveryID)+"/investigation-bundle", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Credential)
	req.Header.Set("X-Clawdline-Lease", claim.Lease.Token)
	// Refuse redirects so credentials and leases cannot follow a supplied URL.
	client := *c.Client.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, schedulewebhook.MaxInvestigationBundleBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > schedulewebhook.MaxInvestigationBundleBytes {
		return nil, schedulewebhook.ErrInvestigationInvalid
	}
	if resp.StatusCode >= 400 {
		return nil, decodeAPIError("investigation-bundle", resp.StatusCode, raw)
	}
	if resp.StatusCode != http.StatusOK || !json.Valid(raw) {
		return nil, schedulewebhook.ErrInvestigationInvalid
	}
	return raw, nil
}
