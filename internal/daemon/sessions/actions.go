package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// sessionAction routes /v1/sessions/{id}/{verb}.
func (s *Service) sessionAction(w http.ResponseWriter, r *http.Request) {
	id, verb, ok := httptransport.SessionVerb(r)
	if !ok {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed",
			"a session action is a POST; a GET would make it something a link could do by accident")
		return
	}
	// Typing into a session runs code on this machine. Every paired device is
	// issued Send; keep this gate as defense against forged or legacy verdicts.
	if !httptransport.MaySend(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "This device may read, and not send.")
		return
	}

	requestContext := r.Context()
	// Network requests always carry the gate. In-process callers may supply a
	// trusted verdict directly and keep their existing application contract.
	if httptransport.AccessOf(r).HasGate() && !cloud.ViaCloud(r.Context()) {
		requestContext = app.WithOperationCheck(r.Context(), func() error {
			a := httptransport.AccessOf(r)
			if !a.HasGate() {
				return app.Refusal{Code: "forbidden", Detail: "This device may read, and not send."}
			}
			d, ok := a.HoldsDevice(a.Verdict().Device)
			if !ok || !d.Caps.Has(auth.Send) {
				return app.Refusal{Code: "forbidden", Detail: "This device may read, and not send."}
			}
			return nil
		})
	}
	ctx, cancel := context.WithTimeout(requestContext, 15*time.Second)
	defer cancel()

	switch verb {
	case "codegraph-guidance":
		s.writeAction(w, r, httptransport.SessionKeyBodyBytes, func(string, int64) string { return "bad_request" }, func(w http.ResponseWriter, raw []byte) { s.runtime.Core.ConfigureCodegraphGuidance(ctx, w, r, id, raw) })
	case "native-terminal":
		s.writeAction(w, r, httptransport.SessionKeyBodyBytes, func(string, int64) string { return "bad_request" }, func(w http.ResponseWriter, raw []byte) { s.nativeTerminalInput(ctx, w, id, raw) })
	case "send":
		s.routeSessionSend(s.ActionPictures(), requestContext, ctx, w, r, id)
	case "interrupt":
		s.writeAction(w, r, httptransport.SessionKeyBodyBytes, func(string, int64) string {
			return "that body could not be read"
		}, func(w http.ResponseWriter, raw []byte) {
			var body map[string]any
			if len(raw) > 0 && (json.Unmarshal(raw, &body) != nil || len(body) != 0) {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body could not be read")
				return
			}
			if _, err := s.Actions().Interrupt(app.WithRemoteControlUserSubmission(ctx), id); err != nil {
				httptransport.WriteActionRefusal(w, err)
				return
			}
			httptransport.WriteJSON(w, contract.ActionResult{OK: true, ID: id, Action: "interrupted"})
		})
	case "key":
		s.keyWrite(app.WithRemoteControlUserSubmission(ctx), w, r, id)
	case "title":
		s.writeAction(w, r, httptransport.CapacityLimit(capacity.SessionTitleRequestBytes), func(size string, limit int64) string {
			return fmt.Sprintf("That title request was %s bytes and the limit is %d.", size, limit)
		}, func(w http.ResponseWriter, raw []byte) {
			var body contract.SessionTitleRequest
			if err := json.Unmarshal(raw, &body); err != nil {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "title must be a string")
				return
			}
			title := httptransport.NormalizedSessionTitle(body.Title)
			if !httptransport.SessionTitleWithinLimit(title) {
				httptransport.WriteRawRefusal(w, http.StatusBadRequest, "bad_request",
					fmt.Sprintf("title must be at most %d characters", httptransport.CapacityLimit(capacity.SessionTitleCharacters)))
				return
			}
			item, err := s.Actions().Find(ctx, id)
			if err != nil {
				httptransport.WriteActionRefusal(w, err)
				return
			}
			title, err = s.runtime.Core.SaveSessionTitle(item, body.Title, time.Now())
			if err != nil {
				httptransport.WriteRefusal(w, http.StatusInternalServerError, "title_not_saved", "the session title could not be saved")
				return
			}
			httptransport.WriteJSON(w, contract.SessionTitleReply{
				OK: true, Title: title, DisplayTitle: s.runtime.Core.SessionDisplayLabel(ctx, item),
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
		s.writeAction(w, r, httptransport.SessionCloseBodyBytes, func(size string, limit int64) string {
			return fmt.Sprintf("That smart-title request was %s bytes and the limit is %d.", size, limit)
		}, func(w http.ResponseWriter, raw []byte) {
			var body map[string]any
			if len(raw) > 0 && (json.Unmarshal(raw, &body) != nil || len(body) != 0) {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "smart naming takes no options")
				return
			}
			s.runtime.Core.SmartSessionTitle(w, r, id, ctx)
		})
	case "close":
		s.closeSessionAction(requestContext, ctx, w, r, id)
	case "archive":
		s.archiveWrite(w, r, id)
	default:
		httptransport.WriteNoSuchRoute(w, r)
	}
}

func (s *sessionCore) writeAction(w http.ResponseWriter, r *http.Request, limit int64, tooLarge func(string, int64) string, act func(http.ResponseWriter, []byte)) {
	httptransport.SessionActionWrite(s.runtime.Store, w, r, limit, tooLarge, act)
}
func (s *sessionCore) closeActions(r *http.Request) app.Actions {
	if s.runtime.Core.CloseActions != nil {
		return s.runtime.Core.CloseActions(r)
	}
	return s.actionsWithPictures(app.Pictures{})
}

func (s *Service) keyWrite(ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	s.writeAction(w, r, httptransport.SessionKeyBodyBytes, func(string, int64) string {
		return "That is larger than one key. A key is \"1\"…\"9\", \"tab\", \"shift+tab\", \"submit\" or \"enter\"."
	}, func(w http.ResponseWriter, raw []byte) {
		s.Key(ctx, w, id, raw)
	})
}

func (s *Service) archiveWrite(w http.ResponseWriter, r *http.Request, id string) {
	// A close and a record; a retried POST must not close a second time
	// or answer differently, so unlike a close it has to name its key.
	if strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "an archive needs an Idempotency-Key header")
		return
	}
	s.writeAction(w, r, httptransport.SessionCloseBodyBytes, func(size string, limit int64) string {
		return fmt.Sprintf("That was %s bytes and an archive's options are at most %d.", size, limit)
	}, func(w http.ResponseWriter, raw []byte) {
		s.Archive(w, r, id, raw)
	})
}

