package cloudhttp

// `POST /v1/cloud/pairing/agent` — carry a browser's pairing offer to another
// machine through an assistant on this one.
//
// A paired helper machine can carry the browser's offer to the target over
// access it already has (an ssh alias or a cloud provider's session manager).
// The hosted browser sends the offer to the helper inside an encrypted Cloud
// command; the relay sees ciphertext. The helper then uses its own access to
// run the pairing command on the target.
//
// The HTTP route requires this machine's own token. A paired Cloud viewer can
// reach it only through the encrypted cloudops command, which checks the
// sender and this machine's Cloud command switch before using that token.
// The answer starts an assistant that runs a command on another machine.
// The two words that reach it, `pair-agent-start` and `pair-agent-status`, are
// the only Cloud words that deliberately wear this machine's own exemption,
// and the vocabulary flags them `local_exemption`;
// TestEveryLocalWordThatNeedsThisMachineSaysSo refuses any other word that
// would.
//
// The page supplies a target, an offer, and an optional assistant choice, with no prose. Each is checked before it is
// used: the offer is decoded exactly as `/v1/cloud/pairing/offer` decodes it,
// the machine id must be the Cloud's own shape, and the name is cut to one
// short line and then placed JSON-quoted. The instructions are the fixed
// template in `orchestrator.PairingAgentInstructions`. The offer is never
// logged.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/projects"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

const scopePairingAgent = "pairing-agent"

// cloudMachineID is the shape the Cloud gives a machine id, and the only one
// this route puts into a brief.
var cloudMachineID = regexp.MustCompile(`^mac_[A-Za-z0-9_-]{1,200}$`)

// pairAgentDirect is the answer when the machine named is this one: there is
// nothing to reach, so the offer is completed here, as `/offer` would.
type pairAgentDirect struct {
	Mode string `json:"mode"`
	enrollment.PairingState
}

func (s *Service) cloudPairingAgentRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "A pairing is handed to this machine's assistant with POST.")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<10))
	if err != nil {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "That request body could not be read.")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key != "" {
		if len(key) > 200 {
			httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "An Idempotency-Key is at most 200 characters.")
			return
		}
		actor := httptransport.ActorOf(r)
		if actor == "" {
			actor = "local"
		}
		daemonports.WriteReceipted(s.runtime.Store.Tasks.Receipts, w, r, receipt.Key{Scope: scopePairingAgent, Actor: actor, Key: key},
			httptransport.RequestDigest(raw), func(status int) bool { return status < 500 && status != http.StatusTooManyRequests },
			func(w http.ResponseWriter) { s.startPairingAgent(w, r, raw) })
		return
	}
	s.startPairingAgent(w, r, raw)
}

