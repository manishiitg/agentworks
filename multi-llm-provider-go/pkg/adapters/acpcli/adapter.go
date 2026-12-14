package acpcli

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/interfaces"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/instructions"
)

// Adapter runs chat turns on an ACP agent. The model id names the agent.
type Adapter struct {
	modelID string
	logger  interfaces.Logger
}

// NewAdapter builds an acp-cli adapter for "<agentID>[/<model>]".
func NewAdapter(modelID string, logger interfaces.Logger) (*Adapter, error) {
	agentID, _ := SplitModelID(modelID)
	if _, ok := LookupAgent(agentID); !ok {
		return nil, fmt.Errorf("unknown ACP agent %q in model %q (want one of %s)", agentID, modelID, strings.Join(agentIDs(), ", "))
	}
	return &Adapter{modelID: strings.TrimSpace(modelID), logger: logger}, nil
}

func agentIDs() []string {
	var ids []string
	for _, agent := range Agents() {
		ids = append(ids, agent.ID)
	}
	return ids
}

// GetModelID returns the configured "<agentID>[/<model>]".
func (a *Adapter) GetModelID() string { return a.modelID }

// GetModelMetadata describes an agent model; prices are the agent's own.
func (a *Adapter) GetModelMetadata(modelID string) (*llmtypes.ModelMetadata, error) {
	if strings.TrimSpace(modelID) == "" {
		modelID = a.modelID
	}
	agentID, model := SplitModelID(modelID)
	agent, ok := LookupAgent(agentID)
	if !ok {
		return nil, fmt.Errorf("unknown ACP agent %q", agentID)
	}
	name := agent.Label
	if model != "" {
		name += " " + model
		for _, m := range AgentModels(agentID) {
			if m.ID == model && m.Name != "" {
				name = agent.Label + " " + m.Name
			}
		}
	}
	return &llmtypes.ModelMetadata{Provider: ProviderID, ModelID: modelID, ModelName: name, ModelSelectionMode: "dynamic", SupportsToolCalls: true}, nil
}

// GenerateContent runs one turn on the chat's agent process, launching it
// (or relaunching it when the launch changed) as needed.
func (a *Adapter) GenerateContent(ctx context.Context, messages []llmtypes.MessageContent, options ...llmtypes.CallOption) (*llmtypes.ContentResponse, error) {
	opts := &llmtypes.CallOptions{}
	for _, opt := range options {
		opt(opts)
	}
	modelID := a.modelID
	if strings.TrimSpace(opts.Model) != "" {
		modelID = strings.TrimSpace(opts.Model)
	}
	agentID, model := SplitModelID(modelID)
	agent, ok := LookupAgent(agentID)
	if !ok {
		return nil, fmt.Errorf("unknown ACP agent %q", agentID)
	}
	return generate(ctx, agent, model, messages, opts)
}

// Generate runs one turn for a provider with its own id that runs a
// registered agent (Agent.Provider); model is that provider's model id. opts carries this package's
// metadata keys (WithWorkingDir, WithInteractiveSessionID, ...).
func Generate(ctx context.Context, agentID, model string, messages []llmtypes.MessageContent, opts *llmtypes.CallOptions) (*llmtypes.ContentResponse, error) {
	agent, ok := lookupAny(agentID)
	if !ok {
		return nil, fmt.Errorf("unknown ACP agent %q", agentID)
	}
	if opts == nil {
		opts = &llmtypes.CallOptions{}
	}
	return generate(ctx, agent, strings.TrimSpace(model), messages, opts)
}

