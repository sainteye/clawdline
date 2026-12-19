package projectassistants

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/botreadtrace"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// AttachmentBytes is a stored picture written as immutable raw bytes.
type AttachmentBytes struct {
	MediaType string
	Data      []byte
}

// BinaryOutput is a verified Bot output, thumbnail, or artifact asset written
// as raw binary bytes after the final publication authority recheck.
type BinaryOutput struct {
	MediaType string
	Data      []byte
	Headers   map[string]string
	Immutable bool
	Check     func(context.Context) error
}

// EncodedResponse is a pre-encoded JSON body guarded by a final publication
// authority check immediately before writing to the wire.
type EncodedResponse struct {
	Body              []byte
	Check             func(context.Context) error
	TraceStage        string
	MapCheckFailure   func(error) error
	OutcomeUnknownKey string
}

// EnvelopeOptions configures the publication-fenced HTTP envelope handler.
type EnvelopeOptions struct {
	MachineID         string
	Status            func(context.Context) (pa.SourceStatus, error)
	RoutePath         func(*http.Request) string
	MarkRefusal       func(http.ResponseWriter, string, string)
	BeforeViewPublish func()
	WireSourceStatus  func(pa.SourceStatus) (contract.ProjectAssistantSourceStatus, error)
	ActiveTurns       func(context.Context) (int, error)
	RosterEvents      func(http.ResponseWriter, *http.Request)
	Handle            func(http.ResponseWriter, *http.Request) (any, error)
}

// Envelope implements http.Handler for /v1/project-assistants/ with the shared
// no-store header, roster SSE bypass, and final publication authority fence.
type Envelope struct {
	options EnvelopeOptions
}

// NewEnvelope builds a publication-fenced HTTP handler for project assistants.
func NewEnvelope(options EnvelopeOptions) *Envelope {
	return &Envelope{options: options}
}

// CheckStatus enforces the final publication authority fence for a request.
func (e *Envelope) CheckStatus(ctx context.Context, content bool) (pa.SourceStatus, error) {
	if e.options.MachineID == "" || e.options.Status == nil {
		return pa.SourceStatus{}, Failure(pa.Disabled, "host")
	}
	source, err := e.options.Status(ctx)
	if err != nil {
		return pa.SourceStatus{}, err
	}
	if source.MachineID != e.options.MachineID {
		return pa.SourceStatus{}, Failure(pa.ScopeDenied, "source_machine")
	}
	if content {
		if err = pa.CheckSource(source, false); err != nil {
			return pa.SourceStatus{}, err
		}
		if source.Access == pa.Hidden {
			return pa.SourceStatus{}, Failure(pa.Disabled, "source_feature")
		}
	}
	return source, nil
}

func (e *Envelope) routePath(r *http.Request) string {
	if e.options.RoutePath != nil {
		return e.options.RoutePath(r)
	}
	return defaultRoutePath(r)
}

func (e *Envelope) writeFailure(w http.ResponseWriter, err error) {
	WriteFailure(w, err, e.options.MarkRefusal)
}

func (e *Envelope) writeAttachmentBytes(w http.ResponseWriter, r *http.Request, picture AttachmentBytes) {
	if _, err := e.CheckStatus(r.Context(), true); err != nil {
		e.writeFailure(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	w.Header().Set("Content-Type", picture.MediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(picture.Data)
}

func (e *Envelope) writeBinaryOutput(w http.ResponseWriter, r *http.Request, binary BinaryOutput) {
	if e.options.BeforeViewPublish != nil {
		e.options.BeforeViewPublish()
	}
	var err error
	if _, err = e.CheckStatus(r.Context(), true); err == nil && binary.Check != nil {
		err = binary.Check(r.Context())
	}
	if err != nil {
		e.writeFailure(w, err)
		return
	}
	if binary.Immutable {
		w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	}
	for k, v := range binary.Headers {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", binary.MediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(binary.Data)
}

func (e *Envelope) writeEncodedResponse(w http.ResponseWriter, r *http.Request, resp EncodedResponse) {
	var done func()
	if resp.TraceStage != "" {
		done = botreadtrace.Measure(r.Context(), resp.TraceStage)
	}
	if e.options.BeforeViewPublish != nil {
		e.options.BeforeViewPublish()
	}
	var err error
	if _, err = e.CheckStatus(r.Context(), true); err == nil && resp.Check != nil {
		err = resp.Check(r.Context())
	}
	if done != nil {
		done()
	}
	if err != nil {
		if resp.MapCheckFailure != nil {
			err = resp.MapCheckFailure(err)
		} else if resp.OutcomeUnknownKey != "" {
			err = Failure(pa.OutcomeUnknown, resp.OutcomeUnknownKey)
		}
		e.writeFailure(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(resp.Body)
}

// ServeHTTP executes the handler and enforces publication authority before writing.
func (e *Envelope) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if e.routePath(r) == "/v1/project-assistants/roster-events" && e.options.RosterEvents != nil {
		e.options.RosterEvents(w, r)
		return
	}
	if e.options.Handle == nil {
		e.writeFailure(w, Failure(pa.Unsupported, "handler"))
		return
	}
	payload, err := e.options.Handle(w, r)
	if err != nil {
		e.writeFailure(w, err)
		return
	}
	switch v := payload.(type) {
	case EncodedResponse:
		e.writeEncodedResponse(w, r, v)
		return
	case AttachmentBytes:
		e.writeAttachmentBytes(w, r, v)
		return
	case BinaryOutput:
		e.writeBinaryOutput(w, r, v)
		return
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		e.writeFailure(w, err)
		return
	}
	if e.routePath(r) == "/v1/project-assistants/status" && e.options.WireSourceStatus != nil {
		source, statusErr := e.CheckStatus(r.Context(), false)
		if statusErr == nil {
			var wire contract.ProjectAssistantSourceStatus
			wire, statusErr = e.options.WireSourceStatus(source)
			if statusErr == nil {
				var active int
				if e.options.ActiveTurns != nil {
					active, statusErr = e.options.ActiveTurns(r.Context())
				}
				if statusErr == nil {
					encoded, statusErr = json.Marshal(contract.ProjectAssistantSourcesResponse{
						ContractVersion: pa.ContractVersion,
						ActiveTurns:     int64(active),
						Sources:         []contract.ProjectAssistantSourceStatus{wire},
					})
				}
			}
		}
		if statusErr != nil {
			e.writeFailure(w, statusErr)
			return
		}
	} else if _, err = e.CheckStatus(r.Context(), true); err != nil {
		e.writeFailure(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(append(encoded, '\n'))
}