func (s *sessionCore) closeSessionAction(requestContext, ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	s.writeAction(w, r, httptransport.SessionCloseBodyBytes, func(size string, limit int64) string {
		return fmt.Sprintf("That was %s bytes and a close's options are at most %d.", size, limit)
	}, func(w http.ResponseWriter, raw []byte) {
		var body contract.CloseRequest
		// An absent body is an ordinary close. Only a malformed one is a
		// refusal, because "no options" is a legitimate thing to mean.
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "that body is not a close")
				return
			}
		}
		pin, ok := s.CloseEvidence(w, ctx, id, body.ExpectedCloseabilityVersion, body.Force)
		if !ok {
			return
		}
		// A close walks a ladder now — the assistant's own quit word,
		// the wait for it to leave, then the terminal — and the ordinary
		// fifteen seconds is shorter than the ladder's own worst case, so
		// the route would have cut it off part way through.
		ctx, more := context.WithTimeout(requestContext, httptransport.CloseBudget)
		defer more()
		closed, err := s.closeActions(r).ClosePinned(app.WithRemoteControlUserSubmission(ctx), id, body.Force, pin.PID, pin.Started)
		if err != nil {
			httptransport.WriteActionRefusal(w, err)
			return
		}
		if err := s.recordRootClosure(ctx, pin.RootAssignment, closed, "close", body.Force); err != nil {
			httptransport.WriteRootCloseReceiptRefusal(w)
			return
		}
		httptransport.WriteJSON(w, contract.ActionResult{OK: true, ID: id, Action: "closed", Forced: body.Force})
	})
}
