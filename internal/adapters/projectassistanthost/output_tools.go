package projectassistanthost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// bindOutputTool enables the tool that publishes a file or an HTML artifact into the chat.
func (s *toolScope) bindOutputTool(tools *NativeWork) {
	tools.caps.output = true
}

func (w NativeWork) PublishOutput(ctx context.Context, id string, request app.OutputRequest) (pa.Output, error) {
	if !w.caps.output || w.scope == nil {
		return pa.Output{}, failure(pa.Disabled, "output_tools")
	}
	s := w.scope
	h, q, turn, turnID, r, bound, journal := s.h, s.q, s.turn, s.turnID, s.r, s.bound, s.journal
	if turn.Origin == pa.NetworkRequestOrigin || turn.Origin == pa.BotRequestOrigin &&
		(request.HTML || request.Artifact != "" || request.Notify != nil || request.Title != "") {
		return pa.Output{}, failure(pa.ScopeDenied, "bot_request_output")
	}
	ctx, cancel, e := bound(ctx)
	if e != nil {
		return pa.Output{}, e
	}
	defer cancel()
	if e = journal(ctx, "output"); e != nil {
		return pa.Output{}, e
	}
	if id == "" || len(id) > pa.MaxNameRunes || request.Path == "" || !request.HTML && request.Notify != nil {
		return pa.Output{}, failure(pa.Invalid, "output_request")
	}
	payload, _ := json.Marshal(struct {
		Request app.OutputRequest
		HTML    bool
	}{request, request.HTML})
	digest := sha256.Sum256(payload)
	requestHash := hex.EncodeToString(digest[:])
	identity := sha256.Sum256([]byte(turnID + "\x00" + id))
	outputID := hex.EncodeToString(identity[:])
	x, e := h.store.Export(ctx, q.Bot.Key)
	if e != nil {
		return pa.Output{}, e
	}
	for _, m := range x.Messages {
		if m.Output != nil && m.Output.ID == outputID {
			if m.Output.RequestHash != requestHash {
				return pa.Output{}, failure(pa.IdempotencyConflict, "output_request")
			}
			return *m.Output, nil
		}
	}
	name := request.Name
	if name == "" {
		name = filepath.Base(request.Path)
	}
	artifactID := ""
	if request.HTML {
		artifactID = request.Artifact
		name = strings.TrimSpace(request.Title)
		if artifactID != "" {
			found := false
			for _, o := range app.PublishedOutputs(x.DisplayMessages()) {
				if o.ArtifactID == artifactID {
					found = true
					if name == "" {
						name = o.Name
					}
					break
				}
			}
			if !found {
				return pa.Output{}, failure(pa.NotFound, "artifact")
			}
		} else {
			artifactID = outputID
		}
	}
	if request.HTML && !pa.ArtifactTitle(name) || !request.HTML && !pa.OutputName(name) {
		return pa.Output{}, failure(pa.Invalid, "output_name")
	}
	if turn.Origin == pa.BotRequestOrigin && pa.PeerPictureMediaType(name) == "" {
		return pa.Output{}, failure(pa.ScopeDenied, "bot_request_output")
	}
	check := func() error {
		c, done, err := bound(ctx)
		if err != nil {
			return err
		}
		defer done()
		return c.Err()
	}
	blobKey := q.Bot.Key
	if s.taskOwner.BotID != "" && turn.RoutineRunID != "" {
		// Store routine worker output blobs under the parent Bot so mirrored
		// cards in the main chat resolve natively and survive worker pruning.
		blobKey = s.taskOwner
	}
	out, e := h.o.Outputs.Snapshot(ctx, blobKey, q.Directory, request.Path, request.HTML, check)
	if e != nil {
		return out, e
	}
	published := false
	defer func() {
		if !published {
			// A lost SQL commit acknowledgement is not proof of rollback.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.o.Limits.CleanupTimeout)
			defer cancel()
			saved, err := h.store.Export(cleanup, q.Bot.Key)
			if err != nil {
				return
			}
			for _, m := range saved.Messages {
				if m.Output != nil && m.Output.SnapshotID == out.SnapshotID {
					return
				}
			}
			_ = h.o.Outputs.Discard(blobKey, out)
		}
	}()
	out.ID, out.Name = outputID, name
	out.ArtifactID = artifactID
	out.Quiet = request.HTML && request.Artifact != "" && request.Notify != nil && !*request.Notify
	out.RequestHash = requestHash
	if turn.Origin == pa.BotRequestOrigin {
		if e = pa.CheckPeerPicture(turn, out); e != nil {
			return pa.Output{}, e
		}
		_, mediaType, err := h.o.Outputs.Picture(ctx, blobKey, out)
		if err != nil {
			return pa.Output{}, err
		}
		if mediaType != pa.PeerPictureMediaType(out.Name) {
			return pa.Output{}, failure(pa.Invalid, "bot_request_picture_type")
		}
	}
	event := app.ProtocolEvent{ID: "output-" + id, Fence: q.Binding.Fence, TurnID: turnID, Message: name, Output: &out}
	if e = h.prepareOutputEvent(ctx, turn.Room, &event, check); e != nil {
		return pa.Output{}, e
	}
	e = r.Publish(ctx, event)
	published = e == nil
	return out, e
}

func (w NativeWork) ListArtifacts(ctx context.Context) ([]app.ArtifactInfo, error) {
	if !w.caps.artifacts || w.scope == nil {
		return nil, failure(pa.Disabled, "output_tools")
	}
	s := w.scope
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return nil, e
	}
	defer cancel()
	if e = s.journal(ctx, "artifacts"); e != nil {
		return nil, e
	}
	x, e := s.h.store.Export(ctx, s.q.Bot.Key)
	if e != nil {
		return nil, e
	}
	out := []app.ArtifactInfo{}
	for _, o := range app.PublishedOutputs(x.DisplayMessages()) {
		if o.ArtifactID != "" {
			path, err := s.h.o.Outputs.Path(s.q.Bot.Key, o)
			if err != nil {
				return nil, err
			}
			out = append(out, app.ArtifactInfo{Output: o, Path: path})
		}
	}
	return out, nil
}
