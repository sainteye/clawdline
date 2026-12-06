package projectassistantacp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// promptAttachments describes prompt pictures for the same validation a
// stored message passes; the digest is recomputed from the bytes.
func promptAttachments(images []app.PromptImage) []pa.Attachment {
	out := make([]pa.Attachment, 0, len(images))
	for _, image := range images {
		sum := sha256.Sum256(image.Data)
		out = append(out, pa.Attachment{ID: hex.EncodeToString(sum[:]), MediaType: image.MediaType, Bytes: int64(len(image.Data))})
	}
	return out
}

// memoryUpdate is Codync's change notice (host/src/chat/memory/mod.rs
// change_notice): the whole memory replaces what the session heard before.
func memoryUpdate(memory string) string {
	if strings.TrimSpace(memory) == "" {
		memory = "(empty)"
	}
	return "<memory_update>\nYour memory changed. This is all of it now and replaces any earlier memory in this conversation.\n" + memory + "\n</memory_update>"
}

// toolMarkup matches a segment that is nothing but a tool call written out as
// text. Claude Code's adapter can stream a call's markup as message chunks
// before the call itself (observed with ToolSearch on 2026-11-14); it is not
// a reply. Markup inside a segment with other text is left alone.
var toolMarkup = regexp.MustCompile(`^(?s)(<function_calls>\s*)?(<invoke name="[^"]+">.*?</invoke>\s*)+(</function_calls>)?$`)

// controlTag matches an internal control tag a model can echo at the very
// start of a reply. On 2026-11-29 one Claude Code reply in 123 began with
// <thinking_mode>interactive</thinking_mode>; neither Clawdline, the adapter
// nor Claude Code 2.1.332 contains that text, so the model wrote it. Only
// this tag with a one-word value, and only at the start, is removed.
var controlTag = regexp.MustCompile(`^\s*<thinking_mode>[A-Za-z_-]{1,32}</thinking_mode>\s*`)

// withoutControlTag drops leading control tags from a reply. A reply that
// is nothing else is kept, so a tag never turns a reply into no reply.
func withoutControlTag(text string) string {
	rest := text
	for m := controlTag.FindStringIndex(rest); m != nil; m = controlTag.FindStringIndex(rest) {
		rest = rest[m[1]:]
	}
	if strings.TrimSpace(rest) == "" {
		return text
	}
	return rest
}

// closeSegment ends the current reply segment, dropping it when it is only
// tool-call markup and dropping a leading control tag. The caller holds c.mu.
func (c *Client) closeSegment() {
	if c.segmentStart <= len(c.partial) {
		if seg := withoutControlTag(c.partial[c.segmentStart:]); len(seg) != len(c.partial)-c.segmentStart {
			c.partial = c.partial[:c.segmentStart] + seg
			c.answerStart = min(c.answerStart, len(c.partial))
		}
	}
	if c.segmentStart <= len(c.partial) && toolMarkup.MatchString(strings.TrimSpace(c.partial[c.segmentStart:])) {
		c.partial = strings.TrimRight(c.partial[:c.segmentStart], "\n")
		c.segmentStart = len(c.partial)
		c.answerStart = min(c.answerStart, c.segmentStart)
	}
	c.segmentClosed = false
}

// VerifiedImageSteering lists the adapter builds a real model was observed
// reading a picture sent into a running reply (verified 2026-11-27).
// A picture follow-up for any other build waits for its own turn; text
// steering depends only on the declared capability. Empty it to queue every
// picture follow-up.
var VerifiedImageSteering = []AdapterBuild{
	{Agent: pa.ClaudeCode, Name: "@agentclientprotocol/claude-agent-acp", Version: ClaudeAdapterVersion},
	{Agent: pa.Codex, Name: "@agentclientprotocol/codex-acp", Version: CodexAdapterVersion},
}

// AdapterBuild is an adapter as its initialize answer names it.
type AdapterBuild struct {
	Agent         pa.Agent
	Name, Version string
}

// setInputCapabilities records what this initialize declared. Pictures
// steer only when steering, image input and a verified build all hold.
func (c *Client) setInputCapabilities(build AdapterBuild, steering, images bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.steering, c.promptImages = steering, images
	c.imageSteering = steering && images && slices.Contains(VerifiedImageSteering, build)
	if !steering && c.steerServer != nil {
		c.steering, c.imageSteering, c.hookSteering = true, false, true
	}
}

func (c *Client) SupportsSteering(images bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.steering && (!images || c.imageSteering)
}

