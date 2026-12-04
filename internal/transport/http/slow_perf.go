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

// routeSessionSend wraps POST /v1/sessions/{id}/send from entry (including body
// read and idempotency receipt handling) and records privacy-free stage
// durations on slow-request logs and daemon logs (>= SlowThresholdMS).
func (s *Server) routeSessionSend(requestContext, ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	reqStart := time.Now()
	var timing app.SendTiming
	var bodyMS, cgMS, postMS int64
	defer func() {
		bk := timing.Backend
		if bk == "" {
			bk = "unknown"
		}
		summary := fmt.Sprintf("body=%dms cg=%dms find=%dms host=%dms turn=%dms img=%dms write=%dms post=%dms bk=%s imgs=%d",
			bodyMS, cgMS, timing.FindMS, timing.HostMS, timing.TurnWaitMS, timing.ImagesMS, timing.WriteMS, postMS, bk, timing.Images)
		noteSlowDetail(r, summary)
		if elapsed := time.Since(reqStart); elapsed >= time.Duration(apiperformance.SlowThresholdMS)*time.Millisecond {
			log.Printf("slow-stages: route=%q total_ms=%d %s", "POST /v1/sessions/:id/send", elapsed.Milliseconds(), summary)
		}
	}()

	// Pictures travel inside this body, so it may be large; past the Swift
	// server's limit it is refused with that server's words.
	s.sessionWrite(w, r, sendBodyLimit, func(size string, limit int64) string {
		return fmt.Sprintf("That was %s bytes and the limit is %d. Send fewer or smaller pictures.", size, limit)
	}, func(w http.ResponseWriter, raw []byte) {
		bodyMS = time.Since(reqStart).Milliseconds()
		s.handleSessionSend(requestContext, ctx, w, r, id, raw, &timing, &cgMS, &postMS)
	})
}

func (s *Server) handleSessionSend(requestContext, ctx context.Context, w http.ResponseWriter, r *http.Request, id string, raw []byte, timing *app.SendTiming, cgMS, postMS *int64) {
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
	cgStart := time.Now()
	suffix, finish, err := s.prepareCodegraphSend(ctx, id, body.Conversation, body.Text)
	*cgMS += time.Since(cgStart).Milliseconds()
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
	sent, err := s.actions().SendWithPictures(app.WithSendTiming(app.WithRemoteControlUserSubmission(ctx), timing), id, typed, body.Images)
	finishStart := time.Now()
	finish(err)
	*cgMS += time.Since(finishStart).Milliseconds()
	if err != nil {
		writeGuidanceSendRefusal(w, err, suffix)
		return
	}
	postStart := time.Now()
	s.personWrote(ctx, r, sent, body.Text)
	*postMS = time.Since(postStart).Milliseconds()
	action := "typed"
	if sent.Backend == session.BackendClaudeRemote {
		action = "accepted"
	}
	writeJSON(w, contract.ActionResult{OK: true, ID: id, Action: action, CodegraphSuffix: suffix})
}
