package sessions

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *sessionCore) nativeTerminalScreen(w http.ResponseWriter, r *http.Request, id string) {
	if !s.admitPinnedTarget(w, r, id) {
		return
	}
	frame, err := s.actionsWithPictures(app.Pictures{}).NativeTerminal(r.Context(), id, nil)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	if !s.admitPinnedTarget(w, r, id) {
		return
	}
	httptransport.WriteJSON(w, frame)
}

func (s *sessionCore) nativeTerminalInput(ctx context.Context, w http.ResponseWriter, id string, raw []byte) {
	var input app.NativeTerminalInput
	if json.Unmarshal(raw, &input) != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "bad_request")
		return
	}
	if _, err := s.actionsWithPictures(app.Pictures{}).NativeTerminal(ctx, id, &input); err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	httptransport.WriteJSON(w, contract.ActionResult{OK: true, ID: id, Action: "keyed"})
}
