package projectassistantstore

import (
	"context"
	"database/sql"
	"slices"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// CheckTicket reads the group, the room and the member's Bot together and
// checks a room ticket: before the member's turn runs and before its answer
// is published. A member whose Bot was deleted is revoked.
func (s *GroupStore) CheckTicket(ctx context.Context, t pa.RoomTicket) error {
	tx, err := s.reads().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	g, err := groupRead(ctx, tx, t.Group)
	if err != nil {
		return err
	}
	st, err := roomRead(ctx, tx, t.Group)
	if err != nil {
		return err
	}
	if err = pa.CheckRoomTicket(g, st, t); err != nil {
		return err
	}
	a, err := loadHead(ctx, tx, t.Member)
	if pa.Code(err) == pa.NotFound {
		return failure(pa.Revoked, "group_member")
	}
	if err != nil {
		return err
	}
	if !pa.GroupAllowsProject(g.Project, a.Bot.Project) {
		return failure(pa.ScopeDenied, "group_member_project")
	}
	if t.PersonSeq == 0 {
		return nil
	}
	if t.PersonSeq < 0 || t.PersonSeq > t.ThroughSeq {
		return failure(pa.ScopeDenied, "room_person_source")
	}
	entry, err := roomLine(ctx, tx, t.Group, t.PersonSeq)
	if pa.Code(err) == pa.NotFound {
		return failure(pa.ScopeDenied, "room_person_source")
	}
	if err != nil {
		return err
	}
	if entry.Kind != pa.RoomPersonEntry || entry.Author != (pa.BotKey{}) || entry.Seq != t.PersonSeq || entry.PersonEpoch != t.Epoch {
		return failure(pa.ScopeDenied, "room_person_source")
	}
	if !slices.Contains(entry.PersonRecipients, pa.GroupMember{Key: t.Member, JoinedRevision: t.JoinedRevision}) {
		return failure(pa.ScopeDenied, "room_person_recipient")
	}
	return nil
}
