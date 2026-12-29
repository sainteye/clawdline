package projectassistantacp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/acprpc"
	"github.com/sainteye/clawdline/internal/adapters/grok"
	acpmcp "github.com/sainteye/clawdline/internal/adapters/projectassistantacp/mcp"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	mc "github.com/sainteye/clawdline/internal/domain/modelcatalog"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type frame = acprpc.Frame
type rpcError = acprpc.RPCError
type response = acprpc.Response

type incoming struct {
	f   frame
	err error
}
type pendingMeta struct {
	ordered  bool
	steering bool
}
type nativePermission struct {
	turnID  string
	id      json.RawMessage
	options map[string]pa.PermissionOption
}

type Client struct {
	p        *Process
	l        Limits
	fence    pa.Fence
	agent    pa.Agent
	sink     func(context.Context, app.ProtocolEvent) error
	readOnly func([]byte) bool
	mu       sync.Mutex
	pending  *acprpc.PendingTable[pendingMeta]
	queue    *acprpc.Queue[incoming]
	rpcSlots chan struct{}

	life    clientLifecycle
	caps    clientCapabilities
	session clientSessionState
	turn    clientTurnState
	perms   clientPermissionState
	steer   clientSteerState
	mcp     clientMCPState
}

func NewClient(p *Process, l Limits, fence pa.Fence, sink func(context.Context, app.ProtocolEvent) error, readOnly func([]byte) bool) (*Client, error) {
	return newClient(p, l, fence, sink, readOnly, "")
}

func newClient(p *Process, l Limits, fence pa.Fence, sink func(context.Context, app.ProtocolEvent) error, readOnly func([]byte) bool, agent pa.Agent) (*Client, error) {
	if p == nil || sink == nil {
		return nil, refusal(pa.Invalid, "acp_client")
	}
	if err := l.Validate(); err != nil {
		return nil, err
	}
	if err := pa.CheckFence(fence, fence); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		p:        p,
		l:        l,
		fence:    fence,
		agent:    agent,
		sink:     sink,
		readOnly: readOnly,
		pending:  acprpc.NewPendingTable[pendingMeta](),
		queue:    acprpc.NewQueue[incoming](),
		rpcSlots: make(chan struct{}, l.RPCPending),
		life: clientLifecycle{
			ctx:        ctx,
			cancel:     cancel,
			workerDone: make(chan struct{}),
		},
		perms: clientPermissionState{
			pending: make(map[string]nativePermission),
		},
	}
	go c.consume()
	go c.read()
	return c, nil
}

type initializeReply struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		LoadSession        bool `json:"loadSession"`
		PromptCapabilities struct {
			Image bool `json:"image"`
		} `json:"promptCapabilities"`
		MCPCapabilities struct {
			HTTP bool `json:"http"`
		} `json:"mcpCapabilities"`
		SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
		Meta                map[string]json.RawMessage `json:"_meta"`
	} `json:"agentCapabilities"`
	AgentInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
	// Both supplied adapters advertise _session/steering here.
	Meta struct {
		Steering struct {
			Supported bool `json:"supported"`
		} `json:"steering"`
	} `json:"_meta"`
}

func newMCPHost(l Limits, slots chan struct{}) acpmcp.Host {
	return acpmcp.Host{
		Limits: acpmcp.Limits{
			Notifications:  l.Notifications,
			FrameBytes:     l.FrameBytes,
			WriteTimeout:   l.WriteTimeout,
			CleanupTimeout: l.CleanupTimeout,
			RPCTimeout:     l.RPCTimeout,
		},
		Slots: slots,
		StartConnector: func(ctx context.Context, executable string, args, env []string, dir string) (acpmcp.ConnectorProcess, error) {
			return StartProcess(ctx, ProcessOptions{
				Configuration: Configuration{Executable: executable, Arguments: args, Environment: env},
				Directory:     dir,
				Limits:        l,
			})
		},
		ReserveExtension: reserveExtension,
		OnToolRefusal:    notifyToolRefusalObservers,
	}
}

func (c *Client) openMCP(parent context.Context, q app.OpenRequest) (OwnedMCP, error) {
	owned, err := acpmcp.Open(parent, q, newMCPHost(c.l, c.rpcSlots))
	return OwnedMCP(owned), err
}

