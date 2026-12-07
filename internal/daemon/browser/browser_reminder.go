package browser

import (
	"net/http"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/daemon/workv2"
	"github.com/sainteye/clawdline/internal/productcopy"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// browserReminderRoute saves an explicitly requested reminder on the same Session.
// It uses the existing durable Note and idempotency boundaries; it starts no browser.
func (s *Service) browserReminderRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST only")
		return
	}
	actor, ok := daemonports.RequirePersonWorkV2(w, r)
	if !ok {
		return
	}
	var body struct {
		Conversation string `json:"conversation"`
	}
	raw, ok := daemonports.ReadWorkV2Body(w, r, &body)
	if !ok {
		return
	}
	if s.broker == nil || s.store == nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "session_unresolved", "The live Session registry is unavailable.")
		return
	}
	live, err := s.broker.LiveSession(r.Context(), body.Conversation)
	if err != nil {
		workv2.WriteHumanInterventionIdentityError(w, err)
		return
	}
	lang := daemonports.ProductLanguage(s.cfg.Dir)
	note := app.CreateHumanIntervention{SourceConversation: body.Conversation, SourceLabel: "Clawdline", TargetConversation: body.Conversation, TargetSession: live.ID,
		Kind: "browser", Title: productcopy.Format(lang, "browser.reminder.title", nil), Summary: productcopy.Format(lang, "browser.reminder.summary", nil), Action: productcopy.Format(lang, "browser.reminder.action", nil), Reason: productcopy.Format(lang, "browser.reminder.reason", nil), RequestedByPerson: true}
	workv2.WritePersonSessionNote(w, r, s.store, actor, raw, note)
}
