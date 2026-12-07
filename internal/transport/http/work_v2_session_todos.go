package http

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	"net/http"
	"strings"
	"time"
)

type directTodoV2Wire struct {
	ID          string `json:"id"`
	Text        string `json:"text"`
	CreatedAt   int64  `json:"created_at"`
	SentAt      *int64 `json:"sent_at"`
	ReadAt      *int64 `json:"read_at"`
	CompletedAt *int64 `json:"completed_at"`
	CompletedBy string `json:"completed_by,omitempty"`
	// CreatedBy is who wrote the row: the person's actor, or the Session's own
	// conversation id when the Session added it on the person's request.
	CreatedBy string `json:"created_by"`
	// TakenAt is when the Session took this row at its own turn boundary,
	// under the session_todo_auto_take setting; absent when it never did.
	TakenAt *int64            `json:"taken_at,omitempty"`
	Version int64             `json:"version"`
	Images  []workV2ImageWire `json:"images,omitempty"`
}

func directTodoWire(td work.DirectTodoV2, images []work.DirectTodoImageV2) directTodoV2Wire {
	out := directTodoV2Wire{ID: td.ID, Text: td.Text, CreatedAt: td.CreatedAt.Unix(), SentAt: optionalUnix(td.SentAt),
		ReadAt: optionalUnix(td.ReadAt), CompletedAt: optionalUnix(td.CompletedAt), CompletedBy: td.CompletedBy,
		CreatedBy: td.CreatedBy, TakenAt: optionalUnix(td.TakenAt), Version: td.Version}
	for _, image := range images {
		out.Images = append(out.Images, workV2ImageWire{ID: image.ID, Title: image.Title, MediaType: image.MediaType,
			ByteCount: image.ByteCount, Width: image.Width, Height: image.Height, Position: image.Position,
			CreatedBy: image.CreatedBy, CreatedAt: image.CreatedAt.Unix()})
	}
	return out
}

func directTodoAnswer(td work.DirectTodoV2, images []work.DirectTodoImageV2) []byte {
	b, _ := json.Marshal(map[string]any{"ok": true, "todo": directTodoWire(td, images)})
	return b
}

const sessionTodoConversationPrefix = "conversation:"

func (s *Server) workV2SessionTodos(w http.ResponseWriter, r *http.Request, parts []string) {
	actor, ok := requirePersonWorkV2(w, r)
	if !ok {
		return
	}
	targetID := decodeSegment(parts[0])
	terminalID, conversation := targetID, ""
	var err error
	// The list row already carries the Session's durable conversation id. A
	// read of work keyed by that id must not depend on a fresh terminal scan:
	// Cloud may still be drawing an honestly retained, unverified row while an
	// iTerm or tmux inventory read is temporarily incomplete. Mutations keep
	// resolving the terminal below because Send and ownership-changing actions
	// need the live target they act on.
	if len(parts) == 1 && r.Method == http.MethodGet && strings.HasPrefix(targetID, sessionTodoConversationPrefix) {
		conversation = strings.TrimPrefix(targetID, sessionTodoConversationPrefix)
		if !workID(conversation) {
			writeRefusal(w, http.StatusBadRequest, "conversation_id_malformed", "The Session conversation id must be one lowercase UUID.")
			return
		}
	} else {
		conversation, err = s.sessionTodoConversation(r.Context(), terminalID, len(parts) == 1 && r.Method == http.MethodGet)
		if err != nil {
			s.writeWorkV2Error(w, err)
			return
		}
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		s.workV2SessionTodosGet(w, r, targetID, conversation)
	case len(parts) == 1 && r.Method == http.MethodPost:
		s.workV2SessionTodosCreate(w, r, actor, conversation)
	case len(parts) == 3 && parts[2] == "images":
		s.workV2SessionTodoAddImage(w, r, actor, conversation, parts[1])
	case len(parts) == 3 && parts[2] == "edit" && r.Method == http.MethodPost:
		s.workV2SessionTodoEdit(w, r, actor, conversation, parts[1])
	case len(parts) == 3 && r.Method == http.MethodPost:
		s.workV2SessionTodoAction(w, r, actor, terminalID, conversation, parts[1], parts[2])
	default:
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET, POST, or a to-do action.")
	}
}