func (c *Client) initialize(ctx context.Context, q app.OpenRequest) error {
	c.setRestartReadOnly(q.RestartReadOnly)
	c.session.discoveryGuidance = acpmcp.DiscoveryTurnGuidance(q.Tools)
	c.session.scratchDir = q.ScratchDir
	err := c.initializeSession(ctx, q, false)
	if err == nil && q.Bot.Agent == pa.Grok && !c.caps.discovery {
		c.refreshGrokContext(ctx)
	}
	return err
}

func (c *Client) validateInitializedCapabilities(ctx context.Context, q app.OpenRequest, maintenance bool, rawInit []byte) (initializeReply, error) {
	var initialized initializeReply
	if err := json.Unmarshal(rawInit, &initialized); err != nil {
		return initializeReply{}, refusal(pa.Unsupported, "initialize_response")
	}
	c.setInputCapabilities(AdapterBuild{Agent: q.Bot.Agent, Name: initialized.AgentInfo.Name, Version: initialized.AgentInfo.Version},
		initialized.Meta.Steering.Supported, initialized.AgentCapabilities.PromptCapabilities.Image)
	if initialized.ProtocolVersion != 1 {
		return initializeReply{}, refusal(pa.ProviderVersionUnsupported, "acp_protocol_version")
	}
	adapterName := adapterPackage(q.Bot.Agent)
	if q.Bot.Agent == pa.Gemini {
		adapterName = "Antigravity ACP Server"
	}
	if q.Bot.Agent != pa.Grok && c.caps.adapterVersion != "" && (initialized.AgentInfo.Version != c.caps.adapterVersion || initialized.AgentInfo.Name != adapterName) {
		return initializeReply{}, refusal(pa.ProviderVersionUnsupported, "acp_adapter_identity")
	}
	if !maintenance && q.Bot.Agent == pa.Codex && !hasCapability(initialized.AgentCapabilities.SessionCapabilities["systemPrompt"]) {
		return initializeReply{}, refusal(pa.Unsupported, "system_prompt")
	}
	if q.Bot.Agent == pa.ClaudeCode && !hasCapability(initialized.AgentCapabilities.Meta["claudeCode"]) {
		return initializeReply{}, refusal(pa.Unsupported, "claude_session_options")
	}
	if c.mcp.owned != nil && !initialized.AgentCapabilities.MCPCapabilities.HTTP {
		return initializeReply{}, refusal(pa.Unsupported, "http_mcp")
	}
	if q.Bot.Agent == pa.Grok {
		if err := c.authenticateGrok(ctx, rawInit); err != nil {
			return initializeReply{}, err
		}
	}
	if q.Bot.Agent == pa.Gemini {
		if err := c.authenticateGemini(ctx, rawInit); err != nil {
			return initializeReply{}, err
		}
		if !c.caps.discovery {
			c.session.openingInstructions = systemPrompt(q)
		}
	}
	return initialized, nil
}

func (c *Client) resolveOpenSessionMethod(q app.OpenRequest, initialized initializeReply) (string, error) {
	if !q.Resume {
		return "session/new", nil
	}
	switch {
	case q.Bot.Agent == pa.Grok:
		if !hasCapability(initialized.AgentCapabilities.SessionCapabilities["resume"]) {
			return "", refusal(pa.ResumeUnsupported, "native_resume")
		}
		return "session/resume", nil
	case q.Bot.Agent == pa.Gemini && hasCapability(initialized.AgentCapabilities.SessionCapabilities["resume"]):
		// Resume without replaying native transcript text into the Bot.
		return "session/resume", nil
	case initialized.AgentCapabilities.LoadSession:
		return "session/load", nil
	default:
		return "", refusal(pa.ResumeUnsupported, "load_session")
	}
}

