package projectassistants

import (
	"context"
	"net/http"
	"net/url"

	"github.com/sainteye/clawdline/internal/adapters/artifacts"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/contract"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	pahttp "github.com/sainteye/clawdline/internal/transport/http/projectassistants"
)

// The host mounts this handler behind its existing gate and supplies current
// trusted request context. Constructing it installs nothing and starts no runtime.
type projectAssistantHTTPOptions struct {
	Service         *app.Service
	SecretHandoff   *app.SecretHandoffHandler
	NativeContext   func(context.Context, pa.Fence) (app.NativeContextState, error)
	HookPublicURL   func(context.Context, string, string) string
	HookUnavailable bool
	MachineID       string
	Status          func(context.Context) (pa.SourceStatus, error)
	ActiveTurns     func(context.Context) (int, error)
	ProjectLabels   func(projectIDs []string) map[string]string
	// Attachments keeps the pictures sent to Bots.
	Attachments   projectassistantstore.Attachments
	Outputs       projectassistantstore.Outputs
	Inputs        projectassistantstore.Inputs
	Thumbs        *artifacts.ThumbnailCache
	ArtifactCache *projectassistantstore.ArtifactMediaCache
	// Viewing records that a console has a Bot chat on screen, or no longer
	// has; a decision push waits while it does. Nil ignores the reports.
	Viewing  func(bot, conversation string, viewing bool)
	Computer projectAssistantComputerOptions // who may change a Bot's computer grant
	// Private deterministic fixture barrier; production leaves it nil.
	BeforeViewPublish    func()
	BeforeRosterSnapshot func()
}

type projectAssistantHTTP struct{ options projectAssistantHTTPOptions }

func newProjectAssistantHTTP(options projectAssistantHTTPOptions) http.Handler {
	return &projectAssistantHTTP{options: options}
}

func paHTTPFailure(code pa.ErrorCode, field string) error {
	return pahttp.Failure(code, field)
}

func (h *projectAssistantHTTP) envelope() *pahttp.Envelope {
	return pahttp.NewEnvelope(pahttp.EnvelopeOptions{
		MachineID:         h.options.MachineID,
		Status:            h.options.Status,
		RoutePath:         httptransport.RoutePath,
		MarkRefusal:       httptransport.MarkRefusal,
		BeforeViewPublish: h.options.BeforeViewPublish,
		WireSourceStatus:  paWireSourceStatus,
		ActiveTurns:       h.options.ActiveTurns,
		RosterEvents:      h.rosterEvents,
		Handle: func(w http.ResponseWriter, r *http.Request) (any, error) {
			payload, err := h.handle(w, r)
			if err != nil {
				return nil, err
			}
			switch v := payload.(type) {
			case paEncodedMemorySettings:
				return pahttp.EncodedResponse{Body: v.body, Check: v.check}, nil
			case paEncodedHandoff:
				key := ""
				if v.write {
					key = "handoff_publication"
				}
				return pahttp.EncodedResponse{Body: v.body, Check: v.check, OutcomeUnknownKey: key}, nil
			case paEncodedReadView:
				return pahttp.EncodedResponse{
					Body:       v.body,
					Check:      v.result.Revalidate,
					TraceStage: "publication_authority",
					MapCheckFailure: func(err error) error {
						return paReadViewFailure(err, "view_publication")
					},
				}, nil
			case paEncodedOutput:
				key := ""
				if v.outcomeUnknown {
					key = "reaction_publication"
				}
				return pahttp.EncodedResponse{Body: v.body, Check: v.check, OutcomeUnknownKey: key}, nil
			case paAttachmentBytes:
				return pahttp.AttachmentBytes{MediaType: v.mediaType, Data: v.data}, nil
			case paBinaryOutput:
				return pahttp.BinaryOutput{
					MediaType: v.mediaType,
					Data:      v.data,
					Headers:   v.headers,
					Immutable: v.immutable,
					Check:     v.check,
				}, nil
			default:
				return payload, nil
			}
		},
	})
}

// This final check is a publication fence, not a cross-process transaction or
// evidence that an outer Cloud frame has been authenticated.
func (h *projectAssistantHTTP) status(ctx context.Context, content bool) (pa.SourceStatus, error) {
	return h.envelope().CheckStatus(ctx, content)
}

func (h *projectAssistantHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.envelope().ServeHTTP(w, r)
}

type paHTTPRoute struct{ bot, action, offer string }

// paAttachmentBytes is a stored picture written as its own bytes, not JSON.
type paAttachmentBytes struct {
	mediaType string
	data      []byte
}