// Steer is Codync's hand_to_agent: the message goes into the running turn
// through ACP _session/steering; a turn that just ended answers
// promptRequired instead of starting one. What the agent writes next starts a
// new paragraph of the reply.
func (c *Client) Steer(ctx context.Context, q app.PromptRequest) (app.SteerOutcome, error) {
	if err := pa.CheckFence(q.Turn.Fence, c.fence); err != nil {
		return "", app.SteerRefused(err)
	}
	if !c.SupportsSteering(len(q.Images) != 0) {
		return "", app.SteerRefused(refusal(pa.Unsupported, app.SteeringField))
	}
	text, err := promptInputText(q)
	if err != nil {
		return "", app.SteerRefused(err)
	}
	blocks, err := promptBlocks(withReplyLanguage(text, q.ReplyLanguage), q.Images, q.Quote)
	if err != nil {
		return "", app.SteerRefused(err)
	}
	ctx, cancel := context.WithTimeout(ctx, c.l.RPCTimeout)
	defer cancel()
	p, err := c.beginChecked(ctx, "_session/steering", map[string]any{
		"sessionId": c.SessionID(), "prompt": blocks, "_meta": map[string]any{"steering": map[string]string{"idleBehavior": "promptRequired"}},
	}, func() error { return c.beforeSteer(q.Turn.ID) })
	switch {
	case errors.Is(err, errSteerNext):
		return app.SteerNext, nil
	case errors.Is(err, errSteerDeferred):
		return app.SteerDeferred, nil
	case errors.Is(err, errSteerPermissionPending):
		return app.SteerPermissionPending, nil
	case errors.Is(err, errWriteNotStarted):
		return "", app.SteerRefused(err)
	case err != nil:
		return "", err
	}
	b, err := p.waitResult(ctx)
	if errors.Is(err, errSteerImagesUnsupported) {
		return app.SteerImagesUnsupported, nil
	}
	if err != nil {
		var rpc *app.ProviderFailure
		if errors.As(err, &rpc) && rpc.RPCCode == -32601 {
			return "", app.SteerRefused(refusal(pa.Unsupported, app.SteeringField))
		}
		return "", err
	}
	var answer struct {
		Outcome string `json:"outcome"`
	}
	if json.Unmarshal(b, &answer) != nil {
		return "", refusal(pa.OutcomeUnknown, "steering_answer")
	}
	switch outcome := app.SteerOutcome(answer.Outcome); outcome {
	case app.SteerJoined, app.SteerNext, app.SteerDeferred:
		return outcome, nil
	default:
		return "", refusal(pa.OutcomeUnknown, "steering_answer")
	}
}

// Codex ACP 2.6.0 checks this model limit before invoking turn/steer.
func codexSteerImageRefusal(err *rpcError) bool {
	if err.Code != -32600 {
		return false
	}
	const message = "The current model does not support image input"
	var detail string
	_ = json.Unmarshal(err.Data, &detail)
	return err.Message == message || detail == message
}

var (
	errSteerNext              = errors.New("the active prompt ended before steering")
	errSteerDeferred          = errors.New("the active prompt is sealed against steering")
	errSteerPermissionPending = errors.New("a permission is pending before steering")
	errSteerImagesUnsupported = errors.New("the model refused an image before steering")
)

// Check at the native writer, after waiting for the pipe. A permission the
// reader has received still counts while its event is waiting for the actor.
func (c *Client) beforeSteer(turnID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failure != nil {
		return c.failure
	}
	if turnID == "" || c.turnID != turnID || c.promptID == "" {
		return errSteerNext
	}
	if c.permissionsSealed {
		if c.cancelled {
			return errSteerDeferred
		}
		return errSteerNext
	}
	if c.permissionInbox != 0 || len(c.permissions) != 0 {
		return errSteerPermissionPending
	}
	c.segmentClosed = true
	return nil
}

// SendFileReminder follows a person's message in a resumed session, whose
// frozen instructions may not yet say how to hand over a file.
const SendFileReminder = "[Clawdline: send_file(path, name?) shares a file in your working directory, such as an image you made, as a card in this chat; pictures show in place. Use it instead of a local path or file:// link, which the user cannot open.]"

// withSendFileReminder appends SendFileReminder to a person's own message when
// the session's instructions may predate it. Bot requests, replies and host
// notices cannot use send_file, so they are left alone.
func withSendFileReminder(text string, remind bool, origin pa.TurnOrigin) string {
	if !remind || origin != pa.UserOrigin && origin != "" {
		return text
	}
	return text + "\n\n" + SendFileReminder
}