func (c *Client) initializeSession(ctx context.Context, q app.OpenRequest, maintenance bool) error {
	if maintenance && (!q.Resume || q.Bot.Agent != pa.Codex || c.mcp.owned != nil) {
		return refusal(pa.ScopeDenied, "native_maintenance_open")
	}
	caps := map[string]any{"session": map[string]any{"compaction": map[string]any{}}}
	c.caps.sessionFailures = !maintenance && (q.Bot.Agent == pa.ClaudeCode || q.Bot.Agent == pa.Codex)
	if c.caps.sessionFailures {
		caps["_meta"] = map[string]any{"jetbrains": map[string]any{"air": map[string]any{
			"version": 1, "capabilities": []string{"sessionFailure"},
		}}}
	}
	init := map[string]any{"protocolVersion": 1, "clientCapabilities": caps, "clientInfo": map[string]string{"name": "clawdline", "version": pa.ContractVersion}}
	if q.Bot.Agent == pa.Grok {
		init["_meta"] = map[string]string{"clientType": "extension"}
	}
	b, err := c.call(ctx, "initialize", init)
	if err != nil {
		return err
	}
	initialized, err := c.validateInitializedCapabilities(ctx, q, maintenance, b)
	if err != nil {
		return err
	}
	c.caps.remindFiles = q.Resume && q.Bot.Agent != pa.Gemini
	if q.Resume && q.PersistNativeSession && !nativeSessionUUID.MatchString(q.Binding.NativeSessionID) {
		return refusal(pa.ScopeDenied, "native_session_id")
	}
	// Maintenance loads existing history without applying a chat prompt,
	// tool server, model, mode or runtime setting.
	params := map[string]any{"cwd": q.Directory, "mcpServers": []any{}}
	if !maintenance {
		params, err = sessionParameters(q, c.mcp.owned)
		if err != nil {
			return err
		}
	}
	method, err := c.resolveOpenSessionMethod(q, initialized)
	if err != nil {
		return err
	}
	if q.Resume {
		params["sessionId"] = q.Binding.NativeSessionID
		c.mu.Lock()
		c.session.id = q.Binding.NativeSessionID
		c.mu.Unlock()
	}
	if q.Bot.Agent == pa.Gemini {
		if err := checkGeminiSettings(c.caps.geminiSettings); err != nil {
			return err
		}
	}
	b, err = c.call(ctx, method, params)
	if err != nil {
		var f *pa.Failure
		var provider *app.ProviderFailure
		if q.Bot.Agent == pa.Gemini && errors.As(err, &provider) && provider.Reason == app.ProviderSignedOut {
			return geminiSignIn()
		}
		if q.Resume && errors.As(err, &f) && strings.HasPrefix(f.Field, "rpc_") {
			// The native side answered that it cannot load this session, for
			// example after its transcript moved. The caller starts anew.
			return refusal(pa.ResumeUnsupported, "native_session_missing")
		}
		return err
	}
	var session struct {
		SessionID string `json:"sessionId"`
		Modes     *struct {
			CurrentModeID  string `json:"currentModeId"`
			AvailableModes []struct {
				ID string `json:"id"`
			} `json:"availableModes"`
		} `json:"modes"`
	}
	if err = json.Unmarshal(b, &session); err != nil {
		return refusal(pa.Invalid, "session_response")
	}
	if q.Resume && session.SessionID == "" {
		session.SessionID = q.Binding.NativeSessionID
	}
	if q.Resume && session.SessionID != q.Binding.NativeSessionID {
		return refusal(pa.ScopeDenied, "native_session_id_changed")
	}
	if q.PersistNativeSession && !nativeSessionUUID.MatchString(session.SessionID) {
		return refusal(pa.Invalid, "native_session_id")
	}
	if session.SessionID == "" {
		return refusal(pa.Invalid, "session_id")
	}
	c.mu.Lock()
	c.session.id = session.SessionID
	c.mu.Unlock()
	if maintenance {
		return nil
	}
	// A local title keeps the adapter from asking a separate model to summarize the first message.
	if _, ok := mc.RouterChoice(q.Bot.RuntimeSettings.Model); ok && q.Bot.Agent == pa.Codex && !c.caps.discovery && !q.Resume {
		if _, err = c.call(ctx, "session/set_title", map[string]string{"sessionId": session.SessionID, "title": q.Bot.Name}); err != nil {
			return err
		}
	}
	c.caps.configuration, err = c.configureModel(ctx, q.Bot, b, !c.caps.discovery || c.caps.discoveryApply)
	if err != nil {
		return err
	}
	if c.caps.discovery {
		return nil
	}
	if model := modelLabel(c.caps.configuration); model != "" {
		c.mu.Lock()
		c.session.observedModel = model
		c.mu.Unlock()
	}
	// Grok's session modes are a separate control from its launch-level
	// permission mode. The Bot's permission mode is set on the command line.
	if session.Modes == nil && (q.Bot.Agent == pa.Gemini || q.RestartReadOnly) {
		return refusal(pa.Unsupported, "agent_mode")
	}
	if q.Bot.Agent == pa.Grok || session.Modes == nil {
		return nil
	}
	return c.applyMode(ctx, q.Bot, session.SessionID, session.Modes.CurrentModeID, func(id string) bool {
		for _, m := range session.Modes.AvailableModes {
			if m.ID == id {
				return true
			}
		}
		return false
	})
}

