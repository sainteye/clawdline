package cloud

// The machine-to-machine peer control plane is separate from browser pairing.
// These methods only carry machine-authenticated metadata; no plaintext Agent
// message or handoff body is sent to the API.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
)

func (c *AccountClient) PeerMachines(ctx context.Context, credential string) ([]agenthandoff.PeerMachine, error) {
	records, err := c.Machines(ctx, credential)
	if err != nil {
		return nil, err
	}
	out := make([]agenthandoff.PeerMachine, len(records))
	for i, r := range records {
		out[i] = agenthandoff.PeerMachine{ID: r.ID, KeyFingerprint: r.KeyFingerprint, RevokedAt: r.RevokedAt}
	}
	return out, nil
}

func (c *AccountClient) StartPeerPair(ctx context.Context, credential string, input agenthandoff.PeerPairStart) (agenthandoff.PeerPair, error) {
	var out agenthandoff.PeerPair
	err := c.post(ctx, "/v1/peer/pairs", credential, input, &out)
	return out, err
}

func (c *AccountClient) GetPeerPair(ctx context.Context, credential, id string) (agenthandoff.PeerPair, error) {
	var out agenthandoff.PeerPair
	err := c.getJSON(ctx, "/v1/peer/pairs/"+url.PathEscape(id), credential, &out)
	return out, err
}

func (c *AccountClient) AcceptPeerPair(ctx context.Context, credential, id string, input agenthandoff.PeerPairAccept) (agenthandoff.PeerPair, error) {
	var out agenthandoff.PeerPair
	err := c.post(ctx, "/v1/peer/pairs/"+url.PathEscape(id)+"/accept", credential, input, &out)
	return out, err
}

func (c *AccountClient) RevokePeerPair(ctx context.Context, credential, id string) error {
	return c.deletePeer(ctx, "/v1/peer/pairs/"+url.PathEscape(id), credential)
}

func (c *AccountClient) CreatePeerGrant(ctx context.Context, credential string, input agenthandoff.PeerGrantCreate) (agenthandoff.PeerGrant, error) {
	var out agenthandoff.PeerGrant
	err := c.post(ctx, "/v1/peer/grants", credential, input, &out)
	return out, err
}

func (c *AccountClient) GetPeerGrant(ctx context.Context, credential, id string) (agenthandoff.PeerGrant, error) {
	var out agenthandoff.PeerGrant
	err := c.getJSON(ctx, "/v1/peer/grants/"+url.PathEscape(id), credential, &out)
	return out, err
}

func (c *AccountClient) RevokePeerGrant(ctx context.Context, credential, id string) error {
	return c.deletePeer(ctx, "/v1/peer/grants/"+url.PathEscape(id), credential)
}

func (c *AccountClient) AuthorizePeer(ctx context.Context, credential string, request agenthandoff.Request, sourcePublicKey string) (agenthandoff.PeerAuthorization, error) {
	var out agenthandoff.PeerAuthorization
	err := c.post(ctx, "/v1/peer/authorize", credential, map[string]any{
		"request": request, "source_public_key": sourcePublicKey,
	}, &out)
	return out, err
}

func (c *AccountClient) AuthorizePeerTaskStart(ctx context.Context, credential string,
	start agenthandoff.TaskStart, sourcePublicKey string) (agenthandoff.PeerTaskStartAuthorization, error) {
	var out agenthandoff.PeerTaskStartAuthorization
	err := c.post(ctx, "/v1/peer/task-start/authorize", credential, map[string]any{
		"start": start, "source_public_key": sourcePublicKey,
	}, &out)
	return out, err
}

func (c *AccountClient) deletePeer(ctx context.Context, path, credential string) error {
	ctx, cancel := context.WithTimeout(ctx, OpeningTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s answered %d: %s", path, resp.StatusCode, truncate(string(data), 200))
	}
	var answer struct {
		Revoked bool `json:"revoked"`
	}
	if json.Unmarshal(data, &answer) != nil || !answer.Revoked {
		return fmt.Errorf("%s answered without a revocation receipt", path)
	}
	return nil
}
