package app

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

type NewDirectTodoV2 struct {
	SessionID string
	Text      string
	Actor     string
}

func (w *WorkSystemV2) CreateDirectTodo(ctx context.Context, n NewDirectTodoV2, file TodoV2Filer) (work.DirectTodoV2, error) {
	n.Text = strings.TrimSpace(n.Text)
	if n.SessionID == "" || n.Text == "" {
		return work.DirectTodoV2{}, workV2Error(http.StatusBadRequest, "todo_text_required", "Choose a Session and enter what it should do.")
	}
	if len(n.Text) > directTodoTextLimit {
		return work.DirectTodoV2{}, workV2Error(http.StatusRequestEntityTooLarge, "todo_too_large", "A direct to-do is at most 8 KiB.")
	}
	td := work.DirectTodoV2{ID: newWorkID(), SessionID: n.SessionID, Text: n.Text, CreatedBy: n.Actor,
		CreatedAt: w.now(), Version: 1}
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		if err := refuseSecondPlaybook(tx, td.SessionID, td.Text); err != nil {
			return err
		}
		if err := tx.Todos().CreateDirectTodo(td); err != nil {
			return err
		}
		if file != nil {
			if k, ans, ok := file(td); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	return td, mapWorkV2Error(err)
}

// NewSessionTodosV2 is a Session writing its own to-dos, which it does only
// when the person asked it to. The conversation id is both the owner and the
// provenance: a row whose CreatedBy is its own SessionID was written by that
// Session, not sent by the person.
type NewSessionTodosV2 struct {
	SessionID string
	Texts     []string
}

type TodosV2Filer func([]work.DirectTodoV2) (receipt.Key, receipt.Answer, bool)

// CreateSessionTodos writes the whole batch in one transaction or nothing.
// The rows count as already read: the Session wrote them, so there is no
// delivery for it to observe.
func (w *WorkSystemV2) CreateSessionTodos(ctx context.Context, n NewSessionTodosV2, file TodosV2Filer) ([]work.DirectTodoV2, error) {
	if n.SessionID == "" {
		return nil, workV2Error(http.StatusBadRequest, "session_required", "Name the Session the to-dos belong to.")
	}
	switch {
	case len(n.Texts) == 0:
		return nil, workV2Error(http.StatusBadRequest, "todos_required", "Send at least one to-do.")
	case len(n.Texts) > sessionTodoBatchLimit:
		return nil, workV2Error(http.StatusRequestEntityTooLarge, "too_many_todos",
			fmt.Sprintf("One call adds at most %d to-dos; nothing was added.", sessionTodoBatchLimit))
	}
	now := w.now()
	rows := make([]work.DirectTodoV2, 0, len(n.Texts))
	for i, text := range n.Texts {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, workV2ErrorRaw(http.StatusBadRequest, "todo_text_required",
				fmt.Sprintf("To-do %d is empty; nothing was added.", i+1))
		}
		if len(text) > directTodoTextLimit {
			return nil, workV2ErrorRaw(http.StatusRequestEntityTooLarge, "todo_too_large",
				fmt.Sprintf("To-do %d is over 8 KiB; nothing was added.", i+1))
		}
		rows = append(rows, work.DirectTodoV2{ID: newWorkID(), SessionID: n.SessionID, Text: text,
			CreatedBy: n.SessionID, CreatedAt: now, ReadAt: now, Version: 1})
	}
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		if err := tx.Todos().CreateDirectTodos(rows); err != nil {
			return err
		}
		if file != nil {
			if k, ans, ok := file(rows); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	if err != nil {
		return nil, mapWorkV2Error(err)
	}
	return rows, nil
}

func (w *WorkSystemV2) DirectTodos(ctx context.Context, session string, includeCompleted, markRead bool) ([]work.DirectTodoV2, bool, error) {
	rows, truncated, err := w.Store.DirectTodosV2(ctx, session, includeCompleted, markRead, WorkV2PageSize)
	return rows, truncated, mapWorkV2Error(err)
}

// EditDirectTodo changes an open row's text. An earlier delivery described
// the old text, so its receipt cannot describe the revision; the Session can
// read the revised row on its next queue read.
func (w *WorkSystemV2) EditDirectTodo(ctx context.Context, id, session, actor, text string, expectedVersion int64, file TodoV2Filer) (work.DirectTodoV2, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return work.DirectTodoV2{}, workV2Error(http.StatusBadRequest, "todo_text_required", "Enter what the Session should do.")
	}
	if len(text) > directTodoTextLimit {
		return work.DirectTodoV2{}, workV2Error(http.StatusRequestEntityTooLarge, "todo_too_large", "A direct to-do is at most 8 KiB.")
	}
	var out work.DirectTodoV2
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Todos().DirectTodo(id)
		if err != nil {
			return err
		}
		if exists, submitted, err := tx.Todos().FirstTodoSend(id); err != nil {
			return err
		} else if exists && !submitted {
			return workV2Error(http.StatusConflict, "todo_delivery_unknown", "The first delivery may already have reached this Session. Check its screen before sending another instruction.")
		}
		if prev.Version != expectedVersion {
			return ledger.ErrConflict
		}
		if !prev.CompletedAt.IsZero() {
			return work.RefuseV2("todo_completed", "Reopen this to-do before editing it.")
		}
		if prev.Text == text {
			out = prev
		} else {
			next := prev
			next.Text, next.CreatedBy = text, actor
			next.SentAt, next.ReadAt = time.Time{}, time.Time{}
			if err := tx.Todos().PutDirectTodo(prev, next); err != nil {
				return err
			}
			next.Version++
			out = next
		}
		if file != nil {
			if k, ans, ok := file(out); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

type AddDirectTodoImageV2 struct {
	ExpectedVersion int64
	SessionID       string
	Title           string
	Data            []byte
	// MediaType is what Normalize wrote Data as: image/png or image/jpeg.
	MediaType string
	Width     int
	Height    int
	Position  int64
	Actor     string
}

type TodoImageV2Filer func(work.DirectTodoV2, work.DirectTodoImageV2) (receipt.Key, receipt.Answer, bool)

func (w *WorkSystemV2) AddDirectTodoImage(ctx context.Context, id string, c AddDirectTodoImageV2,
	file TodoImageV2Filer) (work.DirectTodoV2, work.DirectTodoImageV2, error) {
	var out work.DirectTodoV2
	var image work.DirectTodoImageV2
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Todos().DirectTodo(id)
		if err != nil {
			return err
		}
		if !VersionHolds(c.ExpectedVersion, prev.Version) {
			return ledger.ErrConflict
		}
		if !prev.Open() || !prev.SentAt.IsZero() {
			return work.RefuseV2("todo_already_delivered", "Reference images can be added only before a to-do is sent or completed.")
		}
		c.Title = strings.TrimSpace(c.Title)
		if c.Title == "" {
			c.Title = "reference image"
		}
		if len(c.Title) > workV2TitleLimit {
			return work.RefuseV2("image_title_too_large", "A reference-image title is at most 240 bytes.")
		}
		if len(c.Data) == 0 || c.Width <= 0 || c.Height <= 0 || !referenceMediaType(c.MediaType) {
			return work.RefuseV2("invalid_image", "A reference image needs normalized PNG or JPEG pixels.")
		}
		image = work.DirectTodoImageV2{ID: newWorkID(), TodoID: id, Title: c.Title, MediaType: c.MediaType,
			ByteCount: int64(len(c.Data)), Width: c.Width, Height: c.Height, Position: c.Position,
			CreatedBy: c.Actor, CreatedAt: w.now()}
		if err := tx.Todos().AddDirectTodoImage(image, c.Data); err != nil {
			return err
		}
		if err := tx.Todos().PutDirectTodo(prev, prev); err != nil {
			return err
		}
		out = prev
		out.Version++
		if file != nil {
			if k, a, ok := file(out, image); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	return out, image, mapWorkV2Error(err)
}

func (w *WorkSystemV2) DirectTodoImages(ctx context.Context, id string) ([]work.DirectTodoImageV2, error) {
	images, err := w.Store.DirectTodoV2Images(ctx, id)
	return images, mapWorkV2Error(err)
}

// DirectTodoResendAfter is how long an unread delivery is protected from a
// second one. Inside it a second Send is a double tap, or the same press from
// a second screen, and would type the words twice. Past it the Session has
// had its chance: a Session that never reads its queue — one that was busy,
// or does not follow the guide — used to leave the row unsendable for good.
const DirectTodoResendAfter = 2 * time.Minute

// CheckDirectTodoSend distinguishes a first delivery from a reminder. A
// delivery that has not been observed cannot be doubled until
// DirectTodoResendAfter has passed; once the Session has read its queue, the
// person may remind it again while the row is still open.
func CheckDirectTodoSend(td work.DirectTodoV2, session string, now time.Time) error {
	// Send types the row into the terminal the route names, so the row must be
	// that Session's: this is the delivery target, not an ownership rule.
	if td.SessionID != session {
		return workV2Error(http.StatusConflict, "todo_session_mismatch", "That to-do belongs to another Session.")
	}
	if !td.Open() {
		return workV2Error(http.StatusConflict, "todo_completed", "A completed to-do is not sent again.")
	}
	if !td.SentAt.IsZero() && td.ReadAt.IsZero() && now.Sub(td.SentAt) < DirectTodoResendAfter {
		return workV2Error(http.StatusConflict, "todo_awaiting_read", "This delivery was sent moments ago and the Session has not read it yet.")
	}
	return nil
}

// DirectTodoSendText is what Send types into a Session for a direct to-do:
// the person's words unchanged, then one line naming the row and the command
// that checks it off. Without that line the Session reads an ordinary message
// and, once the work is done, has no way to tell which row it finished
// (measured 2026-09-25: fixed, deployed and reported, with the to-do left
// open). Only trailing line breaks are dropped, so exactly one blank line
// separates the words from the line.
func DirectTodoSendText(id, text string) string {
	line := "(Clawdline to-do " + id + ". When it is done: clawdline todo done " + id + ")"
	text = strings.TrimRight(text, "\r\n")
	if strings.TrimSpace(text) == "" {
		return line
	}
	return text + "\n\n" + line
}

// OpenDeliveredTodos are this Session's direct to-dos that were sent or read
// and are not completed, oldest first: what a turn receipt reminds the
// Session to check off. It reads without marking anything read — a receipt
// is not the Session reading its queue. The answer holds at most
// reportOpenTodoLimit rows; truncated says there were more, or that the
// bounded read of open rows stopped before it saw them all.
func (w *WorkSystemV2) OpenDeliveredTodos(ctx context.Context, session string) ([]work.DirectTodoV2, bool, error) {
	rows, truncated, err := w.DirectTodos(ctx, session, false, false)
	if err != nil {
		return nil, false, err
	}
	out := make([]work.DirectTodoV2, 0, len(rows))
	for _, td := range rows {
		if !td.Open() || (td.SentAt.IsZero() && td.ReadAt.IsZero()) {
			continue
		}
		if len(out) == reportOpenTodoLimit {
			return out, true, nil
		}
		out = append(out, td)
	}
	return out, truncated, nil
}

// TodoPreview is a to-do's text cut to reportOpenTodoTextLimit characters,
// never inside one, with its line breaks folded so it prints as one line.
func TodoPreview(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= reportOpenTodoTextLimit {
		return text
	}
	r := []rune(text)
	return string(r[:reportOpenTodoTextLimit-1]) + "…"
}

func (w *WorkSystemV2) MarkDirectTodoSent(ctx context.Context, id, session string, at time.Time, expectedVersion ...int64) (work.DirectTodoV2, error) {
	var out work.DirectTodoV2
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Todos().DirectTodo(id)
		if err != nil {
			return err
		}
		if err := CheckDirectTodoSend(prev, session, at); err != nil {
			return err
		}
		if len(expectedVersion) != 0 && prev.Version != expectedVersion[0] {
			return ledger.ErrConflict
		}
		next := prev
		next.SentAt, next.ReadAt = time.Unix(at.Unix(), 0), time.Time{}
		if err := tx.Todos().PutDirectTodo(prev, next); err != nil {
			return err
		}
		next.Version++
		out = next
		return nil
	})
	return out, mapWorkV2Error(err)
}

// CompleteDirectTodo checks a to-do off. Any Session may complete any
// Session's to-do on this machine; CompletedBy records who did (2026-11-29).
// session names the queue the request was addressed through and gates
// nothing; person is kept for callers that tell a person from an Agent.
func (w *WorkSystemV2) CompleteDirectTodo(ctx context.Context, id, session, actor string, person bool, file TodoV2Filer) (work.DirectTodoV2, error) {
	var out work.DirectTodoV2
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Todos().DirectTodo(id)
		if err != nil {
			return err
		}
		if !prev.CompletedAt.IsZero() {
			out = prev
			return nil
		}
		next := prev
		next.CompletedAt, next.CompletedBy = w.now(), actor
		if err := tx.Todos().PutDirectTodo(prev, next); err != nil {
			return err
		}
		next.Version++
		out = next
		if file != nil {
			if k, ans, ok := file(out); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

// TakeDirectTodo records that a root Session took one of the person's unsent
// to-dos at its own turn boundary, under the session_todo_auto_take setting
// the caller has already checked. Nothing is typed into the terminal: the
// Session asked for the row and works on it in the turn it is already in.
//
// Only the next row may be taken — the oldest open, unsent row the person
// wrote — and only while no earlier taken row is still open, so a Session
// works the person's list one row at a time and in their order. A row the
// person already sent is a message the Session has; a row the Session wrote
// is already its own. Taking the same row again answers it unchanged.
func (w *WorkSystemV2) TakeDirectTodo(ctx context.Context, id, session string, file TodoV2Filer) (work.DirectTodoV2, error) {
	var out work.DirectTodoV2
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Todos().DirectTodo(id)
		if err != nil {
			return err
		}
		// A take is this Session pulling the next row of the person's ordered
		// queue for it, so only that queue's rows can be taken; completing,
		// editing or reopening another Session's to-do is open to anyone.
		if prev.SessionID != session {
			return work.RefuseV2("todo_session_mismatch", "That to-do belongs to another Session.")
		}
		if !prev.TakenAt.IsZero() && prev.CompletedAt.IsZero() {
			out = prev
			return fileTodo(tx, file, out)
		}
		switch {
		case !prev.CompletedAt.IsZero():
			return work.RefuseV2("todo_completed", "That to-do is already complete; nothing was taken.")
		case prev.CreatedBy == session:
			return work.RefuseV2("todo_session_created", "This Session wrote that to-do itself; it is already its own work and needs no take.")
		case !prev.SentAt.IsZero():
			return work.RefuseV2("todo_already_sent", "The person already sent that to-do to this Session as a message; work on it from there.")
		}
		open, err := tx.Todos().OpenDirectTodos(session)
		if err != nil {
			return err
		}
		for _, td := range open {
			if !td.TakenAt.IsZero() {
				return work.RefuseV2Raw("todo_take_pending",
					"This Session still has taken to-do "+td.ID+" open; finish it with clawdline todo done "+td.ID+" before taking another.")
			}
		}
		for _, td := range open {
			if td.CreatedBy == session || !td.SentAt.IsZero() {
				continue
			}
			if td.ID != prev.ID {
				return work.RefuseV2Raw("todo_not_next",
					"Take the person's to-dos oldest first; the next one is "+td.ID+".")
			}
			break
		}
		now := time.Unix(w.now().Unix(), 0)
		next := prev
		next.TakenAt = now
		if next.ReadAt.IsZero() {
			next.ReadAt = now
		}
		if err := tx.Todos().PutDirectTodo(prev, next); err != nil {
			return err
		}
		next.Version++
		out = next
		return fileTodo(tx, file, out)
	})
	return out, mapWorkV2Error(err)
}

// fileTodo completes a to-do write's receipt with its answer, when it has one.
func fileTodo(tx *store.WorkV2Tx, file TodoV2Filer, td work.DirectTodoV2) error {
	if file == nil {
		return nil
	}
	if k, ans, ok := file(td); ok {
		return tx.CompleteReceipt(k, ans)
	}
	return nil
}

func (w *WorkSystemV2) ReopenDirectTodo(ctx context.Context, id, session string, file TodoV2Filer) (work.DirectTodoV2, error) {
	var out work.DirectTodoV2
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		prev, err := tx.Todos().DirectTodo(id)
		if err != nil {
			return err
		}
		if prev.CompletedAt.IsZero() {
			out = prev
			if file != nil {
				if k, ans, ok := file(out); ok {
					return tx.CompleteReceipt(k, ans)
				}
			}
			return nil
		}
		if err := refuseSecondPlaybook(tx, prev.SessionID, prev.Text); err != nil {
			return err
		}
		next := prev
		next.CompletedAt, next.CompletedBy = time.Time{}, ""
		if err := tx.Todos().PutDirectTodo(prev, next); err != nil {
			return err
		}
		next.Version++
		out = next
		if file != nil {
			if k, ans, ok := file(out); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

func (w *WorkSystemV2) DeleteDirectTodo(ctx context.Context, id, session string, file func() (receipt.Key, receipt.Answer, bool)) error {
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		deleted, err := tx.Todos().DeleteDirectTodo(id, session)
		if err != nil {
			return err
		}
		if !deleted {
			return work.RefuseV2("todo_not_found", "No direct to-do with that id belongs to this Session.")
		}
		if file != nil {
			if k, ans, ok := file(); ok {
				return tx.CompleteReceipt(k, ans)
			}
		}
		return nil
	})
	return mapWorkV2Error(err)
}

// refuseSecondPlaybook keeps one Playbook running per Session. A second
// launch message would reach the same assistant while it is still carrying
// out the first, and the person sees two runs they cannot tell apart; the
// usual cause is a Start pressed again after the first answer was lost on
// the way back to a phone. A Playbook counts as running until its to-do is
// completed. It is checked in the writing transaction, so two Starts that
// race cannot both pass.
func refuseSecondPlaybook(tx *store.WorkV2Tx, session, text string) error {
	if _, ok := work.PlaybookRunTitle(text); !ok {
		return nil
	}
	open, err := tx.Todos().OpenDirectTodoTexts(session)
	if err != nil {
		return err
	}
	for _, other := range open {
		if title, ok := work.PlaybookRunTitle(other); ok {
			return work.RefuseV2Raw("playbook_running", fmt.Sprintf(
				"This Session is already running the Playbook %q. Mark it done before starting another.", title))
		}
	}
	return nil
}

// BindPendingTodos preserves the to-do id, receipt, images and delivery state
// while the provider's first real conversation identity becomes available.
func (w *WorkSystemV2) BindPendingTodos(ctx context.Context, owner, conversation string) error {
	if !strings.HasPrefix(owner, "pending:") || conversation == "" {
		return nil
	}
	return mapWorkV2Error(w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		texts, err := tx.Todos().OpenDirectTodoTexts(owner)
		if err != nil {
			return err
		}
		for _, text := range texts {
			if err := refuseSecondPlaybook(tx, conversation, text); err != nil {
				return err
			}
		}
		return tx.Todos().BindDirectTodos(owner, conversation)
	}))
}

