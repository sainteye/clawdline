package sessions

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// ownedProtocolImages is a Gemini or Grok Session whose history this daemon
// keeps: its pictures are bound to the next reply in that history.
func ownedProtocolImages(row session.Session) bool {
	return row.Backend == session.BackendOwned && row.Binding == session.BindingProtocol &&
		(row.Assistant == session.AssistantAntigravity || row.Assistant == session.AssistantGrok)
}

// Keep artifact liveness dynamic at the shared HTTP projection boundary. Stored
// native text and its generation stay intact; markers inside fences stay text.
func (p pictures) projectOwnedPictureMarkers(rows []contract.TranscriptEntry, now time.Time) {
	for i := range rows {
		if rows[i].Role != "assistant" {
			continue
		}
		text, ids := transcript.AssistantImageMarkers(rows[i].Text)
		if len(ids) > 0 {
			rows[i].Text = strings.TrimSpace(text)
			for _, image := range p.wireArtifacts(transcript.Entry{ArtifactIDs: ids}, now) {
				if !slices.ContainsFunc(rows[i].Artifacts, func(a contract.ImageArtifact) bool { return a.ID == image.ID }) {
					rows[i].Artifacts = append(rows[i].Artifacts, image)
				}
			}
		}
	}
}

func (p pictures) showOwnedPictures(ctx context.Context, h httptransport.SessionOwnedHistory, item session.Session, rows []contract.TranscriptEntry, now time.Time) {
	p.projectOwnedPictureMarkers(rows, now)
	if p.store == nil {
		return
	}
	record, _, err := h.ImageAddress(ctx, item)
	if err != nil {
		return
	}
	generation := record[strings.LastIndex(record, ":")+1:]
	for _, picture := range p.store.ShownIn(record, now) {
		anchor := picture.Anchor
		if anchor < 0 {
			anchor, err = h.ImageReplyOrdinal(ctx, item, record, picture.Offset)
			if err != nil || anchor < 0 {
				continue
			}
			p.store.SetAnchor(picture.ID, anchor)
		}
		for i := range rows {
			row := &rows[i]
			if row.Role != "assistant" {
				continue
			}
			if row.ID != "acp2:"+generation+":"+strconv.FormatInt(anchor, 10) {
				continue
			}
			if !slices.ContainsFunc(row.Artifacts, func(a contract.ImageArtifact) bool { return a.ID == picture.ID }) {
				row.Artifacts = append(row.Artifacts, p.resolve(picture.ID, now))
			}
			break
		}
	}
}
