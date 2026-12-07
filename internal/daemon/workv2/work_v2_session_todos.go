package workv2

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/internal/transport/http/workv2"
)

func directTodoWire(td work.DirectTodoV2, images []work.DirectTodoImageV2) workv2.DirectTodoWire {
	out := workv2.DirectTodoWire{ID: td.ID, Text: td.Text, CreatedAt: td.CreatedAt.Unix(), SentAt: optionalUnix(td.SentAt),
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

func (s *workCore) workV2SessionTodos(w http.ResponseWriter, r *http.Request, parts []string) {
	actor, ok := daemonports.RequirePersonWorkV2(w, r)
	if !ok {
		return
	}
	targetID := httptransport.DecodeSegment(parts[0])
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
		if !workv2.IsWorkID(conversation) {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "conversation_id_malformed", "The Session conversation id must be one lowercase UUID.")
			return
		}
	} else {
		conversation, err = s.sessionTodoConversation(r.Context(), terminalID, len(parts) == 1 && r.Method == http.MethodGet)
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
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
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET, POST, or a to-do action.")
	}
}

func (s *workCore) workV2SessionTodosGet(w http.ResponseWriter, r *http.Request, targetID, conversation string) {
	if strings.HasPrefix(targetID, sessionTodoConversationPrefix) {
		if err := s.bindFirstSessionTodos(r.Context(), conversation); err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
	}
	s.ReadSessionTodos(w, r, conversation, func() {
		rows, truncated, err := s.workV2().DirectTodos(r.Context(), conversation, true, false)
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		items, itemTruncated, err := s.workV2().List(r.Context(), "", conversation, "open", "")
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		if err := s.runtime.Store.Work.Gates.ObserveWorkGateFeedback(r.Context(), conversation, time.Now().UTC().Truncate(time.Second)); err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		recent, recentTruncated, err := s.workV2().RecentlyCompleted(r.Context(), conversation)
		if err != nil {
			daemonports.WriteWorkV2Error(w, err)
			return
		}
		todos := make([]workv2.DirectTodoWire, 0, len(rows))
		for _, td := range rows {
			images, imageErr := s.workV2().DirectTodoImages(r.Context(), td.ID)
			if imageErr != nil {
				daemonports.WriteWorkV2Error(w, imageErr)
				return
			}
			todos = append(todos, directTodoWire(td, images))
		}
		itemOf := func(v app.WorkV2View) workV2ItemWire { return s.ItemWire(nil, v) }
		if len(items)+len(recent) > 0 {
			itemOf = s.ItemProjector(r.Context())
		}
		assigned := make([]workV2ItemWire, 0, len(items))
		assignedIDs := make(map[string]bool, len(items))
		for _, item := range items {
			assigned = append(assigned, itemOf(item))
			assignedIDs[item.Item.ID] = true
		}
		decisions, decisionsError := readSessionTodoDecisions(r.Context(), assignedIDs, conversation, proposalstore.NewProposal(s.runtime.Store.DB()).Decisions)
		completed := make([]workV2ItemWire, 0, len(recent))
		for _, item := range recent {
			completed = append(completed, itemOf(item))
		}
		httptransport.WriteJSON(w, map[string]any{
			"ok": true, "assigned_items": assigned, "recent_items": completed,
			"open_decisions": decisions, "decisions_error": decisionsError,
			"direct_todos": todos, "truncated": truncated || itemTruncated || recentTruncated,
		})
	})
}

func (s *workCore) workV2SessionTodosCreate(w http.ResponseWriter, r *http.Request, actor, conversation string) {
	var body struct {
		Text string `json:"text"`
	}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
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
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}

func (s *workCore) workV2SessionTodoAddImage(w http.ResponseWriter, r *http.Request, actor, conversation, todoID string) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "A Session to-do reference image is added with POST.")
		return
	}
	var body struct {
		ExpectedVersion int64  `json:"expected_version"`
		Title           string `json:"title"`
		DataURL         string `json:"data_url"`
		Position        int64  `json:"position"`
	}
	raw, ok := daemonports.ReadWorkV2BodyAtMost(w, r, &body, workV2ImageBodyLimit, "A reference-image request is at most 18 MiB.")
	if !ok {
		return
	}
	bytes, ok := artifacts.DecodeDataURL(body.DataURL)
	if !ok {
		httptransport.WriteRefusal(w, http.StatusUnsupportedMediaType, "unsupported_image", "Choose a supported raster image.")
		return
	}
	policy := artifacts.ProductionPolicy
	policy.MaxEncodedBytes = workV2ImageByteLimit
	normalized, normalizeErr := artifacts.Normalize(r.Context(), bytes, policy)
	if normalizeErr != nil {
		var refusal artifacts.Refusal
		if errors.As(normalizeErr, &refusal) {
			httptransport.WriteRefusal(w, refusal.Status, refusal.Code, refusal.Message)
		} else {
			httptransport.WriteRefusal(w, http.StatusUnsupportedMediaType, "unsupported_image", "Choose a supported raster image.")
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
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(answer)
}

func (s *workCore) workV2SessionTodoEdit(w http.ResponseWriter, r *http.Request, actor, conversation, todoID string) {
	var body struct {
		Text            string `json:"text"`
		ExpectedVersion int64  `json:"expected_version"`
	}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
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
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *workCore) workV2SessionTodoAction(w http.ResponseWriter, r *http.Request, actor, terminalID, conversation, id, action string) {
	var empty struct{}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &empty)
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
		_ = s.runtime.Store.Tasks.Receipts.ReleaseReceipt(context.WithoutCancel(r.Context()), k)
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(answer)
}

