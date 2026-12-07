package sessionfeatures

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *Service) titleRoute(ctx context.Context, w http.ResponseWriter, r *http.Request, id, verb string) {
	switch verb {
	case "title":
		daemonports.SessionActionWrite(s.runtime.Store, w, r, httptransport.CapacityLimit(capacity.SessionTitleRequestBytes), func(size string, limit int64) string {
			return fmt.Sprintf("That title request was %s bytes and the limit is %d.", size, limit)
		}, func(w http.ResponseWriter, raw []byte) {
			var body contract.SessionTitleRequest
			if err := json.Unmarshal(raw, &body); err != nil {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "title must be a string")
				return
			}
			title := NormalizedSessionTitle(body.Title)
			if !SessionTitleWithinLimit(title) {
				httptransport.WriteRawRefusal(w, http.StatusBadRequest, "bad_request",
					fmt.Sprintf("title must be at most %d characters", httptransport.CapacityLimit(capacity.SessionTitleCharacters)))
				return
			}
			item, err := s.runtime.Find(ctx, id)
			if err != nil {
				daemonports.WriteActionRefusal(w, err)
				return
			}
			title, err = s.SaveSessionTitle(item, body.Title, time.Now())
			if err != nil {
				httptransport.WriteRefusal(w, http.StatusInternalServerError, "title_not_saved", "the session title could not be saved")
				return
			}
			httptransport.WriteJSON(w, contract.SessionTitleReply{
				OK: true, Title: title, DisplayTitle: s.SessionDisplayLabel(ctx, item),
				LocalApplied: true, Downstream: "local_only",
				DownstreamSynced: false,
			})
		})
	case "smart-title":
		if strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request",
				"smart naming needs an Idempotency-Key so one confirmation can spend at most one model turn")
			return
		}
		daemonports.SessionActionWrite(s.runtime.Store, w, r, daemonports.SessionCloseBodyBytes, func(size string, limit int64) string {
			return fmt.Sprintf("That smart-title request was %s bytes and the limit is %d.", size, limit)
		}, func(w http.ResponseWriter, raw []byte) {
			var body map[string]any
			if len(raw) > 0 && (json.Unmarshal(raw, &body) != nil || len(body) != 0) {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "smart naming takes no options")
				return
			}
			s.SmartSessionTitle(w, r, id, ctx)
		})
	}
}

// machineTitleRoute shares the naming turn with the device route while keeping
// the orchestrator's token and receipt requirements.
func (s *Service) machineTitleRoute(w http.ResponseWriter, r *http.Request, id string) {
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "Smart naming a Session needs the orchestrator token.")
		return
	}
	if strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request",
			"smart naming needs an Idempotency-Key so one confirmation can spend at most one model turn")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	s.SmartSessionTitle(w, r, id, ctx)
}