func (c *Client) authenticateGrok(ctx context.Context, initialized []byte) error {
	valid, cached := grok.ACPIdentity(initialized)
	if !valid {
		return refusal(pa.ProviderVersionUnsupported, "grok_cli")
	}
	signIn := func() error {
		return &app.ProviderFailure{Reason: app.ProviderSignedOut, Cause: refusal(pa.AuthRejected, "grok_login")}
	}
	if !cached {
		return signIn()
	}
	raw, err := c.call(ctx, "authenticate", map[string]any{
		"methodId": "cached_token", "_meta": map[string]bool{"headless": true},
	})
	if err != nil {
		var provider *app.ProviderFailure
		if errors.As(err, &provider) && provider.Reason == app.ProviderSignedOut {
			return signIn()
		}
		return err
	}
	if problem := grok.PersonalAccountProblem(raw); problem != "" {
		return refusal(pa.AuthRejected, "grok_"+problem)
	}
	return nil
}

func geminiSignIn() error {
	return &app.ProviderFailure{Reason: app.ProviderSignedOut, Cause: refusal(pa.AuthRejected, "gemini_login")}
}

func (c *Client) authenticateGemini(ctx context.Context, initialized []byte) error {
	if err := checkGeminiSettings(c.caps.geminiSettings); err != nil {
		return err
	}
	var offer struct {
		Methods []struct {
			ID string `json:"id"`
		} `json:"authMethods"`
	}
	if json.Unmarshal(initialized, &offer) != nil {
		return refusal(pa.ProviderVersionUnsupported, "gemini_cli")
	}
	for _, method := range offer.Methods {
		if method.ID != "oauth-personal" {
			continue
		}
		_, err := c.call(ctx, "authenticate", map[string]string{"methodId": method.ID})
		var provider *app.ProviderFailure
		if errors.As(err, &provider) && provider.Reason == app.ProviderSignedOut {
			return geminiSignIn()
		}
		return err
	}
	return refusal(pa.ProviderVersionUnsupported, "gemini_cli")
}

// applyMode puts the session in the Bot's mode, as Codync does with
// session/set_mode. Claude's adapter already falls back from Auto to Accept
// edits on a model without Auto, so that session is left as it is; any other
// mode the agent does not offer refuses the turn rather than run it in another.
func (c *Client) applyMode(ctx context.Context, bot pa.Bot, sid, current string, offered func(string) bool) error {
	want := pa.NativeMode(bot.Agent, bot.Mode)
	if current == want {
		return nil
	}
	if bot.Agent == pa.Gemini && want == pa.AutoMode && !offered(want) {
		// Where the native terminal sandbox is unavailable, ask for review.
		want = "default"
		if current == want {
			return nil
		}
	}
	if !offered(want) {
		if bot.Agent == pa.ClaudeCode && want == "auto" && current == "acceptEdits" {
			return nil
		}
		return refusal(pa.Unsupported, "agent_mode")
	}
	if _, err := c.call(ctx, "session/set_mode", map[string]string{"sessionId": sid, "modeId": want}); err != nil {
		return refusal(pa.Unsupported, "agent_mode")
	}
	return nil
}

func (c *Client) SessionID() string { c.mu.Lock(); defer c.mu.Unlock(); return c.session.id }

func (c *Client) Usage() app.SessionUsage {
	c.mu.Lock()
	usage := app.SessionUsage{PendingRPC: len(c.rpcSlots), PendingPermissions: len(c.perms.pending), QueuedNotifications: c.queue.Len(), CapturedBytes: len(c.turn.partial)}
	c.mu.Unlock()
	c.p.mu.Lock()
	usage.StderrBytes = len(c.p.stderr)
	c.p.mu.Unlock()
	return usage
}

