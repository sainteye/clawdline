package computer

import (
	"encoding/base64"
	"net/http"

	"github.com/sainteye/clawdline/internal/domain/computer"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// approvalRoute is POST /v1/computer/approval: the person answers
// the pending pre-run approval request.
func (s *Service) approvalRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string                    `json:"id"`
		Decision computer.ApprovalDecision `json:"decision"`
	}
	if !readBody(w, r, 1024, &in) {
		return
	}
	if _, ok := s.requirePerson(w, r, grantOperate); !ok {
		return
	}
	until, err := s.Bridge().DecideApproval(in.ID, in.Decision)
	if err != nil {
		writeError(w, err)
		return
	}
	out := map[string]any{"ok": true, "decision": in.Decision}
	if until != nil {
		out["approved_until"] = until
	}
	w.Header().Set("Cache-Control", "no-store")
	httptransport.WriteJSON(w, out)
}

// previewRoute is GET /v1/computer/preview: the newest picture an
// agent call captured, read from memory without touching the driver.
func (s *Service) previewRoute(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	if _, ok := s.requirePerson(w, r, grantRead); !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	v, ok := s.Bridge().LastView()
	if !ok {
		httptransport.WriteJSON(w, map[string]any{"ok": true, "available": false})
		return
	}
	httptransport.WriteJSON(w, map[string]any{
		"ok": true, "available": true, "seq": v.Seq, "captured_at": v.CapturedAt,
		"width": v.Width, "height": v.Height, "op": v.Op, "app": v.App, "actor_name": v.ActorName,
		"media_type": v.MediaType, "image_base64": base64.StdEncoding.EncodeToString(v.Image),
	})
}
