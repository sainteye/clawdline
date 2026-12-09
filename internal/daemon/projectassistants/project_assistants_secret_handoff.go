package projectassistants

import (
	"context"
	"net/http"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (h *projectAssistantHTTP) secretHandoff(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	if _, e := paHTTPQuery(r); e != nil {
		return nil, e
	}
	request, e := paDecodeHTTP[contract.ProjectAssistantSecretHandoffSubmission](w, r)
	if e != nil {
		return nil, e
	}
	secretValue := []byte(request.Value)
	defer func() {
		for i := range secretValue {
			secretValue[i] = 0
		}
	}()
	c, e := h.command(r, route, request.Command, pa.SecretHandoffOperation)
	if e != nil {
		return nil, e
	}
	fence, e := paHTTPFence(c, request.Fence)
	if e != nil {
		return nil, e
	}
	if h.options.SecretHandoff == nil {
		return nil, paHTTPFailure(pa.Unsupported, "secret_handoff")
	}
	action := pa.SecretHandoffAction{
		Command: c,
		Fence:   fence,
		OfferID: request.OfferID,
		Action:  string(request.Action),
	}
	return paHTTPReceipt(h.options.SecretHandoff.Submit(r.Context(), action, secretValue))
}

// BindSecretHandoffs attaches the daemon's shared in-memory Secret Handoff
// store without adding an embedded field to Runtime.
func (s *Service) BindSecretHandoffs(m app.SecretHandoffMemory) {
	p := &s.projectAssistants
	p.mu.Lock()
	p.secretHandoffs = m
	p.mu.Unlock()
}

// ResolveBotSecretHandoff validates a claiming Bot's live main-chat turn for
// ClaimSecretHandoff without exposing secret values through HTTP responses.
func (s *hostRuntime) ResolveBotSecretHandoff(ctx context.Context, handoffID, nativeSessionID string) (string, func(context.Context) error, int, string, string) {
	p := &s.projectAssistants
	p.mu.Lock()
	host := p.host
	p.mu.Unlock()
	if host == nil {
		return "", nil, http.StatusNotFound, "secret_handoff_unavailable", "This Secret Handoff is not available to this Session."
	}
	caller, ok := host.AgentCaller(nativeSessionID)
	if !ok {
		return "", nil, http.StatusNotFound, "secret_handoff_unavailable", "This Secret Handoff is not available to this Session."
	}
	return caller.ResolveSecretHandoff(ctx, handoffID)
}
