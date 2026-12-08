package projectassistant

import (
	"context"
	"fmt"
	"sort"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// LibraryPruneRequest asks to delete the Library files of every message sent
// more than Days days ago. DryRun counts them without changing anything.
type LibraryPruneRequest struct {
	Command pa.Command
	Days    int
	DryRun  bool
}

// LibraryPrunePlan is what a Library deletion marked and which stored bytes
// the caller may reclaim. Dead holds every deleted reference, including those
// an earlier run marked, so a retry finishes bytes a failed removal left;
// Live holds every reference still shown, whose bytes must stay.
type LibraryPrunePlan struct {
	Selected  int
	Remaining int
	Started   time.Time
	Dead      []pa.LibraryFile
	Live      []pa.LibraryFile
}

// LibraryAccess authorizes reading the Bot's Library storage.
func (s *Service) LibraryAccess(ctx context.Context, key pa.BotKey) error {
	_, err := readViewAuthority(ctx, s, key)
	return err
}

// PruneLibrary marks the files of messages older than the cutoff deleted in
// one commit, announcing each changed message so open chats show the file is
// gone. It removes no bytes: the caller reclaims Dead after the commit, so a
// crash can leave bytes behind but never a shown card without its file.
// It is only ever started by the person; nothing schedules it.
func (s *Service) PruneLibrary(ctx context.Context, q LibraryPruneRequest) (LibraryPrunePlan, error) {
	var plan LibraryPrunePlan
	a, err := s.authorize(ctx, q.Command.Key, true)
	if err != nil {
		return plan, err
	}
	if !pa.ValidLibraryPruneDays(q.Days) {
		return plan, serviceFailure(pa.Invalid, "older_than_days")
	}
	c, err := canonicalCommand(q.Command, pa.LibraryPruneOperation, a.PrincipalID, struct {
		Days   int  `json:"days"`
		DryRun bool `json:"dry_run"`
	}{q.Days, q.DryRun})
	if err != nil {
		return plan, err
	}
	x, err := s.opts.Repository.Export(ctx, c.Key)
	if err != nil {
		return plan, err
	}
	plan.Started = s.opts.Clock()
	cutoff := plan.Started.Add(-time.Duration(q.Days) * 24 * time.Hour)
	if !q.DryRun {
		prior, e := s.replay(ctx, c)
		if e != nil {
			return plan, e
		}
		if prior != nil {
			if _, e = authorizeEffect(ctx, s, c.Key, true, a); e != nil {
				return plan, e
			}
			fmt.Sscanf(prior.ResourceID, "library:%d:%d", &plan.Selected, &plan.Remaining)
			plan.Dead, plan.Live = libraryReferences(x, nil)
			return plan, nil
		}
	}
	chosen := libraryCandidates(x, cutoff)
	if len(chosen) > pa.MaxLibraryPruneMessages {
		for _, m := range chosen[pa.MaxLibraryPruneMessages:] {
			plan.Remaining += len(pa.MessageLibraryFiles(m))
		}
		chosen = chosen[:pa.MaxLibraryPruneMessages]
	}
	marked := map[string]bool{}
	for _, m := range chosen {
		marked[m.ID] = true
		for _, f := range pa.MessageLibraryFiles(m) {
			if !f.Deleted() {
				plan.Selected++
			}
		}
	}
	plan.Dead, plan.Live = libraryReferences(x, marked)
	if q.DryRun || len(chosen) == 0 {
		return plan, nil
	}
	ids := make([]string, 0, len(chosen))
	events := make([]pa.Event, 0, len(chosen))
	for _, m := range chosen {
		deleted, _ := pa.DeleteLibraryFiles(m)
		shown := DisplayArtifactMessage(deleted, x.ArtifactTitles)
		ids = append(ids, m.ID)
		events = append(events, pa.Event{Version: pa.ContractVersion, ID: s.opts.ID(), Fence: m.Fence, Kind: pa.FilesDeleted, Message: &shown, At: plan.Started})
	}
	if _, err = authorizeEffect(ctx, s, c.Key, true, a); err != nil {
		return plan, err
	}
	resource := fmt.Sprintf("library:%d:%d", plan.Selected, plan.Remaining)
	if _, err = s.opts.Repository.Commit(ctx, Mutation{Command: c, ExpectedVersion: x.Bot.Version, DeleteLibraryFiles: ids, Receipt: pa.Receipt{ID: s.opts.ID(), State: pa.EffectDelivered, ResourceID: resource}, Events: events}); err != nil {
		return LibraryPrunePlan{}, err
	}
	return plan, nil
}

// libraryCandidates are the Bot's own chat messages sent before cutoff that
// still show a file, oldest first. Group-room messages keep their pictures in
// the room, and a message whose turn is still queued or running is in use.
func libraryCandidates(x Export, cutoff time.Time) []pa.Message {
	room := pa.RoomTurnIDs(x.Turns)
	busy := map[string]bool{}
	for _, t := range x.Turns {
		if t.State == pa.TurnQueued || t.State == pa.TurnRunning {
			busy[t.ID] = true
		}
	}
	var out []pa.Message
	for _, m := range x.Messages {
		if room[m.TurnID] || busy[m.TurnID] || !m.At.Before(cutoff) {
			continue
		}
		for _, f := range pa.MessageLibraryFiles(m) {
			if !f.Deleted() {
				out = append(out, m)
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// libraryReferences splits every stored-file reference into deleted ones and
// shown ones, treating the messages in marking as already deleted.
func libraryReferences(x Export, marking map[string]bool) (dead, live []pa.LibraryFile) {
	for _, m := range x.Messages {
		for _, f := range pa.MessageLibraryFiles(m) {
			if f.Deleted() || marking[m.ID] {
				dead = append(dead, f)
			} else {
				live = append(live, f)
			}
		}
	}
	return dead, live
}