func (s *Service) startPairingAgent(w http.ResponseWriter, r *http.Request, raw []byte) {
	pairing, ok := s.cloudPairing(w)
	if !ok {
		return
	}
	var body struct {
		Offer       string `json:"offer"`
		MachineID   string `json:"machine_id"`
		MachineName string `json:"machine_name"`
		Assistant   string `json:"assistant"`
		// Scope is this machine's choice of ceiling. Omitted keeps the
		// device's existing pin; the offer itself never carries one.
		Scope string `json:"scope"`
	}
	// The same eight KiB the offer route reads, for the same reason.
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&body); err != nil {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "That request body is not readable JSON.")
		return
	}
	offer := strings.TrimSpace(body.Offer)
	if offer == "" || len(offer) > 4096 {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "A pairing code is 1 to 4096 characters.")
		return
	}
	if _, err := pairing.CheckOffer(offer); err != nil {
		httptransport.WriteRawAuthRefusal(w, http.StatusBadRequest, "bad_offer",
			"That is not a pairing code a browser on this account is showing now: "+err.Error())
		return
	}
	machineID := strings.TrimSpace(body.MachineID)
	if !cloudMachineID.MatchString(machineID) {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_machine", "machine_id is not a Clawdline Cloud machine id.")
		return
	}
	if body.Scope != "" && !validViewerScope(body.Scope) {
		httptransport.WriteAuthRefusal(w, 400, "invalid_viewer_scope", "Choose readonly or operate.")
		return
	}
	assistant := strings.TrimSpace(body.Assistant)
	if assistant != "" && assistant != projects.AssistantClaude && assistant != projects.AssistantCodex {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_assistant", "Choose Claude or Codex for pairing.")
		return
	}
	if assistant == "" {
		assistant = s.pairAgentAssistant()
	}
	name := pairAgentMachineName(body.MachineName)
	if name == "" {
		name = machineID
	}

	if machineID == pairing.MachineID {
		state, err := pairing.Complete(r.Context(), offer, body.Scope)
		if err != nil {
			writeCloudPairingError(w, err)
			return
		}
		httptransport.WriteJSON(w, pairAgentDirect{Mode: "direct", PairingState: state})
		return
	}

	if body.Scope != "" {
		// The hand-off carries no scope to the other machine, and dropping the
		// one asked for would hand that machine's default to a browser this
		// person meant to limit.
		httptransport.WriteAuthRefusal(w, 400, "invalid_viewer_scope",
			"A scope can only be chosen when pairing with this machine; choose it on the other machine instead.")
		return
	}
	checked, _ := pairing.CheckOffer(offer)
	projectDir, err := outboxsvc.PairingAgentDir(s.stateDir)
	if err != nil {
		log.Printf("cloud: could not make the folder a pairing hand-off starts in: %v", err)
		httptransport.WriteAuthRefusal(w, http.StatusInternalServerError, "no_folder",
			"This machine could not make the folder the assistant starts in.")
		return
	}
	run := outboxsvc.PairingAgentRun{
		TaskID:      dispatchsvc.NewUUID(),
		Assistant:   assistant,
		ProjectDir:  projectDir,
		MachineID:   machineID,
		MachineName: name,
		Offer:       offer,
	}
	trust, trustReason := pairAgentTrust(run.Assistant, projectDir)
	dispatch := s.runtime.DispatchPairingAgent
	if dispatch == nil {
		if s.runtime.Broker == nil || s.runtime.Broker.Actions == nil {
			httptransport.WriteAuthRefusal(w, http.StatusServiceUnavailable, "broker_unavailable",
				"This daemon cannot start an assistant task.")
			return
		}
		dispatch = s.runtime.Broker.Actions.DispatchPairingAgent
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Minute)
	defer cancel()
	out, err := dispatch(ctx, run)
	if err != nil {
		log.Printf("cloud: handing the pairing with %s to an assistant was refused: %v", machineID, err)
		daemonports.WriteBrokerError(w, err)
		return
	}
	log.Printf("cloud: handed the pairing with %s to %s task %s", machineID, run.Assistant, out.Record.ID)
	answer := map[string]any{"mode": "agent", "task_id": out.Record.ID, "trust": trust, "expires_at": checked.ExpiresAt}
	if trustReason != "" {
		answer["trust_reason"] = trustReason
	}
	httptransport.WriteJSON(w, answer)
}

// Whether the assistant's first screen will be a composer.
const (
	// pairAgentTrustRecorded: Claude Code has the folder as trusted, now or
	// from before.
	pairAgentTrustRecorded = "recorded"
	// pairAgentTrustNotRecorded: it could not be written, so the new tab may
	// be asking; the card says so.
	pairAgentTrustNotRecorded = "not_recorded"
	// pairAgentTrustPerLaunch: Codex, answered on its command line for this
	// one run (orchestrator trustArgs), with nothing written.
	pairAgentTrustPerLaunch = "per_launch"
)

