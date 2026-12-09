package sessionlifecycle

import (
	"net/http"
	"sort"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// CallbackShellPrefix identifies a broker callback in the Session shell list.
const CallbackShellPrefix = daemonports.CallbackShellPrefix

func callbackShell(record brokerstate.Record, places map[string]heavySlotPlace) contract.SessionShell {
	cb := record.Callback
	phase := "queued"
	if !cb.StartedAt.IsZero() {
		phase = "running"
	}
	if p, ok := places[record.ID]; ok {
		phase = p.Phase()
	}
	if record.State.Terminal() {
		phase = string(record.State)
	}
	row := contract.SessionShell{ID: CallbackShellPrefix + record.ID, Kind: "callback", What: record.Title, Command: dispatchsvc.CallbackCommand(record), Directory: cb.Dir, At: record.CreatedAt.Unix(), State: phase}
	if !cb.StartedAt.IsZero() {
		row.StartedAt = cb.StartedAt.Unix()
	}
	return row
}

// CallbackShells is each root's live callbacks, newest first, from tasks
// already read: every live task must be among them.
func (s *Service) CallbackShells(records []brokerstate.Record, bad []outboxsvc.Unreadable, err error,
	places map[string]heavySlotPlace) (map[string][]contract.SessionShell, bool) {
	out := map[string][]contract.SessionShell{}
	if err != nil || len(bad) > 0 {
		return nil, false
	}
	live := []brokerstate.Record{}
	for _, r := range records {
		if r.Kind == dispatchsvc.TaskKindCallback && r.Callback != nil && r.Root != nil && !r.State.Terminal() {
			live = append(live, r)
		}
	}
	sort.SliceStable(live, func(i, j int) bool { return live[i].CreatedAt.After(live[j].CreatedAt) })
	for _, r := range live {
		out[r.Root.SessionID] = append(out[r.Root.SessionID], callbackShell(r, places))
	}
	return out, true
}

func (s *Service) SessionCallbackOutput(w http.ResponseWriter, r *http.Request, sessionID, shellID string) {
	if s.runtime.Broker == nil {
		httptransport.WriteRefusal(w, http.StatusNotFound, "not_found", "This daemon has no background callback.")
		return
	}
	item, err := s.runtime.Actions().Find(r.Context(), sessionID)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return
	}
	record, out, err := s.runtime.Broker.Dispatch.ReadCallbackOutput(r.Context(), strings.TrimPrefix(shellID, CallbackShellPrefix), item.ConversationID)
	if err != nil {
		daemonports.WriteBrokerError(w, err)
		return
	}
	_, _, places := s.RunningHeavyCallback(r.Context())
	httptransport.WriteJSON(w, contract.ShellOutputReply{Shell: callbackShell(record, places), Text: out.Text, Truncated: out.Truncated, Ended: record.State.Terminal(), Signature: out.Signature})
}
