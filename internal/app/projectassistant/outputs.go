package projectassistant

import (
	"context"
	"strings"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type OutputReader interface {
	Chunk(context.Context, pa.BotKey, pa.Output, int64) ([]byte, error)
}

// OutputLookup resolves one committed Bot publication without exporting the
// Bot's full event and receipt journal.
type OutputLookup interface {
	ResolveOutput(ctx context.Context, key pa.BotKey, conversation, message, id, artifact string) (pa.Output, string, error)
}

type OutputRead struct {
	Output    pa.Output
	MessageID string
	BlobKey   pa.BotKey
	Source    pa.SourceStatus
	Check     func(context.Context) error
}

// Output resolves only publications already committed to this conversation.
// Artifact reads follow the newest whole publication; files require their exact card.
func (s *Service) Output(ctx context.Context, key pa.BotKey, conversation, message, id, artifact string) (OutputRead, error) {
	ctx, _, err := backgroundChannel(ctx, s, key)
	if err != nil {
		return OutputRead{}, err
	}
	a, err := readViewAuthority(ctx, s, key)
	if err != nil {
		return OutputRead{}, err
	}
	var resolved pa.Output
	var messageID string
	if lookup, ok := s.opts.Repository.(OutputLookup); ok {
		resolved, messageID, err = lookup.ResolveOutput(ctx, key, conversation, message, id, artifact)
		if err != nil {
			return OutputRead{}, err
		}
	} else {
		x, e := s.opts.Repository.Export(ctx, key)
		if e != nil {
			return OutputRead{}, e
		}
		if x.Bot.Key != key || x.Conversation.ID != conversation {
			return OutputRead{}, serviceFailure(pa.ScopeDenied, "output_conversation")
		}
		var found *pa.Message
		roomTurns := pa.RoomTurnIDs(x.Turns)
		for i := len(x.Messages) - 1; i >= 0; i-- {
			if roomTurns[x.Messages[i].TurnID] {
				continue
			}
			projected := DisplayArtifactMessage(x.Messages[i], x.ArtifactTitles)
			m := &projected
			if m.Output == nil {
				continue
			}
			if artifact != "" && m.Output.ArtifactID == artifact || artifact == "" && m.ID == message && m.Output.ID == id {
				found = m
				break
			}
		}
		if found == nil {
			return OutputRead{}, serviceFailure(pa.NotFound, "output_message")
		}
		if found.Kind != pa.AssistantMessage || found.Fence.Key != key || found.Fence.ConversationID != conversation || found.Fence.Project != x.Bot.Project {
			return OutputRead{}, serviceFailure(pa.ScopeDenied, "output_message")
		}
		if found.Output.Deleted {
			return OutputRead{}, serviceFailure(pa.NotFound, "output_deleted")
		}
		if err = pa.ValidateOutput(*found.Output); err != nil {
			return OutputRead{}, err
		}
		resolved, messageID = *found.Output, found.ID
	}
	binding := readViewBinding(a)
	check := func(ctx context.Context) error {
		ctx, _, e := backgroundChannel(ctx, s, key)
		if e != nil {
			return e
		}
		current, e := readViewAuthority(ctx, s, key)
		if e != nil {
			return e
		}
		if readViewBinding(current) != binding {
			return serviceFailure(pa.Revoked, "output_authority_changed")
		}
		b, e := s.opts.Repository.Bot(ctx, key)
		if e != nil {
			return e
		}
		if b.ConversationID != conversation {
			return serviceFailure(pa.ScopeDenied, "output_conversation")
		}
		return ctx.Err()
	}
	blobKey := key
	if ownerKey := routineOwnerKey(ctx, s.opts.Repository, key); ownerKey != key && strings.HasPrefix(conversation, "routine-") {
		blobKey = ownerKey
	}
	return OutputRead{Output: resolved, MessageID: messageID, BlobKey: blobKey, Source: a.Source, Check: check}, check(ctx)
}

// PublishedOutputs is shared by the execution-bound list tool and library projections.
func PublishedOutputs(messages []pa.Message) []pa.Output {
	items := []pa.Output{}
	seen := map[string]bool{}
	for i := len(messages) - 1; i >= 0; i-- {
		o := messages[i].Output
		if o == nil {
			continue
		}
		id := o.ID
		if o.ArtifactID != "" {
			id = o.ArtifactID
		}
		if !seen[id] {
			seen[id] = true
			// A deleted publication hides every older version of it too.
			if !o.Deleted {
				items = append(items, *o)
			}
		}
	}
	return items
}