func (c *Client) Send(ctx context.Context, q app.PromptRequest) (app.PendingPrompt, error) {
	if err := pa.CheckFence(q.Turn.Fence, c.fence); err != nil {
		return nil, err
	}
	if q.Compact {
		return c.sendCompact(ctx, q)
	}
	if (c.agent == pa.Grok || c.agent == pa.Gemini) && len(q.Images) > 0 && !c.caps.promptImages {
		return nil, refusal(pa.Unsupported, "images")
	}
	if c.agent == pa.Gemini {
		if err := checkGeminiSettings(c.caps.geminiSettings); err != nil {
			return nil, err
		}
	}
	text, err := promptInputText(q)
	if err != nil {
		return nil, err
	}
	// As in Codync, a native session hears its instructions and memory once:
	// the instructions are in its system prompt, and a fresh session's first
	// prompt carries the handoff with the filtered memory. A resumed session
	// already holds both; when memory changed since, its next prompt carries
	// all of memory as it is now. Forgetting or new instructions start a fresh
	// session, so otherwise later prompts carry only the person's text.
	text = withSendFileReminder(text, c.caps.remindFiles, q.Turn.Origin)
	if dir := c.session.scratchDir; dir != "" {
		text += "\n\nBot scratch directory: " + strconv.Quote(dir) + ". Put temporary files for the user, including HTML artifacts and images, here to keep the worktree clean. Use their absolute paths in Clawdline's file tools."
	}
	// Tool settings can change while the native chat retains its earlier context.
	if c.session.discoveryGuidance != "" && pa.DirectUserTurn(q.Turn) {
		text += "\n\n" + c.session.discoveryGuidance
	}
	if q.Handoff != nil {
		opening, err := q.Handoff.Opening(q.Turn, q.Context)
		if err != nil {
			return nil, err
		}
		text = opening + "\n" + text
	} else if q.Compacted {
		// The agent compacted its context last turn: repeat memory once.
		text = compactionRedelivery(q.Context.Text) + "\n" + text
	} else if q.MemoryChanged {
		text = memoryUpdate(q.Context.Text) + "\n" + text
	} else if q.OpeningMemory && strings.TrimSpace(q.Context.Text) != "" {
		text = openingMemory(q.Context.Text) + "\n" + text
	}
	deadline, _ := ctx.Deadline()
	c.mu.Lock()
	instructions := c.session.openingInstructions
	c.mu.Unlock()
	if instructions != "" {
		text = "<clawdline_instructions>\n" + instructions + "\n</clawdline_instructions>\n\n" + text
	}
	blocks, err := promptBlocks(withReplyLanguage(text, q.ReplyLanguage), q.Images, q.Quote)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.session.compaction != nil {
		c.mu.Unlock()
		return nil, refusal(pa.Revoked, "compaction_lifetime")
	}
	if c.perms.sealed {
		c.mu.Unlock()
		return nil, refusal(pa.Revoked, "prompt_lifetime")
	}
	if c.turn.id != "" {
		c.mu.Unlock()
		return nil, refusal(pa.CapacityFull, "active_prompt")
	}
	c.turn.id = q.Turn.ID
	c.turn.promptDeadline = deadline
	c.turn.partial, c.turn.segmentStart, c.turn.segmentClosed, c.turn.messageID = "", 0, false, ""
	c.turn.answerStart, c.turn.toolSinceText, c.turn.toolObserved = 0, false, false
	c.turn.traceSegment, c.turn.traceTools = pa.Trace{}, nil
	sid := c.session.id
	c.mu.Unlock()
	p, err := c.begin(ctx, "session/prompt", map[string]any{"sessionId": sid, "prompt": blocks})
	if err != nil {
		if acprpc.IsBeforeWrite(err) {
			c.rollbackTurn(q.Turn.ID)
		}
		return nil, err
	}
	c.mu.Lock()
	c.session.openingInstructions = ""
	c.mu.Unlock()
	return &promptPending{rpc: p, deadline: deadline}, nil
}

func (c *Client) rollbackTurn(turnID string) {
	c.mu.Lock()
	if c.turn.id == turnID {
		c.turn.id = ""
		c.turn.promptID = ""
		c.turn.promptDeadline = time.Time{}
	}
	c.mu.Unlock()
}

func promptInputText(q app.PromptRequest) (string, error) {
	var ids []string
	for _, file := range q.Files {
		if err := pa.ValidateInput(file.File); err != nil {
			return "", err
		}
		if !filepath.IsAbs(file.Path) {
			return "", refusal(pa.ScopeDenied, "input_path")
		}
		ids = append(ids, file.File.ID)
	}
	if err := pa.ValidateInputSend(q.Text, promptAttachments(q.Images), ids); err != nil {
		return "", err
	}
	text := q.Text
	if len(q.Files) > 0 {
		text += "\n\nAttached files (explicitly provided for this message; read with your native tools):"
		for _, file := range q.Files {
			quoted, _ := json.Marshal(file.Path)
			text += "\n- " + string(quoted)
		}
	}
	return text, nil
}