// PrepareFirstTodoSend reserves only an unrecorded Session's first delivery.
// An interrupted/ambiguous attempt remains durable and must never be retried
// automatically, even after the Session acquires its conversation id.
func (w *WorkSystemV2) PrepareFirstTodoSend(ctx context.Context, id, conversation string, expectedVersion int64) (first bool, err error) {
	err = w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		td, err := tx.Todos().DirectTodo(id)
		if err != nil {
			return err
		}
		if td.Version != expectedVersion {
			return ledger.ErrConflict
		}
		if err := CheckDirectTodoSend(td, conversation, w.now()); err != nil {
			return err
		}
		exists, submitted, err := tx.Todos().FirstTodoSend(id)
		if err != nil {
			return err
		}
		if exists && !submitted {
			return workV2Error(http.StatusConflict, "todo_delivery_unknown", "The first delivery may already have reached this Session. Check its screen before sending another instruction.")
		}
		if !strings.HasPrefix(conversation, "pending:") {
			return nil
		}
		if exists {
			return workV2Error(http.StatusConflict, "todo_awaiting_read", "This delivery was sent moments ago and the Session has not read it yet.")
		}
		first = true
		return tx.Todos().ReserveFirstTodoSend(id)
	})
	return first, mapWorkV2Error(err)
}