func (s *Server) workV2SessionTodosGet(w http.ResponseWriter, r *http.Request, targetID, conversation string) {
	if strings.HasPrefix(targetID, sessionTodoConversationPrefix) {
		if err := s.bindFirstSessionTodos(r.Context(), conversation); err != nil {
			s.writeWorkV2Error(w, err)
			return
		}
	}
	s.workV2SessionTodosRead(w, r, conversation, func() {
		rows, truncated, err := s.workV2().DirectTodos(r.Context(), conversation, true, false)
		if err != nil {
			s.writeWorkV2Error(w, err)
			return
		}
		items, itemTruncated, err := s.workV2().List(r.Context(), "", conversation, "open", "")
		if err != nil {
			s.writeWorkV2Error(w, err)
			return
		}
		if err := s.store.ObserveWorkGateFeedback(r.Context(), conversation, time.Now().UTC().Truncate(time.Second)); err != nil {
			s.writeWorkV2Error(w, err)
			return
		}
		recent, recentTruncated, err := s.workV2().RecentlyCompleted(r.Context(), conversation)
		if err != nil {
			s.writeWorkV2Error(w, err)
			return
		}
		todos := make([]directTodoV2Wire, 0, len(rows))
		for _, td := range rows {
			images, imageErr := s.workV2().DirectTodoImages(r.Context(), td.ID)
			if imageErr != nil {
				s.writeWorkV2Error(w, imageErr)
				return
			}
			todos = append(todos, directTodoWire(td, images))
		}
		itemOf := func(v app.WorkV2View) workV2ItemWire { return s.workV2ItemOf(nil, v) }
		if len(items)+len(recent) > 0 {
			itemOf = s.workV2ItemProjector(r.Context())
		}
		assigned := make([]workV2ItemWire, 0, len(items))
		assignedIDs := make(map[string]bool, len(items))
		for _, item := range items {
			assigned = append(assigned, itemOf(item))
			assignedIDs[item.Item.ID] = true
		}
		decisions, decisionsError := readSessionTodoDecisions(r.Context(), assignedIDs, conversation, s.store.Decisions)
		completed := make([]workV2ItemWire, 0, len(recent))
		for _, item := range recent {
			completed = append(completed, itemOf(item))
		}
		writeJSON(w, map[string]any{
			"ok": true, "assigned_items": assigned, "recent_items": completed,
			"open_decisions": decisions, "decisions_error": decisionsError,
			"direct_todos": todos, "truncated": truncated || itemTruncated || recentTruncated,
		})
	})
}