func promptBlocks(text string, images []app.PromptImage, quote *app.PromptQuote) ([]any, error) {
	blocks := make([]any, 0, len(images)+2)
	// Pictures go first as native ACP image blocks, as Codync sends them.
	for _, image := range images {
		blocks = append(blocks, map[string]string{"type": "image", "mimeType": image.MediaType, "data": base64.StdEncoding.EncodeToString(image.Data)})
	}
	if quote != nil {
		if err := pa.ValidateUserMessage(quote.Text); err != nil {
			return nil, err
		}
		if quote.MessageID == "" {
			return nil, refusal(pa.Invalid, "quote_id")
		}
		blocks = append(blocks, map[string]string{"type": "text", "text": "Referenced message (" + quote.MessageID + "):\n" + quote.Text})
	}
	return append(blocks, map[string]string{"type": "text", "text": text}), nil
}

type promptPending struct {
	rpc      *pendingRPC
	deadline time.Time
}

func (p *promptPending) Wait(ctx context.Context) (app.PromptResult, error) {
	if !p.deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, p.deadline)
		defer cancel()
	}
	b, err := p.rpc.waitResult(ctx)
	if err != nil {
		var failure *app.ProviderFailure
		if errors.As(err, &failure) && failure.LimitCode() != "" {
			p.rpc.c.mu.Lock()
			noOutput := p.rpc.c.turn.partial == "" && !p.rpc.c.session.cancelled && p.rpc.c.session.failure == nil
			p.rpc.c.mu.Unlock()
			err = &app.PromptLimitFailure{Failure: failure, NoOutput: noOutput}
		}
		return app.PromptResult{}, err
	}
	var result struct {
		Text       string `json:"text"`
		StopReason string `json:"stopReason"`
	}
	if err = json.Unmarshal(b, &result); err != nil {
		return app.PromptResult{}, refusal(pa.ExecutionEffectUnknown, "prompt_result")
	}
	p.rpc.c.mu.Lock()
	noOutput := p.rpc.c.turn.partial == "" && result.Text == ""
	p.rpc.c.turn.closeSegment()
	partial := strings.TrimSpace(p.rpc.c.turn.partial[p.rpc.c.turn.segmentStart:])
	answer := strings.TrimSpace(p.rpc.c.turn.partial[p.rpc.c.turn.answerStart:])
	p.rpc.c.turn.traceSegment, p.rpc.c.turn.traceTools = pa.Trace{}, nil
	cancelled := p.rpc.c.session.cancelled
	toolObserved := p.rpc.c.turn.toolObserved
	sessionFailure := p.rpc.c.session.failure
	p.rpc.c.turn.id = ""
	p.rpc.c.mu.Unlock()
	result.Text = withoutControlTag(result.Text)
	if result.Text != "" {
		answer = result.Text
	} else {
		result.Text = partial
	}
	if cancelled || result.StopReason == "cancelled" {
		return app.PromptResult{}, refusal(pa.ExecutionEffectUnknown, "prompt_stopped")
	}
	if p.rpc.c.caps.sessionFailures {
		if err := airPromptFailure(p.rpc.c.agent, b, result.StopReason, !noOutput); err != nil {
			return app.PromptResult{}, err
		}
	}
	if result.StopReason == "refusal" {
		return app.PromptResult{}, &app.PromptRefusalFailure{
			Detail:   pa.SanitizeFailureDetail(result.Text),
			NoEffect: !toolObserved && sessionFailure == nil,
			Cause:    refusal(pa.Unsupported, "prompt_refusal"),
		}
	}
	if p.rpc.c.agent == pa.Gemini && result.StopReason == "quota_exhausted" {
		failure := &app.ProviderFailure{Reason: app.ProviderUsageExhausted, Cause: refusal(pa.Unsupported, "prompt_quota")}
		return app.PromptResult{}, &app.PromptLimitFailure{Failure: failure, NoOutput: noOutput}
	}
	if (p.rpc.c.agent == pa.Grok && result.StopReason != "end_turn") || (p.rpc.c.agent == pa.Gemini && result.StopReason == "") {
		return app.PromptResult{}, refusal(pa.ExecutionEffectUnknown, "prompt_result")
	}
	if result.StopReason == "max_tokens" || result.StopReason == "max_turn_requests" {
		return app.PromptResult{}, refusal(pa.Unsupported, "prompt_"+result.StopReason)
	}
	if p.rpc.c.agent == pa.Grok {
		p.rpc.c.refreshGrokContext(ctx)
	}
	return app.PromptResult{FinalText: result.Text, AnswerText: answer}, nil
}

var _ app.ProviderSession = (*Client)(nil)