func generate(ctx context.Context, agent Agent, model string, messages []llmtypes.MessageContent, opts *llmtypes.CallOptions) (*llmtypes.ContentResponse, error) {
	if err := llmtypes.ValidateCodingCLILaunch(opts); err != nil {
		return nil, err
	}
	owner := stringMetadata(opts, MetadataKeyInteractiveSessionID)
	if owner == "" {
		return nil, fmt.Errorf("ACP turn needs an owner session id (WithInteractiveSessionID)")
	}
	chatModel, thought := model, strings.ToLower(strings.TrimSpace(opts.ReasoningEffort))
	model, thought = agent.splitModel(model, thought)
	workdir := stringMetadata(opts, MetadataKeyWorkingDir)
	if workdir == "" {
		var err error
		if workdir, err = os.Getwd(); err != nil {
			return nil, fmt.Errorf("resolve ACP working directory: %w", err)
		}
	}
	mode, err := toolMode(opts)
	if err != nil {
		return nil, err
	}
	system, prompt := foldMessages(messages, opts)
	mcpJSON := stringMetadata(opts, MetadataKeyMCPConfig)
	resume := stringMetadata(opts, MetadataKeyResumeSessionID)
	instructionsEmpty := strings.TrimSpace(system) == ""
	// Instruction changes are delivered in the turn message via instructions.Tracker
	// instead of restarting the ACP process and wiping the prompt cache (#4560).
	// Auto-review is a launch setting (the agent's permission flags differ), so a changed mode relaunches the
	// process, which resumes the same conversation.
	review := agent.AutoReviewMode != "" && llmtypes.CodingAgentAutoReviewForSession(ctx, owner)
	config := map[string]any{"agent": agent.ID, "working_dir": workdir, "mcp_config": mcpJSON, "native_tools_mode": mode, "instructions_empty": instructionsEmpty, "auto_review": review}
	fingerprint := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%t\x00%t", agent.ID, workdir, mcpJSON, mode, instructionsEmpty, review)
	parts := llmtypes.AgentProcessDigests(config)

	sessions.Lock()
	s := sessions.m[owner]
	sessions.Unlock()
	launchReason := "first"
	if s != nil {
		select {
		case <-s.rpc.done:
			CloseSession(owner)
			s, launchReason = nil, "process_exited"
		default:
			if s.fingerprint != fingerprint || (resume != "" && resume != s.currentSessionID()) {
				launchReason = "other_conversation"
				if s.fingerprint != fingerprint {
					launchReason = "launch_changed:" + llmtypes.AgentProcessChanged(s.parts, parts)
				}
				CloseSession(owner)
				s = nil
			} else {
				s.rpc.process.Reused(nil, "launch_unchanged")
			}
		}
	}
	if s == nil {
		if s, err = launch(ctx, agent, opts, owner, workdir, mode, mcpJSON, resume, system, review); err != nil {
			return nil, err
		}
		s.rpc.process.Launched(nil, launchReason)
		s.fingerprint, s.parts = fingerprint, parts
		if s.resumed {
			if s.baseInstructions != nil {
				if base, ok := s.baseInstructions(s.currentSessionID()); ok {
					s.instructions.Started(base)
					log.Printf("[ACP_CLI] session=%s agent=%s native_session=%s event=loaded_instructions source=store chars=%d matches=%t", owner, agent.ID, s.currentSessionID(), len(base), base == system)
				} else {
					s.instructions.Started("")
					log.Printf("[ACP_CLI] session=%s agent=%s native_session=%s event=loaded_instructions source=unavailable reason=store_unreadable", owner, agent.ID, s.currentSessionID())
				}
			} else {
				s.instructions.Started(system)
			}
		} else if agent.SessionMeta != nil {
			s.instructions.Started(system)
		} else {
			s.instructions.Started("")
		}
		sessions.Lock()
		sessions.m[owner] = s
		sessions.Unlock()
	}
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	s.mu.Lock()
	s.chatModel = chatModel
	s.mu.Unlock()
	if err := s.selectModel(ctx, model); err != nil {
		return nil, err
	}
	s.applyThought(ctx, thought)
	// Persist the native session ID before the prompt runs so a cancelled or
	// timed-out turn can still be resumed or compacted afterward.
	if opts.OnCodingProviderSession != nil && s.currentSessionID() != "" {
		opts.OnCodingProviderSession(llmtypes.CodingProviderSessionHandle{
			Provider:        s.agent.providerID(),
			Transport:       llmtypes.CodingProviderTransportACP,
			NativeSessionID: s.currentSessionID(),
			WorkingDir:      s.workdir,
			Model:           chatModel,
			Status:          llmtypes.CodingProviderSessionStatusIdle,
		})
	}
	if llmtypes.CodingProviderLaunchOnlyFromOptions(opts) {
		return s.response("", nil), nil
	}
	if strings.TrimSpace(prompt) == "" && !hasPendingImages(ctx, owner, messages) {
		return nil, fmt.Errorf("%s prompt is empty", agent.Label)
	}
	planTurn := llmtypes.NativePlanModeForSession(ctx, owner)
	if planTurn {
		restore, err := s.planTurn(ctx)
		if err != nil {
			return nil, err
		}
		defer restore()
	}
	// A slash command (agy's /compact) must reach the agent first in the prompt;
	// the instructions then wait for the next ordinary prompt.
	rawPrompt := prompt
	command := strings.HasPrefix(strings.TrimSpace(prompt), "/")
	if s.lostResume != "" && !command {
		// The fresh conversation that replaced a lost one starts with the chat's recovered context.
		if handoff := llmtypes.CodingAgentResumeFallbackForSession(ctx, owner); handoff != nil {
			prompt = handoff(prompt)
			log.Printf("[ACP_CLI] session=%s agent=%s action=recovered_context lost=%s native_session=%s", owner, agent.ID, s.lostResume, s.currentSessionID())
			s.lostResume = ""
		}
	}
	var deliveredInstructions func()
	if !command {
		var delivery instructions.Delivery
		delivery, deliveredInstructions = s.instructions.Next(system)
		if delivery.Kind != instructions.None {
			kind := "diff"
			if delivery.Kind == instructions.Full {
				kind = "full"
			}
			log.Printf("[ACP_CLI] session=%s agent=%s native_session=%s event=instructions_delivered kind=%s chars=%d of=%d", owner, agent.ID, s.currentSessionID(), kind, len(delivery.Text), len(system))
		}
		prompt = instructions.InMessage(delivery, prompt)
	}
	if planTurn && !command && s.agent.ID == "agy" {
		prompt = appendAgyPlanTurnNote(prompt)
	}
	emit := func(chunk llmtypes.StreamChunk) {
		if opts.StreamChan != nil {
			select {
			case opts.StreamChan <- chunk:
			case <-ctx.Done():
			}
		}
	}
	recordAnswers := !llmtypes.CodingProviderIdleCompactFromOptions(opts)
	attended := boolMetadata(opts, MetadataKeyAttendedTurn)
	s.mu.Lock()
	prevAttended := s.turnAttended
	s.turnAttended = attended
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.turnAttended = prevAttended
		s.mu.Unlock()
	}()
	response, err := s.turn(ctx, prompt, rawPrompt, recordAnswers, planTurn, emit, turnImages{owner: owner, messages: messages})
	if err == nil && deliveredInstructions != nil {
		deliveredInstructions()
	}
	return response, err
}