func (s *Server) workV2SessionTodosCreate(w http.ResponseWriter, r *http.Request, actor, conversation string) {
	var body struct {
		Text string `json:"text"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	var answer []byte
	_, err := s.workV2().CreateDirectTodo(r.Context(), app.NewDirectTodoV2{SessionID: conversation, Text: body.Text, Actor: actor},
		func(td work.DirectTodoV2) (store.ReceiptKey, store.ReceiptAnswer, bool) {
			answer = directTodoAnswer(td, nil)
			return k, store.ReceiptAnswer{Status: http.StatusCreated, Body: answer}, true
		})
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}

func (s *Server) workV2SessionTodoAddImage(w http.ResponseWriter, r *http.Request, actor, conversation, todoID string) {
	if r.Method != http.MethodPost {
		writeRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "A Session to-do reference image is added with POST.")
		return
	}
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		Title           string `json:"title"`
		DataURL         string `json:"data_url"`
		Position        int64  `json:"position"`
	}
	raw, ok := readWorkV2BodyAtMost(w, r, &body, workV2ImageBodyLimit, "A reference-image request is at most 18 MiB.")
	if !ok {
		return
	}
	bytes, ok := artifacts.DecodeDataURL(body.DataURL)
	if !ok {
		writeRefusal(w, http.StatusUnsupportedMediaType, "unsupported_image", "Choose a supported raster image.")
		return
	}
	policy := artifacts.ProductionPolicy
	policy.MaxEncodedBytes = workV2ImageByteLimit
	normalized, normalizeErr := artifacts.Normalize(r.Context(), bytes, policy)
	if normalizeErr != nil {
		var refusal artifacts.Refusal
		if errors.As(normalizeErr, &refusal) {
			writeRefusal(w, refusal.Status, refusal.Code, refusal.Message)
		} else {
			writeRefusal(w, http.StatusUnsupportedMediaType, "unsupported_image", "Choose a supported raster image.")
		}
		return
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	var answer []byte
	_, _, err := s.workV2().AddDirectTodoImage(r.Context(), todoID, app.AddDirectTodoImageV2{
		ExpectedVersion: body.ExpectedVersion, SessionID: conversation, Title: body.Title,
		Data: normalized.Data, MediaType: normalized.MediaType, Width: normalized.Width, Height: normalized.Height,
		Position: body.Position, Actor: actor,
	}, func(td work.DirectTodoV2, image work.DirectTodoImageV2) (store.ReceiptKey, store.ReceiptAnswer, bool) {
		answer = directTodoAnswer(td, []work.DirectTodoImageV2{image})
		return k, store.ReceiptAnswer{Status: http.StatusCreated, Body: answer}, true
	})
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}

func (s *Server) workV2SessionTodoEdit(w http.ResponseWriter, r *http.Request, actor, conversation, todoID string) {
	var body struct {
		Text            string `json:"text"`
		ExpectedVersion int64  `json:"expected_version"`
	}
	raw, ok := readWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	var answer []byte
	_, err := s.workV2().EditDirectTodo(r.Context(), todoID, conversation, actor, body.Text, body.ExpectedVersion,
		func(td work.DirectTodoV2) (store.ReceiptKey, store.ReceiptAnswer, bool) {
			answer = directTodoAnswer(td, nil)
			return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
		})
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *Server) workV2SessionTodoAction(w http.ResponseWriter, r *http.Request, actor, terminalID, conversation, id, action string) {
	var empty struct{}
	raw, ok := readWorkV2Body(w, r, &empty)
	if !ok {
		return
	}
	k, ok := s.beginWorkV2Write(w, r, actor, raw)
	if !ok {
		return
	}
	var answer []byte
	var err error
	switch action {
	case "send":
		answer, err = s.workV2SessionTodoSend(r, terminalID, conversation, id, k)
	case "complete":
		_, err = s.workV2().CompleteDirectTodo(r.Context(), id, conversation, actor, true,
			func(td work.DirectTodoV2) (store.ReceiptKey, store.ReceiptAnswer, bool) {
				answer = directTodoAnswer(td, nil)
				return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
			})
	case "reopen":
		_, err = s.workV2().ReopenDirectTodo(r.Context(), id, conversation,
			func(td work.DirectTodoV2) (store.ReceiptKey, store.ReceiptAnswer, bool) {
				answer = directTodoAnswer(td, nil)
				return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
			})
	case "delete":
		answer, _ = json.Marshal(map[string]any{"ok": true, "deleted": id})
		err = s.workV2().DeleteDirectTodo(r.Context(), id, conversation, func() (store.ReceiptKey, store.ReceiptAnswer, bool) {
			return k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer}, true
		})
	default:
		err = &app.WorkError{Status: http.StatusNotFound, Code: "action_not_found", Message: "No such to-do action."}
	}
	if err != nil {
		_ = s.store.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		s.writeWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *Server) workV2SessionTodoSend(r *http.Request, terminalID, conversation, id string, k store.ReceiptKey) ([]byte, error) {
	rows, _, err := s.workV2().DirectTodos(r.Context(), conversation, true, false)
	if err != nil {
		return nil, err
	}
	var found *work.DirectTodoV2
	for n := range rows {
		if rows[n].ID == id {
			found = &rows[n]
			break
		}
	}
	if found == nil {
		return nil, &app.WorkError{Status: http.StatusNotFound, Code: "todo_not_found", Message: "No such direct to-do belongs to this Session."}
	}
	if err = app.CheckDirectTodoSend(*found, conversation, time.Now()); err != nil {
		return nil, err
	}
	pictures, pictureErr := s.store.DirectTodoV2ImagePayloads(r.Context(), found.ID)
	if refusal, named := referenceImageFileRefusal(pictureErr); named {
		return nil, refusal
	}
	if pictureErr != nil {
		return nil, &app.WorkError{Status: http.StatusServiceUnavailable, Code: "store_unavailable", Message: pictureErr.Error()}
	}
	dataURLs := make([]string, 0, len(pictures))
	for _, picture := range pictures {
		dataURLs = append(dataURLs, "data:"+picture.Image.MediaType+";base64,"+base64.StdEncoding.EncodeToString(picture.Data))
	}
	first, prepareErr := s.workV2().PrepareFirstTodoSend(r.Context(), id, conversation, found.Version)
	if prepareErr != nil {
		return nil, prepareErr
	}
	actions := s.actions()
	if first {
		actions.PendingTodoOwner = conversation
	}
	sent, sendErr := actions.SendWithPictures(r.Context(), terminalID, app.DirectTodoSendText(found.ID, found.Text), dataURLs)
	if sendErr != nil {
		var unsent terminal.Unsent
		if first && errors.As(sendErr, &unsent) {
			if _, finishErr := s.workV2().FinishFirstTodoSend(context.WithoutCancel(r.Context()), id, time.Now(), true); finishErr != nil {
				return nil, finishErr
			}
		}
		return nil, &app.WorkError{Status: http.StatusBadGateway, Code: "send_failed", Message: sendErr.Error()}
	}
	s.issueRun(r.Context(), r, sent, found.Text)
	var td work.DirectTodoV2
	if first {
		td, err = s.workV2().FinishFirstTodoSend(context.WithoutCancel(r.Context()), id, time.Now(), false)
	} else {
		td, err = s.workV2().MarkDirectTodoSent(r.Context(), id, conversation, time.Now(), found.Version)
	}
	if err != nil {
		return nil, err
	}
	answer := directTodoAnswer(td, nil)
	_ = s.store.CompleteReceipt(r.Context(), k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer})
	return answer, nil
}

// sessionTodoDecisionReadMillisecondsLimit bounds optional question projection.
const sessionTodoDecisionReadMillisecondsLimit = 300

// Decision context is optional. A stalled or failed lookup must leave the
// already projected todo list available with a typed missing-context hint.
func readSessionTodoDecisions(ctx context.Context, assignedIDs map[string]bool, conversation string,
	read func(context.Context, store.DecisionQuery) ([]work.Decision, error)) ([]DecisionWire, *string) {
	if len(assignedIDs) == 0 {
		return []DecisionWire{}, nil
	}
	decisionContext, cancel := context.WithTimeout(ctx, time.Duration(sessionTodoDecisionReadMillisecondsLimit)*time.Millisecond)
	defer cancel()
	rows, err := read(decisionContext, store.DecisionQuery{
		State: work.DecisionOpen, Session: conversation, Limit: app.WorkPageSize,
	})
	if err != nil {
		code := "decisions_unavailable"
		return []DecisionWire{}, &code
	}
	if len(rows) == app.WorkPageSize {
		code := "decisions_truncated"
		return assignedOpenDecisions(rows, assignedIDs, conversation), &code
	}
	return assignedOpenDecisions(rows, assignedIDs, conversation), nil
}

func assignedOpenDecisions(rows []work.Decision, assignedIDs map[string]bool, conversation string) []DecisionWire {
	out := make([]DecisionWire, 0)
	for _, decision := range rows {
		if assignedIDs[decision.WorkID] && decision.Session == conversation && decision.State == work.DecisionOpen {
			out = append(out, DecisionOf(decision))
		}
	}
	return out
}

// workV2SessionTodosRead chooses the cheap header operation before entering
// any full-detail dependency. The callback also keeps this boundary directly
// testable with stalled full-detail work.
func (s *Server) workV2SessionTodosRead(w http.ResponseWriter, r *http.Request, conversation string, full func()) {
	if values, present := r.URL.Query()["summary"]; present {
		if len(values) != 1 || values[0] != "1" {
			writeRefusal(w, http.StatusBadRequest, "invalid_summary", "Summary must be 1.")
			return
		}
		s.workV2SessionTodosSummary(w, r, conversation)
		return
	}
	full()
}

// workV2SessionTodosSummary uses only bounded rows needed for the folded
// header. In particular it never projects Projects or loads item relations,
// images, or gate feedback. Its counts have the same page bounds as the full
// Session answer, including the recently completed prefix.
func (s *Server) workV2SessionTodosSummary(w http.ResponseWriter, r *http.Request, conversation string) {
	todos, todoTruncated, err := s.workV2().DirectTodos(r.Context(), conversation, true, false)
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	assigned, assignedTruncated, err := s.store.WorkV2Items(r.Context(), "", conversation, "open", "", app.WorkV2PageSize)
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	recent, recentTruncated, err := s.store.CompletedWorkV2ForSession(r.Context(), conversation, app.WorkV2PageSize)
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	done, active, waiting := len(recent), 0, 0
	for _, item := range assigned {
		switch item.Phase {
		case work.PhaseImplementing, work.PhaseVerifying, work.PhaseMerging, work.PhaseDeploying:
			active++
		default:
			waiting++
		}
	}
	for _, todo := range todos {
		if !todo.CompletedAt.IsZero() {
			done++
		} else if !todo.ReadAt.IsZero() || todo.CreatedBy == conversation {
			active++
		} else {
			waiting++
		}
	}
	writeJSON(w, map[string]any{"ok": true, "done": done, "active": active, "waiting": waiting,
		"truncated": todoTruncated || assignedTruncated || recentTruncated})
}

// bindFirstSessionTodos runs only while provisional rows exist. The exact live
// process must now name this conversation; a caller-supplied id never adopts it.
func (s *Server) bindFirstSessionTodos(ctx context.Context, conversation string) error {
	pending, err := s.store.HasPendingDirectTodos(ctx)
	if err != nil || !pending {
		return err
	}
	for _, live := range s.freshReading(ctx).Sessions {
		if live.ConversationID == conversation {
			if err := s.workV2().BindPendingTodos(ctx, app.PendingTodoOwner(live), conversation); err != nil {
				return err
			}
		}
	}
	return nil
}

// sessionTodoConversation is the conversation id a Session's direct to-dos
// are filed under, for its terminal id. forRead uses the inventory row a list
// already showed; a mutation resolves the live terminal it acts for. The
// Ops resolve request files its to-do under the same id, so the send route
// finds it.
func (s *Server) sessionTodoConversation(ctx context.Context, terminalID string, forRead bool) (string, error) {
	unavailable := &app.WorkError{Status: http.StatusConflict, Code: "session_unavailable",
		Message: "The Session is unavailable or has no conversation id."}
	find := s.actions().Find
	if forRead {
		// A read of the to-do list only needs the conversation id the
		// row already showed (FindForRead); a mutation below still
		// resolves the live terminal it acts for.
		find = s.actions().FindForRead
	}
	sess, findErr := find(ctx, terminalID)
	if findErr != nil {
		return "", unavailable
	}
	conversation := sess.ConversationID
	if conversation == "" {
		// Only an honestly unrecorded assistant may start work this way. An
		// unreadable/ambiguous binding is not evidence of a fresh Session.
		if sess.Binding != session.BindingNoRecord {
			return "", unavailable
		}
		conversation = app.PendingTodoOwner(sess)
		if conversation == "" {
			return "", unavailable
		}
	} else if err := s.workV2().BindPendingTodos(ctx, app.PendingTodoOwner(sess), conversation); err != nil {
		return "", err
	}
	return conversation, nil
}
