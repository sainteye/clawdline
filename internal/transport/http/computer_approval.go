package http

import (
	"encoding/base64"
	"net/http"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// computerApprovalRoute is POST /v1/computer/approval: the person answers
// the pending pre-run approval request.
func (s *Server) computerApprovalRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string                    `json:"id"`
		Decision computer.ApprovalDecision `json:"decision"`
	}
	if !readComputerBody(w, r, 1024, &in) {
		return
	}
	if _, ok := s.requireComputerPerson(w, r, computerOperate); !ok {
		return
	}
	until, err := s.computer().DecideApproval(in.ID, in.Decision)
	if err != nil {
		writeComputerError(w, err)
		return
	}
	out := map[string]any{"ok": true, "decision": in.Decision}
	if until != nil {
		out["approved_until"] = until
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

// computerPreviewRoute is GET /v1/computer/preview: the newest picture an
// agent call captured, read from memory without touching the driver.
func (s *Server) computerPreviewRoute(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	if _, ok := s.requireComputerPerson(w, r, computerRead); !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	v, ok := s.computer().LastView()
	if !ok {
		writeJSON(w, map[string]any{"ok": true, "available": false})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "available": true, "seq": v.Seq, "captured_at": v.CapturedAt,
		"width": v.Width, "height": v.Height, "op": v.Op, "app": v.App, "actor_name": v.ActorName,
		"media_type": v.MediaType, "image_base64": base64.StdEncoding.EncodeToString(v.Image)})
}