// paBinaryOutput is a verified Bot output, thumbnail or artifact asset written
// as raw binary bytes after the final publication authority recheck.
type paBinaryOutput struct {
	mediaType string
	data      []byte
	headers   map[string]string
	immutable bool
	check     func(context.Context) error
}

func paHTTPSafeBotID(id string) bool { return pahttp.SafeBotID(id) }

func paHTTPQuery(r *http.Request, fields ...string) (url.Values, error) {
	return pahttp.Query(r, fields...)
}

func paHTTPNumber(q url.Values, field string) (int64, error) {
	return pahttp.Number(q, field)
}

func (h *projectAssistantHTTP) queryKey(q url.Values, route paHTTPRoute) (pa.BotKey, error) {
	key := pa.BotKey{MachineID: q.Get("machine_id"), BotID: route.bot}
	if key.MachineID == "" || key.MachineID != h.options.MachineID {
		return key, paHTTPFailure(pa.ScopeDenied, "machine_id")
	}
	return key, nil
}

func (h *projectAssistantHTTP) command(r *http.Request, route paHTTPRoute, c contract.ProjectAssistantCommand, operation pa.Operation) (pa.Command, error) {
	command := paDomainCommand(c)
	if h.options.MachineID == "" || command.Key.MachineID != h.options.MachineID || command.Key.BotID == "" || route.bot != "" && route.bot != command.Key.BotID {
		return command, paHTTPFailure(pa.ScopeDenied, "command_key")
	}
	if !paHTTPSafeBotID(command.Key.BotID) {
		return command, paHTTPFailure(pa.Invalid, "bot_id")
	}
	if command.ClientAttemptID != "" && operation != pa.SendOperation {
		return command, paHTTPFailure(pa.Invalid, "client_attempt_id")
	}
	if command.Operation != operation {
		return command, paHTTPFailure(pa.Invalid, "operation")
	}
	values := r.Header.Values("Idempotency-Key")
	if len(values) != 1 || values[0] == "" || values[0] != command.IdempotencyKey {
		return command, paHTTPFailure(pa.Invalid, "idempotency_key")
	}
	return command, nil
}

func paHTTPFence(command pa.Command, value contract.ProjectAssistantFence) (pa.Fence, error) {
	fence := paDomainFence(value)
	if fence.Key != command.Key || fence.Project.MachineID != command.Key.MachineID {
		return fence, paHTTPFailure(pa.ScopeDenied, "fence")
	}
	if err := pa.ValidateScope(fence.Project); err != nil {
		return fence, err
	}
	return fence, nil
}

func paHTTPReceipt(receipt pa.Receipt, err error) (any, error) {
	return contract.ProjectAssistantReceiptResponse{ContractVersion: pa.ContractVersion, Receipt: paWireReceipt(receipt)}, err
}

func paHTTPBot(bot pa.Bot, receipt pa.Receipt, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	wire, err := paWireBot(bot)
	return contract.ProjectAssistantBotResponse{ContractVersion: pa.ContractVersion, Bot: wire, Receipt: paWireReceipt(receipt)}, err
}

func paHTTPMemory(memory pa.MemoryRevision, err error) (any, error) {
	return contract.ProjectAssistantMemoryResponse{ContractVersion: pa.ContractVersion, Memory: paWireMemoryRevision(memory)}, err
}

