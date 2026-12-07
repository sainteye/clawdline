package projectassistants

import (
	"encoding/json"
	"net/http"

	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (h *projectAssistantHTTP) connectorCredential(w http.ResponseWriter, r *http.Request, route paHTTPRoute) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	if _, err := paHTTPQuery(r); err != nil {
		return nil, err
	}
	var q contract.ProjectAssistantConnectorCredentialAction
	var value []byte
	var err error
	secret := route.action == "connector-secret"
	if secret {
		var request contract.ProjectAssistantConnectorSecretSubmission
		request, err = paDecodeHTTP[contract.ProjectAssistantConnectorSecretSubmission](w, r)
		q = contract.ProjectAssistantConnectorCredentialAction{Command: request.Command, Fence: request.Fence, ExpectedVersion: request.ExpectedVersion, Ref: request.Ref, Action: request.Action, Target: request.Target}
		value = []byte(request.Value)
		defer func() {
			for i := range value {
				value[i] = 0
			}
		}()
	} else {
		q, err = paDecodeHTTP[contract.ProjectAssistantConnectorCredentialAction](w, r)
	}
	if err != nil {
		return nil, err
	}
	command, err := h.command(r, route, q.Command, pa.ConnectorCredentialOperation)
	if err != nil {
		return nil, err
	}
	out, check, err := h.options.Service.ConnectorCredential(r.Context(), pa.ConnectorCredentialAction{Command: command, Fence: paDomainFence(q.Fence), ExpectedVersion: q.ExpectedVersion, Ref: pa.ExtensionRef{ID: q.Ref.ID, Fingerprint: q.Ref.Fingerprint}, Action: q.Action, Target: q.Target}, value, secret)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(struct {
		Contract   string                 `json:"contract_version"`
		Credential pa.ConnectorCredential `json:"credential"`
	}{pa.ContractVersion, out})
	if err != nil {
		return nil, err
	}
	return paEncodedMemorySettings{body, check}, nil
}