// pairAgentTrust records the hand-off's own folder as one Claude Code trusts.
//
// The person pressed Start in the native sheet that names the machine and the
// command, which is the answer to the question Claude Code would otherwise ask
// in a tab nobody is looking at. It is the folder PairingAgentDir made — never
// the home directory, never a project, never a worktree. A failure does not
// stop the hand-off; it is said, with why.
func pairAgentTrust(assistant, dir string) (string, string) {
	if assistant != projects.AssistantClaude {
		return pairAgentTrustPerLaunch, ""
	}
	config, err := projects.ClaudeConfigPath()
	if err == nil {
		_, err = projects.TrustClaudeProject(config, dir)
	}
	if err != nil {
		log.Printf("cloud: the pairing hand-off's folder was not recorded as trusted by Claude Code: %v", err)
		return pairAgentTrustNotRecorded, err.Error()
	}
	return pairAgentTrustRecorded, ""
}

// `GET /v1/cloud/pairing/agent/<task_id>` — where a hand-off is, for the card.
//
// The shell polls this after a hand-off and passes each change to the Cloud
// page, so the card can say the AI is starting, working, done, or why it
// stopped. This machine's own token only, like the POST; it answers tasks of
// kind cloud-pairing and nothing else, so it is not a way to read other work;
// and it answers the state and the task's own sentence, never the brief.
func (s *Service) cloudPairingAgentTaskRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.RequireLocal(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		httptransport.WriteAuthRefusal(w, http.StatusMethodNotAllowed, "bad_request", "A pairing hand-off is read with GET.")
		return
	}
	id := httptransport.DecodeSegment(strings.TrimPrefix(httptransport.RoutePath(r), "/v1/cloud/pairing/agent/"))
	if !model.IsTaskID(id) {
		httptransport.WriteAuthRefusal(w, http.StatusNotFound, "not_found", "No pairing hand-off has that id.")
		return
	}
	read := s.runtime.ReadPairingTask
	if read == nil {
		if s.runtime.Broker == nil || s.runtime.Broker.Ledger == nil {
			httptransport.WriteAuthRefusal(w, http.StatusServiceUnavailable, "broker_unavailable",
				"This daemon has no assistant tasks to read.")
			return
		}
		read = func(ctx context.Context, id string) (brokerstate.Record, error) {
			rec, _, err := s.runtime.Broker.Ledger.Record(ctx, id)
			return rec, err
		}
	}
	rec, err := read(r.Context(), id)
	if err != nil || rec.Kind != outboxsvc.PairingAgentKind {
		// Another kind of task reads as no task at all.
		httptransport.WriteAuthRefusal(w, http.StatusNotFound, "not_found", "No pairing hand-off has that id.")
		return
	}
	httptransport.WriteJSON(w, orchestrator.PairingAgentProgressOf(rec))
}

// pairAgentMachineName is a machine's name reduced to what may sit in a brief:
// one line, no control or format characters, runs of space collapsed, at most
// 64 characters. It is quoted with JSON where it is placed; this only keeps it
// short and on one line.
func pairAgentMachineName(raw string) string {
	out := make([]rune, 0, 64)
	space := false
	for _, r := range raw {
		if len(out) >= 64 {
			break
		}
		if unicode.Is(unicode.Cf, r) {
			// Zero-width and direction marks change how a name reads
			// without being any of it.
			continue
		}
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			space = len(out) > 0
			continue
		}
		if space {
			out = append(out, ' ')
			space = false
			if len(out) >= 64 {
				break
			}
		}
		out = append(out, r)
	}
	return strings.TrimSpace(string(out))
}

// pairAgentAssistant is this machine's default assistant: the first one
// installed, in the order the assistants route answers, which is the one the
// console's own forms pick when nothing else was chosen. Claude when neither
// reads as installed, so the dispatch refuses by name rather than here.
func (s *Service) pairAgentAssistant() string {
	now := time.Now()
	for _, a := range limits.Assistants {
		if s.assistantInstalled(a, now) {
			return a
		}
	}
	return limits.Assistants[0]
}
