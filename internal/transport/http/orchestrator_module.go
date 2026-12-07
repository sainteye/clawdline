package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/workflowlaunch"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/coordinator"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
	"github.com/sainteye/clawdline/internal/domain/work"
	"github.com/sainteye/clawdline/internal/productcopy"
	"github.com/sainteye/clawdline/skills"
)

// callbackDaemonEnv captures this daemon's installation-target environment so
// handed-off commands (such as dev install) operate on the same state dir,
// install root, XDG directories, and daemon port as the accepting daemon.
func (s *Server) callbackDaemonEnv() map[string]string {
	env := map[string]string{}
	if s.cfg.Dir != "" {
		env["CLAWDLINE_NEXT_DIR"] = s.cfg.Dir
	}
	if s.cfg.Port > 0 {
		env["CLAWDLINE_NEXT_PORT"] = strconv.Itoa(s.cfg.Port)
	} else if v := os.Getenv("CLAWDLINE_NEXT_PORT"); v != "" {
		env["CLAWDLINE_NEXT_PORT"] = v
	}
	if s.cfg.Host != "" {
		env["CLAWDLINE_NEXT_HOST"] = s.cfg.Host
	}
	for _, k := range []string{
		"CLAWDLINE_NEXT_INSTALL_ROOT",
		"CLAWDLINE_NEXT_BIN_DIR",
		"XDG_CONFIG_HOME",
		"XDG_DATA_HOME",
		"XDG_STATE_HOME",
		"XDG_RUNTIME_DIR",
	} {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	return env
}

func workArgumentDetails(code string) map[string]any {
	field, next := workCommunicationRemedy("request", code)
	return map[string]any{"field": field, "next_step": next}
}

// writeWorkCommunicationRefusal preserves typed broker refusals while adding
// enough context for a caller to correct or safely retry the command.
func writeWorkCommunicationRefusal(w http.ResponseWriter, err error, operation string) {
	var ref orchestrator.Refusal
	if !errors.As(err, &ref) {
		writeBrokerError(w, err)
		return
	}
	extra := map[string]any{}
	for key, value := range ref.Extra {
		extra[key] = value
	}
	field, next := workCommunicationRemedy(operation, ref.Code)
	if _, has := extra["field"]; !has {
		extra["field"] = field
	}
	if _, has := extra["next_step"]; !has {
		extra["next_step"] = next
	}
	ref.Extra = extra
	writeBrokerRefusal(w, ref)
}

func workCommunicationRemedy(operation, code string) (field, next string) {
	switch code {
	case "forbidden", "unauthorized":
		return "credential", "Use the authenticated Clawdline command from the original Session. / 請回到原工作階段執行有憑證的 Clawdline 指令。"
	case "not_found", "task_unreadable":
		return "task_id", "Verify the task ID and read its current state with clawdline task show. / 請核對任務 ID，再用 clawdline task show 查看狀態。"
	case "result_not_written", "result_rejected", "result_unreadable", "work_report_missing":
		return "result", "Use the task directory and run clawdline task finish with the current report instructions. / 請到任務目錄依本輪指示執行 clawdline task finish。"
	case "work_report_round", "work_continuation_disabled", "already_done", "work_close_amendment":
		return "report_round", "Check the last task result. To change only the close decision for a finished Bot task, use clawdline session report --task-dir <dir> --close-revision <revision> --summary \"Ready to close.\" --close ready. / 請查看最後一份結果。只需更正已完成 Bot 任務的關閉決策時，請在原工作階段執行上述指令。"
	case "work_close_invalid":
		return "close", "Use ready, or keep with a reason and optional until landing. / 請選 ready，或選 keep 並附原因，必要時指定等到落地。"
	case "work_landing_invalid":
		return "landing", "Pass the full commit ID from a clean checkout. / 請在乾淨的工作目錄提供完整 commit ID。"
	case "child_session":
		return "session", "Report the current task round with clawdline task finish. / 請用 clawdline task finish 回報目前的任務輪次。"
	case "session_unbound", "session_not_found":
		return "session", "Run from the original open Session after its conversation is identified. / 請等 daemon 辨識對話後，回到原本開著的工作階段執行。"
	case "bot_turn_ended", "bot_callback_origin_refused", "bot_callback_peer_request_refused", "bot_callback_restart_recovery_refused", "bot_callback_routine_refused":
		return "root.session_id", "Start the callback from an active turn with the required permission. / 請從具備權限且進行中的回合啟動 callback。"
	case "bot_callback_not_granted", "bot_dispatch_unavailable":
		return "callback_permission", "Check that the Bot belongs to an enabled repository Project and can execute commands. / 請確認 Bot 所屬的儲存庫專案已啟用，且 Bot 可執行指令。"
	case "bot_callback_cross_project_refused", "callback_dir_unavailable":
		return "dir", "Use an available directory in the Bot's own repository or linked worktree. / 請使用 Bot 自己的儲存庫或連結工作樹中的可用目錄。"
	case "callback_capacity":
		return "callback_capacity", "Wait for a callback to finish before retrying. / 請等一個 callback 完成後再重試。"
	case "callback_conflict", "intent_conflict", "task_exists":
		return "task_id", "Replay the same request under its original ID, or use a different ID for a new command. / 同一請求請用原 ID 和原參數，新的指令才使用新 ID。"
	case "root_session_required":
		return "root.session_id", "Use the calling Session's conversation ID. / 請使用呼叫端工作階段的對話 ID。"
	case "root_assistant_required":
		return "root.assistant", "Use the assistant attached to the calling Session. / 請填呼叫端工作階段所用的助理。"
	case "no_callback_capability":
		return "callback", "Use a machine that supports tracked background commands. / 請使用支援可追蹤背景指令的機器。"
	default:
		return operation, "Check the daemon's reason and the original request before retrying. / 重試前請核對 daemon 回傳的原因及原始請求。"
	}
}

// DecodeClosed reads a closed JSON body whose keys must all be in allowed.
func DecodeClosed(w http.ResponseWriter, r *http.Request, into any, allowed ...string) bool {
	return decodeClosed(w, r, into, allowed...)
}

// BrokerWarnings converts broker warnings to their wire form.
func BrokerWarnings(in []orchestrator.Warning) []contract.BrokerWarning { return brokerWarnings(in) }

// OrchestratorBroker is the broker the coordination route modules bind to.
func (s *Server) OrchestratorBroker() *orchestrator.Broker { return s.broker }

var runsByServer sync.Map // *Server -> *app.Runs

// runs is this server's run keeper.
func (s *Server) runs() *app.Runs {
	if r, ok := runsByServer.Load(s); ok {
		return r.(*app.Runs)
	}
	got, _ := runsByServer.LoadOrStore(s, &app.Runs{Store: s.store})
	return got.(*app.Runs)
}

// personPrincipal is the credential a person wrote with: this Mac's own
// browser, or a paired device.
func personPrincipal(r *http.Request) string {
	v := accessOf(r).verdict
	if v.Local {
		return "local"
	}
	return "device:" + v.Device
}

// issueRun records the run of a message a person just had typed into sess.
// The bytes are already typed, so a run that could not be recorded is
// logged and the send still succeeds; the session then has no run to relay
// that message under, which is the refusal side, never the believing one.
func (s *Server) issueRun(ctx context.Context, r *http.Request, sess session.Session, text string) {
	if s.store == nil {
		return
	}
	if _, err := s.runs().Issue(context.WithoutCancel(ctx), sess, personPrincipal(r), text); err != nil {
		log.Printf("runs: the run of a message to %s was not recorded: %v", sess.ID, err)
	}
}

// relayRun is the run a session's relay names, found and checked as a
// relay's run; nil for a write a person made as themselves. Its refusals are
// the board's (*app.WorkError), answered by the route that asked.
func (s *Server) relayRun(ctx context.Context, id string) (*work.Run, error) {
	if id == "" {
		return nil, nil
	}
	if s.store == nil {
		return nil, &app.WorkError{Status: http.StatusServiceUnavailable, Code: "store_unavailable",
			Message: "This daemon keeps no runs."}
	}
	run, err := s.runs().Relay(ctx, id)
	if err != nil {
		return nil, err
	}
	return &run, nil
}

// owed is what every session on the machine still owes, against one reading of
// the sessions: the broker's pending landings, each named against the terminal
// its root is in now (orchestrator.Owed). The session list, the close action
// and this route all ask it, so a row that reads blocked is the close that
// refuses, for the same reason.
func (s *Server) owed(ctx context.Context, sessions []session.Session) ([]task.Obligation, error) {
	return s.broker.Owed(ctx, sessions)
}
func (s *Server) coordinator() *app.Coordinator {
	return &app.Coordinator{
		Store:           s.store,
		MachineStateDir: s.cfg.Dir,
		Read: func(ctx context.Context) session.Inventory {
			return s.reading(ctx)
		},
		ProcessStart: ownrecords.ProcessStart,
		Broker:       s.broker,
	}
}

// decodeClosed reads a closed JSON body: every key must be one of allowed.
func decodeClosed(w http.ResponseWriter, r *http.Request, into any, allowed ...string) bool {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeBrokerRefusal(w, orchestrator.Refusal{Status: http.StatusBadRequest, Code: "bad_request",
			Message: "The body must be one JSON object."})
		return false
	}
	ok := map[string]bool{}
	for _, k := range allowed {
		ok[k] = true
	}
	unknown := []string{}
	for k := range raw {
		if !ok[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		writeBrokerRefusal(w, orchestrator.Refusal{Status: http.StatusBadRequest, Code: "bad_request",
			Message: "Unknown field(s): " + strings.Join(sortedStrings(unknown), ", ") + ".", RawMessage: true})
		return false
	}
	encoded, _ := json.Marshal(raw)
	if err := json.Unmarshal(encoded, into); err != nil {
		writeBrokerRefusal(w, orchestrator.Refusal{Status: http.StatusBadRequest, Code: "bad_request",
			Message: "A field has the wrong type: " + err.Error(), RawMessage: true})
		return false
	}
	return true
}

func writeCoordinatorError(w http.ResponseWriter, err error) {
	var ref app.RoleRefusal
	if errors.As(err, &ref) {
		writeBrokerRefusal(w, orchestrator.Refusal{Status: ref.Status, Code: ref.Code, Message: ref.Message, RawMessage: ref.RawMessage, Extra: ref.Extra})
		return
	}
	writeBrokerError(w, err)
}

func (s *Server) CloseTaskResources() error {
	if s.broker != nil && s.broker.Resources != nil {
		return s.broker.CloseTaskResources()
	}
	return nil
}

// OrchestratorHooks lets core Session and diagnostics paths call the coordination module.
type OrchestratorHooks struct {
	MatchRootWorkProcess     func(orchestrator.RootAssignment, ownrecords.Live) bool
	OwnChild                 func(orchestrator.Record, ownrecords.Live) bool
	OwnOverlay               func(context.Context, []ownrecords.Live) (ownrecords.Own, error)
	OwnOverlayOf             func(context.Context, []ownrecords.Live, []orchestrator.Record, []orchestrator.Unreadable, error) (ownrecords.Own, error)
	LifecycleEvidence        func() projects.TaskEvidence
	TaskProjectDirs          func() []string
	TaskPage                 func(context.Context, int, int) (contract.TaskList, error)
	BrokerDiagnostics        func(context.Context) *contract.BrokerDiagnostics
	StartBroker              func(context.Context)
	StartWorkGateCoordinator func(context.Context)

	OwnCrown         func(*coordinator.Record, ownrecords.Live) *contract.SessionCoordinator
	StartCoordinator func(http.ResponseWriter, *http.Request, string)
	PrepareWorkflow  func(context.Context, string, string, string, projects.LaunchAudience) (workflowlaunch.Prepared, error)
	FillWorkflowInfo func(context.Context, session.Session, *contract.SessionInfo)
	WorkflowRetired  func() *contract.BrokerWorkflowRetired
	LowDiskSources   func(context.Context) []capacity.DiskSource
}

// WithOrchestratorHooks attaches the coordination services used by core handlers.
func WithOrchestratorHooks(hooks OrchestratorHooks) Option {
	return func(s *Server) { s.ensureExt().orchestrator = hooks }
}

func (s *Server) orchestratorHooks() OrchestratorHooks {
	if s.ext == nil {
		return OrchestratorHooks{}
	}
	return s.ext.orchestrator
}

func (s *Server) startCoordinator(w http.ResponseWriter, r *http.Request, assistant string) {
	if start := s.orchestratorHooks().StartCoordinator; start != nil {
		start(w, r, assistant)
		return
	}
	writeRefusal(w, http.StatusServiceUnavailable, "store_unavailable", "The machine coordinator is unavailable.")
}

func (s *Server) prepareWorkflow(ctx context.Context, root, resume, parent string) (workflowlaunch.Prepared, error) {
	return s.prepareWorkflowForAudience(ctx, root, resume, parent, projects.AudienceRoot)
}

func (s *Server) prepareWorkflowForAudience(ctx context.Context, root, resume, parent string, audience projects.LaunchAudience) (workflowlaunch.Prepared, error) {
	if prepare := s.orchestratorHooks().PrepareWorkflow; prepare != nil {
		return prepare(ctx, root, resume, parent, audience)
	}
	return (workflowlaunch.Service{Store: s.store, Dir: s.cfg.Dir, Resolve: skills.ResolveWorkflow}).PrepareForAudience(ctx, root, resume, parent, audience)
}

func (s *Server) fillWorkflowInfo(ctx context.Context, item session.Session, info *contract.SessionInfo) {
	if fill := s.orchestratorHooks().FillWorkflowInfo; fill != nil {
		fill(ctx, item, info)
		return
	}
	info.Workflow = &contract.SessionWorkflow{State: "legacy_unsnapshotted"}
}

func (s *Server) workflowRetired() *contract.BrokerWorkflowRetired {
	if read := s.orchestratorHooks().WorkflowRetired; read != nil {
		return read()
	}
	return &contract.BrokerWorkflowRetired{Since: epoch}
}

// OrchestratorRuns shares the run keeper used by sends, reads, and work relays.
func (s *Server) OrchestratorRuns() *app.Runs {
	if s.store == nil {
		return nil
	}
	return s.runs()
}

// OrchestratorFreshReading returns a request-owned inventory for role mutations.
func (s *Server) OrchestratorFreshReading(ctx context.Context) session.Inventory {
	return s.freshReading(ctx)
}

// OrchestratorTreeBytes returns the disk measurement port for capacity notices.
func (s *Server) OrchestratorTreeBytes() TreeBytesFunc { return s.treeBytes }

// NameOrchestratorHandoff supplies smart names to untitled milestone handoffs.
func (s *Server) NameOrchestratorHandoff(h orchestrator.Handoff) { s.nameUntitledHandoff(h) }

// OpenMachineSession opens a Session using the same terminal path as ordinary starts.
func (s *Server) OpenMachineSession(ctx context.Context, inv session.Inventory, workspace, assistant string) (app.Started, error) {
	starter := s.starter(s.startReadingFrom(inv))
	place := projects.Place{Path: workspace}
	if projects.OwnedAssistant(assistant) {
		row, err := s.openOwnedAssistant(ctx, starter, place, "", "", nil, assistant)
		return app.Started{ID: row.ID, Backend: string(row.Backend)}, err
	}
	return starter.Start(ctx, place, assistant, "", "", "")
}

// OrchestratorStartedAt is the process epoch reported in broker diagnostics.
func OrchestratorStartedAt() int64 { return epoch }

// WireMover projects a domain mover to the shared HTTP contract.
func WireMover(m task.Mover) contract.Mover { return wireMover(m) }

// AdmitOpening acquires the shared terminal-open admission slot.
func AdmitOpening(w http.ResponseWriter, r *http.Request) (func(), bool) { return admitOpening(w, r) }

// WriteStartRefusal writes a Session start refusal.
func WriteStartRefusal(w http.ResponseWriter, err error) { writeStartRefusal(w, err) }

// WriteCoordinatorError preserves the origin and metadata of role refusals.
func WriteCoordinatorError(w http.ResponseWriter, err error) { writeCoordinatorError(w, err) }

// WriteWorkCommunicationRefusal contextualizes refusals from work communication routes.
func WriteWorkCommunicationRefusal(w http.ResponseWriter, err error, operation string) {
	writeWorkCommunicationRefusal(w, err, operation)
}

// taskSecret is the credential a child presents. Header only on the two routes
// where the Swift app accepts nothing else; the body is read by the caller for
// the two where it does.
func taskSecret(r *http.Request) string {
	return strings.TrimSpace(r.Header.Get("X-Clawdline-Task-Secret"))
}

func brokerWarnings(in []orchestrator.Warning) []contract.BrokerWarning {
	if len(in) == 0 {
		return nil
	}
	out := make([]contract.BrokerWarning, 0, len(in))
	for _, w := range in {
		out = append(out, contract.BrokerWarning{
			Code: w.Code, Message: w.Message, Task: w.Task,
			Paths: w.Paths, AgeSeconds: int64(w.Age), RootKey: w.RootKey,
		})
	}
	return out
}

// ServeOrchestratorSessionSubroute handles core Session actions on the orchestrator prefix.
func (s *Server) ServeOrchestratorSessionSubroute(w http.ResponseWriter, r *http.Request, id, action string) {
	// The to-do list is named by conversation id, not by terminal (todos.go).
	if action == "todos" && r.Method == http.MethodGet {
		s.sessionTodos(w, r, id)
		return
	}
	// Smart naming for the Session that asks (`clawdline session smart-title`):
	// the same turn as Session info's button, which a paired device reaches
	// through /v1/sessions/<id>/smart-title. An agent's token cannot use that
	// route, so a Session told to "use smart naming" had no way to.
	if action == "smart-title" && r.Method == http.MethodPost {
		if !machineAuthed(r) {
			writeAuthRefusal(w, http.StatusForbidden, "forbidden", "Smart naming a Session needs the orchestrator token.")
			return
		}
		if strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
			writeRefusal(w, http.StatusBadRequest, "bad_request",
				"smart naming needs an Idempotency-Key so one confirmation can spend at most one model turn")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		s.smartSessionTitle(w, r, id, ctx)
		return
	}
	if action != "complete" || r.Method != http.MethodPost {
		writeNoSuchRoute(w, r)
		return
	}
	if !machineAuthed(r) {
		writeAuthRefusal(w, http.StatusForbidden, "forbidden",
			"Reporting root delivery needs the orchestrator token.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, sessionDeliveryRequestBodyBytesLimit)
	var body struct {
		Summary     string                               `json:"summary"`
		Evidence    json.RawMessage                      `json:"delivery_evidence,omitempty"`
		Landing     *orchestrator.SessionDeliveryLanding `json:"landing,omitempty"`
		Close       json.RawMessage                      `json:"close,omitempty"`
		ReportFiles []session.ReportFile                 `json:"report_files,omitempty"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || decoder.Decode(new(any)) != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeAuthRefusal(w, http.StatusRequestEntityTooLarge, "request_too_large", "The delivery report body exceeds the maximum allowed size.")
			return
		}
		writeAuthRefusal(w, http.StatusBadRequest, "bad_request", "The body must contain string summary and optional string delivery_evidence.")
		return
	}
	evidence := ""
	if body.Evidence != nil {
		if json.Unmarshal(body.Evidence, &evidence) != nil || string(body.Evidence) == "null" {
			writeAuthRefusal(w, http.StatusBadRequest, "delivery_evidence_invalid", "delivery_evidence_invalid")
			return
		}
		if evidence == "" {
			writeAuthRefusal(w, http.StatusBadRequest, "delivery_evidence_invalid", "delivery_evidence_invalid")
			return
		}
		if r.Header.Get("Idempotency-Key") == "" {
			writeAuthRefusal(w, http.StatusBadRequest, "idempotency_key_required", "idempotency_key_required")
			return
		}
	}
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		payload, _ := json.Marshal(body)
		s.receipted(w, r, store.ReceiptKey{Scope: "session-delivery", Actor: id, Key: key}, requestDigest(payload),
			func(status int) bool { return status < 500 }, func(w http.ResponseWriter) {
				s.recordSessionDelivery(w, r, id, body.Summary, evidence, body.Landing, body.Close, body.ReportFiles)
			})
		return
	}
	s.recordSessionDelivery(w, r, id, body.Summary, evidence, body.Landing, body.Close, body.ReportFiles)
}

// itemLandings is GET /v1/orchestrator/landings?work_id=<item>: every landing
// recorded for one Board item, read by the same code and projected by the
// same function as the item's own `landings`.
func (s *Server) itemLandings(w http.ResponseWriter, r *http.Request, id string) {
	if !workID(id) {
		writeRefusal(w, http.StatusBadRequest, "invalid_work_id", "work_id names no Board item id.")
		return
	}
	rows, err := s.workV2().ItemLandings(r.Context(), id)
	if err != nil {
		s.writeWorkV2Error(w, err)
		return
	}
	out := contract.ItemLandingList{WorkID: id, Landings: recordedLandingsWire(rows), At: time.Now().Unix()}
	if out.Landings == nil {
		out.Landings = []contract.RecordedLanding{}
	}
	writeJSON(w, out)
}

// writeBrokerError sends a typed refusal in the Swift app's envelope, with the
// extras merged inside `error` where the Swift app puts them.
func writeBrokerError(w http.ResponseWriter, err error) {
	if ref, ok := err.(orchestrator.Refusal); ok {
		writeBrokerRefusal(w, ref)
		return
	}
	writeRawAuthRefusal(w, http.StatusInternalServerError, "internal", err.Error())
}

func writeBrokerRefusal(w http.ResponseWriter, ref orchestrator.Refusal) {
	body := map[string]any{
		"code":       ref.Code,
		"message":    ref.Message,
		"request_id": requestID(),
	}
	if !ref.RawMessage {
		if key := productcopy.HTTPRefusalKey(ref.Message); key != "" {
			body["detail_key"] = key
			markFixedRefusalKey(w, key)
			markRefusalRule(w, key)
		}
	}
	markRefusalCode(w, ref.Code)
	for k, v := range ref.Extra {
		// The envelope's own three keys are never overwritten by an extra: a
		// refusal that could rename its own code is a refusal a caller cannot
		// branch on.
		if k == "code" || k == "message" || k == "request_id" || k == "detail_key" {
			continue
		}
		body[k] = v
	}
	if ref.RetryAfterSeconds > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(ref.RetryAfterSeconds))
		body["retry_after"] = ref.RetryAfterSeconds
	}
	status := ref.Status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"error": body})
}

func sortedStrings(in []string) []string {
	out := append([]string{}, in...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// StartBroker starts the coordination beat bound by the daemon.
func (s *Server) StartBroker(ctx context.Context) {
	if start := s.orchestratorHooks().StartBroker; start != nil {
		start(ctx)
	}
}

// StartWorkGateCoordinator starts the coordinator bound by the daemon.
func (s *Server) StartWorkGateCoordinator(ctx context.Context) {
	if start := s.orchestratorHooks().StartWorkGateCoordinator; start != nil {
		start(ctx)
	}
}
