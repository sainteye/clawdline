package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// routeSessionSend wraps POST /v1/sessions/{id}/send from entry (including body
// read and idempotency receipt handling) and records privacy-free stage
// durations on slow-request logs and daemon logs (>= SlowThresholdMS).
func (s *sessionCore) routeSessionSend(pictures app.Pictures, requestContext, ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	reqStart := time.Now()
	var wt httptransport.SessionWriteTiming
	var timing app.SendTiming
	var cgDur, finishDur, postDur time.Duration
	defer func() {
		bk := timing.Backend
		if bk == "" {
			bk = "unknown"
		}
		summary := fmt.Sprintf("body=%dms receipt=%dms cg=%dms finish=%dms find=%dms host=%dms turn=%dms img=%dms write=%dms post=%dms bk=%s imgs=%d",
			wt.Body().Milliseconds(), wt.Receipt().Milliseconds(), cgDur.Milliseconds(), finishDur.Milliseconds(),
			timing.Find.Milliseconds(), timing.Host.Milliseconds(), timing.TurnWait.Milliseconds(),
			timing.Images.Milliseconds(), timing.Write.Milliseconds(), postDur.Milliseconds(), bk, timing.ImageCount)
		daemonports.NoteSlowDetail(r, summary)
		if elapsed := time.Since(reqStart); elapsed >= time.Duration(apiperformance.SlowThresholdMS)*time.Millisecond {
			log.Printf("slow-stages: route=%q total_ms=%d %s", "POST /v1/sessions/:id/send", elapsed.Milliseconds(), summary)
		}
	}()

	// Pictures travel inside this body, so it may be large; past the Swift
	// server's limit it is refused with that server's words.
	daemonports.SessionActionWriteTimed(s.runtime.Store, w, r, httptransport.SendBodyLimit, func(size string, limit int64) string {
		return fmt.Sprintf("That was %s bytes and the limit is %d. Send fewer or smaller pictures.", size, limit)
	}, &wt, func(w http.ResponseWriter, raw []byte) {
		s.handleSessionSend(pictures, requestContext, ctx, w, r, id, raw, &wt, &timing, &cgDur, &finishDur, &postDur)
	})
}

func (s *sessionCore) handleSessionSend(pictures app.Pictures, requestContext, ctx context.Context, w http.ResponseWriter, r *http.Request, id string, raw []byte, wt *httptransport.SessionWriteTiming, timing *app.SendTiming, cgDur, finishDur, postDur *time.Duration) {
	decodeStart := time.Now()
	var body contract.SendRequest
	err := json.Unmarshal(raw, &body)
	wt.AddBody(time.Since(decodeStart))
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body is not a send")
		return
	}
	if body.Text == "" && len(body.Images) == 0 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "empty_text", "there is nothing to type")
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
	suffix, finish, err := s.prepareSend(ctx, id, body.Conversation, body.Text)
	*cgDur += time.Since(cgStart)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	typed := body.Text
	if suffix != "" {
		if typed != "" {
			typed += "\n\n"
		}
		typed += suffix
	}
	sent, err := s.actionsWithPictures(pictures).SendWithPictures(app.WithSendTiming(app.WithRemoteControlUserSubmission(ctx), timing), id, typed, body.Images)
	finishStart := time.Now()
	finish(err)
	*finishDur += time.Since(finishStart)
	if err != nil {
		daemonports.WriteGuidanceSendRefusal(w, err, suffix)
		return
	}
	postStart := time.Now()
	s.onPersonMessage(ctx, r, sent, body.Text)
	*postDur += time.Since(postStart)
	action := "typed"
	if sent.Backend == session.BackendClaudeRemote {
		action = "accepted"
	}
	httptransport.WriteJSON(w, contract.ActionResult{OK: true, ID: id, Action: action, CodegraphSuffix: suffix})
}

func (s *sessionCore) prepareSend(ctx context.Context, id, conversation, text string) (string, func(error), error) {
	if prepare := s.runtime.Core.PrepareSend; prepare != nil {
		return prepare(ctx, id, conversation, text)
	}
	return "", func(error) {}, nil
}

func (s *sessionCore) onPersonMessage(ctx context.Context, r *http.Request, sent session.Session, text string) {
	if note := s.runtime.Core.PersonWrote; note != nil {
		note(ctx, r, sent, text)
	}
}