// FinishFirstTodoSend clears a reservation only on proof that no bytes were
// typed. A confirmed submission preserves an agent queue read racing the send.
func (w *WorkSystemV2) FinishFirstTodoSend(ctx context.Context, id string, at time.Time, unsent bool) (out work.DirectTodoV2, err error) {
	err = w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		td, err := tx.Todos().DirectTodo(id)
		if err != nil {
			return err
		}
		if err := tx.Todos().FinishFirstTodoSend(id, unsent); err != nil {
			return err
		}
		out = td
		if unsent {
			return nil
		}
		out.SentAt = time.Unix(at.Unix(), 0)
		if err := tx.Todos().PutDirectTodo(td, out); err != nil {
			return err
		}
		out.Version++
		return nil
	})
	return out, mapWorkV2Error(err)
}

// PendingTodoOwner pins an unrecorded Session to the kernel process, never
// merely to a reusable terminal id. Missing process evidence cannot bind work.
func PendingTodoOwner(s session.Session) string {
	return TodoProcessOwner(s, ownrecords.ProcessStart(s.PID))
}

func TodoProcessOwner(s session.Session, started time.Time) string {
	if !s.IsAssistant() || s.PID <= 0 || started.IsZero() || s.ID == "" {
		return ""
	}
	return fmt.Sprintf("pending:%s:%s:%s:%d:%d", s.Assistant, s.Backend, s.ID, s.PID, started.Unix())
}
