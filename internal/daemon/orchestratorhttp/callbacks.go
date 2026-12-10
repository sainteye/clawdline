package orchestratorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// brokerCallback is POST /v1/orchestrator/callbacks: a root hands a command
// to the daemon and ends its turn; the command's exit wakes it with the same
// completion notice a finished child sends (orchestrator/callback.go).
//
// It needs the orchestrator token, as a dispatch does. That is no new
// privilege: the same token already starts children that run any command.
func (s *Service) brokerCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "A callback is started with POST.")
		return
	}
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "Starting a callback needs the orchestrator token.")
		return
	}
	var body struct {
		BotBindingID   string            `json:"bot_binding_id"`
		TaskID         string            `json:"task_id"`
		Intent         string            `json:"intent"`
		Title          string            `json:"title"`
		Argv           []string          `json:"argv"`
		Dir            string            `json:"dir"`
		Env            map[string]string `json:"env"`
		TimeoutMinutes int               `json:"timeout_minutes"`
		WorkID         string            `json:"work_id"`
		Root           struct {
			SessionID string `json:"session_id"`
			Assistant string `json:"assistant"`
			Label     string `json:"label"`
		} `json:"root"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		httptransport.WriteRawRefusal(w, http.StatusBadRequest, "bad_request",
			"The body is {task_id, intent?, title, argv, dir, env?, timeout_minutes?, work_id?, bot_binding_id?, root?: {session_id, assistant}}: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	out, err := s.broker().Dispatch.StartCallback(ctx, dispatchsvc.CallbackRequest{
		TaskID: body.TaskID, BotBindingID: body.BotBindingID, Intent: body.Intent, Title: body.Title, Argv: body.Argv, Dir: body.Dir, Env: body.Env,
		TimeoutMinutes: body.TimeoutMinutes, WorkID: body.WorkID,
		Root: model.RootRef{SessionID: body.Root.SessionID, Assistant: body.Root.Assistant, Label: body.Root.Label},
	})
	if err != nil {
		daemonports.WriteWorkCommunicationRefusal(w, err, "callback")
		return
	}
	httptransport.WriteJSON(w, contract.BrokerDispatchResult{
		OK: true, Task: s.TaskRow(ctx, out.Record), Replayed: out.Replayed, Warnings: daemonports.BrokerWarnings(out.Warnings),
	})
}