func (h *projectAssistantHTTP) handle(w http.ResponseWriter, r *http.Request) (any, error) {
	route, err := paRoute(r)
	if err != nil {
		return nil, err
	}
	if route.action == "status" {
		if _, err = paHTTPQuery(r); err != nil {
			return nil, err
		}
		source, err := h.status(r.Context(), false)
		if err != nil {
			return nil, err
		}
		wire, err := paWireSourceStatus(source)
		return contract.ProjectAssistantSourcesResponse{ContractVersion: pa.ContractVersion, Sources: []contract.ProjectAssistantSourceStatus{wire}}, err
	}
	if h.options.Service == nil {
		return nil, paHTTPFailure(pa.Disabled, "feature")
	}
	source, err := h.status(r.Context(), true)
	if err != nil {
		if r.Method == http.MethodGet && (route.action == "view" || route.action == "view-follow") {
			err = paReadViewFailure(err, "view_source")
		}
		return nil, err
	}
	if r.Method != http.MethodGet {
		if route.action == "read" || route.action == "observed" || route.action == "viewing" {
			// These acknowledge this principal's own view, without authorizing
			// content or native effects on a read-only/history-only source.
			if source.State != pa.SourceOnline || !source.Fresh {
				return nil, paHTTPFailure(pa.Offline, "read_observation")
			}
		} else {
			if err = pa.CheckSource(source, true); err != nil {
				return nil, err
			}
		}
	}
	if route.action == "handoff-card" {
		return h.handoffCard(w, r, route)
	}
	if route.action == "viewing" {
		return h.viewing(w, r, route)
	}
	if route.action == "react" {
		return h.react(w, r, route)
	}
	if route.action == "network-settings" {
		return h.networkSettings(w, r, route)
	}
	if route.action == "login-profiles" || route.action == "login-profile" || route.action == "login-secret" || route.action == "extensions" {
		return h.loginProfiles(w, r, route)
	}
	if route.action == "secret-handoff" {
		return h.secretHandoff(w, r, route)
	}
	if route.action == "connector-credential" || route.action == "connector-secret" {
		return h.connectorCredential(w, r, route)
	}
	if route.action == "library-usage" || route.action == "library-prune" {
		return h.library(w, r, route)
	}
	if r.Method == http.MethodGet {
		return h.read(r, route)
	}
	if _, err = paHTTPQuery(r); err != nil {
		return nil, err
	}
	if route.action == "dream-undo" {
		return h.undoDream(r.Context(), w, r, route, h.options.Service)
	}
	return h.write(w, r, route)
}

// paBodyTooLargeField is the field of a body refused for its size.
const paBodyTooLargeField = pahttp.BodyTooLargeField

func paDecodeHTTP[T any](w http.ResponseWriter, r *http.Request) (T, error) {
	return pahttp.DecodeLimit[T](w, r, httptransport.CommandBodyLimit)
}

// storePictures decodes and normalizes each data: URL picture as a Session
// send does, then keeps it for this Bot. Any picture that cannot be read
// refuses the whole message before it is accepted.
func (h *projectAssistantHTTP) storePictures(ctx context.Context, key pa.BotKey, images []string) ([]pa.Attachment, error) {
	if len(images) == 0 {
		return nil, nil
	}
	out := make([]pa.Attachment, 0, len(images))
	for _, url := range images {
		raw, ok := artifacts.DecodeDataURL(url)
		if !ok {
			return nil, paHTTPFailure(pa.Invalid, "image")
		}
		picture, err := artifacts.Normalize(ctx, raw, artifacts.ProductionPolicy)
		if err != nil {
			return nil, paHTTPFailure(pa.Invalid, "image")
		}
		a, err := h.options.Attachments.Put(key, picture.MediaType, picture.Data)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func paDecodeHTTPLimit[T any](w http.ResponseWriter, r *http.Request, limit int64) (T, error) {
	return pahttp.DecodeLimit[T](w, r, limit)
}

func paWriteHTTPFailure(w http.ResponseWriter, err error) {
	pahttp.WriteFailure(w, err, httptransport.MarkRefusal)
}

// paDomainEditBase converts the editor's starting settings; nil keeps the
// older expected_version check.
func paDomainEditBase(v *contract.ProjectAssistantEditBase) *pa.EditBase {
	if v == nil {
		return nil
	}
	out := pa.EditBase{Name: v.Name, Appearance: paDomainAppearance(v.Appearance), Instructions: v.Instructions, Agent: pa.Agent(v.Agent), PermissionPolicy: pa.PermissionPolicy(v.PermissionPolicy), Mode: v.Mode, LoginProfile: v.LoginProfile, FallbackAgents: paDomainAgents(v.FallbackAgents), FallbackSteps: paDomainFallbackSteps(v.FallbackSteps), Notify: v.Notify, ReplyInput: pa.ReplyInput(v.ReplyInput), BackgroundThreads: int(v.BackgroundThreads), ManageTeam: v.ManageTeam}
	if r := paDomainRuntimeSettings(v.RuntimeSettings); r != nil {
		out.RuntimeSettings = *r
	}
	if e := paDomainExtensions(v.Extensions); e != nil {
		out.Extensions = *e
	}
	return &out
}

func paRoute(r *http.Request) (paHTTPRoute, error) {
	route, err := pahttp.ParseBotRoute(r, func(id string) bool {
		return transcript.ValidShellID(id) || app.IsCommandNoticeID(id) && pahttp.SafeBotID(id)
	})
	return paHTTPRoute{bot: route.Bot, action: route.Action, offer: route.Offer}, err
}

func paGroupRoute(r *http.Request) (paHTTPRoute, bool) {
	route, ok := pahttp.ParseGroupRoute(r)
	return paHTTPRoute{bot: route.Bot, action: route.Action, offer: route.Offer}, ok
}
