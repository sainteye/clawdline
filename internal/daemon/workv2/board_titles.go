package workv2

import (
	"context"
	"log"
	"sort"
	"sync/atomic"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
)

// BoardTitles answers, for one assistant's conversations, the label of the
// Root Assignment a Board item opened each of them with. Only a `new_session`
// assignment names a conversation; one given to a session that already had
// its own identity does not (store.WorkV2RootAssignmentsForSessions).
//
// The resume picker asks it for one place's history and the live session
// list for everything on screen, so the two say the same name for the same
// conversation. projectPath "" asks by conversation alone. known are Root
// Assignments already read; any other is read by id. A conversation whose
// assignment could not be read is left out and the first error is returned
// beside what the others said.
func (s *Service) BoardTitles(ctx context.Context, projectPath, assistant string, conversations []string,
	known []orchestrator.RootAssignment) (map[string]ownrecords.BoardTitle, error) {
	out := map[string]ownrecords.BoardTitle{}
	if s.runtime.Store == nil || s.runtime.Broker == nil || len(conversations) == 0 {
		return out, nil
	}
	ids, err := s.runtime.Store.Work.Assignments.WorkV2RootAssignmentsForSessions(ctx, projectPath, assistant, conversations)
	if err != nil {
		return out, err
	}
	labels := make(map[string]orchestrator.RootAssignment, len(known))
	for _, a := range known {
		labels[a.ID] = a
	}
	var first error
	for conversation, id := range ids {
		root, ok := labels[id]
		if !ok {
			a, err := s.runtime.Broker.RootAssignmentByID(ctx, id)
			if err != nil {
				if first == nil {
					first = err
				}
				continue
			}
			root = a
			labels[id] = a
		}
		if root.Label != "" {
			out[conversation] = ownrecords.BoardTitle{Assistant: assistant, ConversationID: conversation,
				Label: root.Label, AgentNamed: root.AgentNamed}
		}
	}
	return out, first
}

// boardTitleErrorLogged keeps an unreadable Board from writing one line per
// poll of the session list.
var boardTitleErrorLogged atomic.Bool

// OwnBoardTitles is BoardTitles for every conversation on screen: one read
// per assistant, whatever the number of rows. A row with no conversation id
// asks nothing. A Board that cannot be read costs the rows this rung only —
// they keep the names they had before it existed — so it is not counted as
// this daemon's records missing, which would hold every row's closing.
func (s *Service) OwnBoardTitles(ctx context.Context, lives []ownrecords.Live, known []orchestrator.RootAssignment) []ownrecords.BoardTitle {
	byAssistant := map[string][]string{}
	seen := map[string]bool{}
	for _, l := range lives {
		key := l.Assistant + "\x01" + l.ConversationID
		if l.Assistant == "" || l.ConversationID == "" || seen[key] {
			continue
		}
		seen[key] = true
		byAssistant[l.Assistant] = append(byAssistant[l.Assistant], l.ConversationID)
	}
	out := []ownrecords.BoardTitle{}
	for assistant, conversations := range byAssistant {
		titles, err := s.BoardTitles(ctx, "", assistant, conversations, known)
		if err != nil && boardTitleErrorLogged.CompareAndSwap(false, true) {
			log.Printf("sessions: Board titles for %s: %v", assistant, err)
		}
		for _, title := range titles {
			out = append(out, title)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Assistant != out[j].Assistant {
			return out[i].Assistant < out[j].Assistant
		}
		return out[i].ConversationID < out[j].ConversationID
	})
	return out
}