func launch(ctx context.Context, agent Agent, opts *llmtypes.CallOptions, owner, workdir, mode, mcpJSON, resume, system string, review bool) (*session, error) {
	servers, err := parseMCPServers(owner, mcpJSON)
	if err != nil {
		return nil, err
	}
	full := mode == "full"
	var spec *LaunchSpec
	if agent.Launch != nil {
		if spec, err = agent.Launch(LaunchRequest{Opts: opts, Owner: owner, WorkDir: workdir, ToolsMode: mode, MCPConfig: mcpJSON, AutoReview: review}); err != nil {
			return nil, err
		}
	}
	rpc, env, err := startAgent(agent, opts, owner, workdir, full, servers, spec)
	if err != nil {
		return nil, err
	}
	rpc.process = llmtypes.NewAgentProcess(agent.providerID(), owner)
	// Same rule as the other coding agents: a mounted bridge (legacy unset
	// mode) or Full tools runs without per-tool prompts; mcp_only asks.
	// Under Auto-review the agent's own reviewer approves; nothing here allows on its behalf.
	auto := !review && (full || (mode == "" && len(servers) > 0))
	s := &session{agent: agent, rpc: rpc, env: env, workdir: workdir, autoApprove: auto, fullTools: full}
	if spec != nil {
		s.autoApprove = s.autoApprove || (spec.AutoApprove && !review)
		s.questionPrefix = spec.QuestionIDPrefix
		s.preApproved = spec.PreApproved
		s.outcome = spec.Outcome
		s.baseInstructions = spec.BaseInstructions
		s.generatedImageRoot = spec.GeneratedImageRoot
		s.additionalDirs = spec.AdditionalDirectories
		if spec.NoSessionMCP {
			servers = []mcpServer{}
		}
	}
	go s.pump()
	if err := s.handshake(ctx, resume, servers, system); err != nil {
		if line := rpc.stderrLine(); line != "" {
			err = fmt.Errorf("%w (last agent error: %s)", err, line)
		}
		s.closeNow()
		return nil, err
	}
	if review {
		if err := s.reviewMode(ctx); err != nil {
			s.closeNow()
			return nil, err
		}
	} else if spec != nil && strings.TrimSpace(spec.DefaultMode) != "" {
		if err := s.setDefaultMode(ctx, strings.TrimSpace(spec.DefaultMode)); err != nil {
			s.closeNow()
			return nil, err
		}
	}
	return s, nil
}

