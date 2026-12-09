package projectassistantstore

import (
	"context"
	"strings"
	"time"

	rootapp "github.com/sainteye/clawdline/internal/app"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// OfferSecretHandoff stores a one-time Secret Handoff card in the Bot's main
// chat. In v1 it is admitted only from an active main-chat turn with person
// authority (never peer-request workers, hidden Bots, routines, rooms, or
// network turns). It never holds any secret value.
func (s *Store) OfferSecretHandoff(ctx context.Context, fence pa.Fence, turnID string, q pa.RequestSecretInput, at time.Time) (pa.PermissionOffer, error) {
	if err := pa.CheckRequestSecret(q); err != nil {
		return pa.PermissionOffer{}, err
	}
	unlock := s.lockExchange(fence.Key)
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	defer tx.Rollback()
	a, err := load(ctx, tx, fence.Key)
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	if a.Bot.Hidden || a.BackgroundOwner != nil {
		return pa.PermissionOffer{}, failure(pa.ScopeDenied, "secret_handoff_owner")
	}
	t, err := exchangeActive(a, fence, turnID)
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	if pa.IsPeerRequest(t.Origin) || t.Room != nil || t.Network != nil || t.RoutineRunID != "" {
		return pa.PermissionOffer{}, failure(pa.ScopeDenied, "secret_handoff_origin")
	}
	turns := make([]pa.Turn, 0, len(a.Turns))
	for _, row := range a.Turns {
		turns = append(turns, row)
	}
	if len(pa.PersonMessageIDs(t, turns)) == 0 {
		return pa.PermissionOffer{}, failure(pa.ScopeDenied, "secret_handoff_origin")
	}
	title := strings.TrimSpace(q.Title)
	label := strings.TrimSpace(q.Label)
	reason := strings.TrimSpace(q.Reason)
	id := pa.SecretHandoffOfferID(t.ID, label, reason)
	if old, ok := a.Permissions[id]; ok {
		return old, nil
	}
	pending := 0
	for _, p := range a.Permissions {
		if (p.Kind == pa.DecisionOfferKind || p.Kind == pa.SecretHandoffOfferKind) && openPermission(p, at) {
			pending++
		}
	}
	if pending >= pa.MaxDecisionOffersPerBot {
		return pa.PermissionOffer{}, failure(pa.CapacityFull, "decision_offers")
	}
	req := pa.SecretHandoffRequest{
		Title:         title,
		Label:         label,
		Reason:        reason,
		RequestTurnID: t.ID,
	}
	offer := pa.PermissionOffer{
		ID:               id,
		NativeRequestID:  id,
		Kind:             pa.SecretHandoffOfferKind,
		SecretHandoff:    &req,
		Fence:            exchangeFence(a),
		AnchorMessageSeq: a.Conversation.LastMessageSeq,
		ExpiresAt:        at.Add(rootapp.MaxSecretHandoffSeconds * time.Second),
		State:            pa.PermissionPending,
	}
	m := exchangeMutation(a, id+"-secret-offer", at, nil, nil)
	m.Permissions = []pa.PermissionOffer{offer}
	copyOffer := offer
	m.Events = append(m.Events, pa.Event{
		Version: pa.ContractVersion, ID: id + "-offered", At: at, Fence: offer.Fence,
		Kind: pa.PermissionOffered, Permission: &copyOffer,
	})
	if err = exchangeApply(ctx, tx, &a, m); err != nil {
		return pa.PermissionOffer{}, err
	}
	return offer, s.commitRoster(ctx, tx, fence.Key.MachineID)
}

// MarkSecretHandoffUsed records that a submitted Bot Secret Handoff was
// claimed once over the local loopback receiver.
func (s *Store) MarkSecretHandoffUsed(ctx context.Context, key pa.BotKey, offerID string, at time.Time) (pa.PermissionOffer, error) {
	unlock := s.lockExchange(key)
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	defer tx.Rollback()
	a, err := load(ctx, tx, key)
	if err != nil {
		return pa.PermissionOffer{}, err
	}
	offer, ok := a.Permissions[offerID]
	if !ok || offer.Kind != pa.SecretHandoffOfferKind || offer.SecretHandoff == nil {
		return pa.PermissionOffer{}, failure(pa.NotFound, "secret_handoff_offer")
	}
	if offer.SecretHandoff.Status == pa.SecretHandoffStatusUsed {
		return offer, nil
	}
	req := *offer.SecretHandoff
	req.Status = pa.SecretHandoffStatusUsed
	usedAt := at.UTC()
	req.UsedAt = &usedAt
	offer.SecretHandoff = &req
	offer.State = pa.PermissionResolved
	m := exchangeMutation(a, offer.ID+"-secret-used", at, nil, nil)
	m.Permissions = []pa.PermissionOffer{offer}
	copyOffer := offer
	m.Events = append(m.Events, pa.Event{
		Version: pa.ContractVersion, ID: offer.ID + "-used", At: at, Fence: offer.Fence,
		Kind: pa.PermissionAnswered, Permission: &copyOffer,
	})
	if err = exchangeApply(ctx, tx, &a, m); err != nil {
		return pa.PermissionOffer{}, err
	}
	return offer, s.commitRoster(ctx, tx, key.MachineID)
}