func (s *workCore) workV2SessionTodoSend(r *http.Request, terminalID, conversation, id string, k store.ReceiptKey) ([]byte, error) {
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
	pictures, pictureErr := s.runtime.Store.Work.Media.DirectTodoV2ImagePayloads(r.Context(), found.ID)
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
	actions := s.runtime.Actions()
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
	s.runtime.IssueRun(r.Context(), r, sent, found.Text)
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
	_ = s.runtime.Store.Tasks.Receipts.CompleteReceipt(r.Context(), k, store.ReceiptAnswer{Status: http.StatusOK, Body: answer})
	return answer, nil
}

// sessionTodoDecisionReadMillisecondsLimit bounds optional question projection.
const sessionTodoDecisionReadMillisecondsLimit = 300

// Decision context is optional. A stalled or failed lookup must leave the
// already projected todo list available with a typed missing-context hint.
func readSessionTodoDecisions(ctx context.Context, assignedIDs map[string]bool, conversation string,
	read func(context.Context, store.DecisionQuery) ([]work.Decision, error)) ([]daemonports.DecisionWire, *string) {
	if len(assignedIDs) == 0 {
		return []daemonports.DecisionWire{}, nil
	}
	decisionContext, cancel := context.WithTimeout(ctx, time.Duration(sessionTodoDecisionReadMillisecondsLimit)*time.Millisecond)
	defer cancel()
	rows, err := read(decisionContext, store.DecisionQuery{
		State: work.DecisionOpen, Session: conversation, Limit: app.WorkPageSize,
	})
	if err != nil {
		code := "decisions_unavailable"
		return []daemonports.DecisionWire{}, &code
	}
	if len(rows) == app.WorkPageSize {
		code := "decisions_truncated"
		return assignedOpenDecisions(rows, assignedIDs, conversation), &code
	}
	return assignedOpenDecisions(rows, assignedIDs, conversation), nil
}

func assignedOpenDecisions(rows []work.Decision, assignedIDs map[string]bool, conversation string) []daemonports.DecisionWire {
	out := make([]daemonports.DecisionWire, 0)
	for _, decision := range rows {
		if assignedIDs[decision.WorkID] && decision.Session == conversation && decision.State == work.DecisionOpen {
			out = append(out, daemonports.DecisionOf(decision))
		}
	}
	return out
}

// ReadSessionTodos chooses the cheap header operation before entering
// any full-detail dependency. The callback also keeps this boundary directly
// testable with stalled full-detail work.
// ReadSessionTodos selects the folded count or expanded to-do read.
func (s *workCore) ReadSessionTodos(w http.ResponseWriter, r *http.Request, conversation string, full func()) {
	if values, present := r.URL.Query()["summary"]; present {
		if len(values) != 1 || values[0] != "1" {
			httptransport.WriteRefusal(w, http.StatusBadRequest, "invalid_summary", "Summary must be 1.")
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
func (s *workCore) workV2SessionTodosSummary(w http.ResponseWriter, r *http.Request, conversation string) {
	todos, todoTruncated, err := s.workV2().DirectTodos(r.Context(), conversation, true, false)
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	assigned, assignedTruncated, err := s.runtime.Store.Work.Items.WorkV2Items(r.Context(), "", conversation, "open", "", app.WorkV2PageSize)
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
		return
	}
	recent, recentTruncated, err := s.runtime.Store.Work.Items.CompletedWorkV2ForSession(r.Context(), conversation, app.WorkV2PageSize)
	if err != nil {
		daemonports.WriteWorkV2Error(w, err)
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
	httptransport.WriteJSON(w, map[string]any{"ok": true, "done": done, "active": active, "waiting": waiting,
		"truncated": todoTruncated || assignedTruncated || recentTruncated})
}

// bindFirstSessionTodos runs only while provisional rows exist. The exact live
// process must now name this conversation; a caller-supplied id never adopts it.
func (s *workCore) bindFirstSessionTodos(ctx context.Context, conversation string) error {
	pending, err := s.runtime.Store.Work.Todos.HasPendingDirectTodos(ctx)
	if err != nil || !pending {
		return err
	}
	for _, live := range s.runtime.FreshReading(ctx).Sessions {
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
func (s *workCore) sessionTodoConversation(ctx context.Context, terminalID string, forRead bool) (string, error) {
	unavailable := &app.WorkError{Status: http.StatusConflict, Code: "session_unavailable",
		Message: "The Session is unavailable or has no conversation id."}
	find := s.runtime.Actions().Find
	if forRead {
		// A read of the to-do list only needs the conversation id the
		// row already showed (FindForRead); a mutation below still
		// resolves the live terminal it acts for.
		find = s.runtime.Actions().FindForRead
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
