package http

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// handleSessionSend handles POST /v1/sessions/{id}/send and records privacy-free
// stage durations on slow-request logs and daemon logs (>= SlowThresholdMS).
func (s *Server) handleSessionSend(requestContext, ctx context.Context, w http.ResponseWriter, r *http.Request, id string, raw []byte) {
	var body contract.SendRequest
	if err := json.Unmarshal(raw, &body); err != nil {
		writeRefusal(w, http.StatusBadRequest, "bad_request", "that body is not a send")
		return
	}
	if body.Text == "" && len(body.Images) == 0 {
		writeRefusal(w, http.StatusBadRequest, "empty_text", "there is nothing to type")
		return
	}
	// The terminal half of a send with pictures can take a few seconds per
	// picture; the read of the machine before it keeps the ordinary bound.
	if len(body.Images) > 0 {
		var more context.CancelFunc
		ctx, more = context.WithTimeout(requestContext, 45*time.Second)
		defer more()
	}
	sendStart := time.Now()
	var timing app.SendTiming
	var cgMS, postMS int64
	defer func() {
		bk := timing.Backend
		if bk == "" {
			bk = "unknown"
		}
		summary := fmt.Sprintf("cg=%dms find=%dms host=%dms turn=%dms img=%dms write=%dms post=%dms bk=%s imgs=%d",
			cgMS, timing.FindMS, timing.HostMS, timing.TurnWaitMS, timing.ImagesMS, timing.WriteMS, postMS, bk, timing.Images)
		noteSlowDetail(r, summary)
		if elapsed := time.Since(sendStart); elapsed >= time.Duration(apiperformance.SlowThresholdMS)*time.Millisecond {
			log.Printf("slow-stages: route=%q total_ms=%d %s", "POST /v1/sessions/:id/send", elapsed.Milliseconds(), summary)
		}
	}()
	cgStart := time.Now()
	suffix, finish, err := s.prepareCodegraphSend(ctx, id, body.Conversation, body.Text)
	cgMS = time.Since(cgStart).Milliseconds()
	if err != nil {
		writeActionRefusal(w, err)
		return
	}
	typed := body.Text
	if suffix != "" {
		if typed != "" {
			typed += "\n\n"
		}
		typed += suffix
	}
	sent, err := s.actions().SendWithPictures(app.WithSendTiming(app.WithRemoteControlUserSubmission(ctx), &timing), id, typed, body.Images)
	finish(err)
	if err != nil {
		writeGuidanceSendRefusal(w, err, suffix)
		return
	}
	postStart := time.Now()
	s.personWrote(ctx, r, sent, body.Text)
	postMS = time.Since(postStart).Milliseconds()
	action := "typed"
	if sent.Backend == session.BackendClaudeRemote {
		action = "accepted"
	}
	writeJSON(w, contract.ActionResult{OK: true, ID: id, Action: action, CodegraphSuffix: suffix})
}