// foldMessages returns the chat's instructions and the pending human text.
func foldMessages(messages []llmtypes.MessageContent, opts *llmtypes.CallOptions) (string, string) {
	var msgSystems []string
	seen := map[string]bool{}
	for _, m := range messages {
		if m.Role == llmtypes.ChatMessageTypeSystem {
			if text := strings.TrimSpace(messageText(m)); text != "" && !seen[text] {
				seen[text] = true
				msgSystems = append(msgSystems, text)
			}
		}
	}
	// CodingProviderLaunchSystemPromptFromOptions is normally a copy of the
	// system message already in messages; avoid doubling the prompt (#4560).
	var systems []string
	if launchSystem := strings.TrimSpace(llmtypes.CodingProviderLaunchSystemPromptFromOptions(opts)); launchSystem != "" {
		joinedMsgs := strings.Join(msgSystems, "\n\n")
		if !seen[launchSystem] && launchSystem != joinedMsgs {
			systems = append(systems, launchSystem)
		}
	}
	systems = append(systems, msgSystems...)
	var pending []string
	for _, m := range llmtypes.PendingHumanMessages(messages) {
		pending = append(pending, messageText(m))
	}
	return strings.Join(systems, "\n\n"), strings.Join(pending, "\n\n")
}

func messageText(m llmtypes.MessageContent) string {
	var parts []string
	for _, part := range m.Parts {
		switch v := part.(type) {
		case llmtypes.TextContent:
			parts = append(parts, v.Text)
		case *llmtypes.TextContent:
			if v != nil {
				parts = append(parts, v.Text)
			}
		}
	}
	return strings.Join(parts, "")
}

// GetStatusLine returns the chat's latest context usage from its agent.
func (a *Adapter) GetStatusLine(_ context.Context, owner string) (*llmtypes.StatusLine, error) {
	return StatusLine(owner), nil
}

// StatusLine returns a copy of the chat's latest context usage, or nil.
func StatusLine(owner string) *llmtypes.StatusLine {
	sessions.Lock()
	s := sessions.m[owner]
	sessions.Unlock()
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == nil {
		return nil
	}
	result := *s.status
	result.Metadata = make(map[string]interface{}, len(s.status.Metadata))
	for k, v := range s.status.Metadata {
		result.Metadata[k] = v
	}
	return &result
}

func (s *session) currentSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}
