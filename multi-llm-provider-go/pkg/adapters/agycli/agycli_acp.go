package agycli

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/acpcli"
)

// The ACP lane runs a chat on `agy acp` through the generic ACP connector
// (package acpcli, agent "agy"): acpcli owns the protocol; this package owns
// only agy's process setup, the launch the JSON lane uses (private home with
// the chat's MCP catalogue, tool-mode hook, sandbox), and reads agy's own
// conversation store to classify a failed turn.

// AgyTransportEnv picks agy's transport for chats: acp (default), tmux.
const AgyTransportEnv = "AGY_CLI_TRANSPORT"

const agyACPAgent = "agy"

// AgyACPSelected reports whether chats run on `agy acp`.
func AgyACPSelected() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv(AgyTransportEnv)), "tmux")
}

func init() { acpcli.SetLaunch(agyACPAgent, agyACPLaunch) }

// CloseAgyACPSession ends a chat's `agy acp` process (session/close first, so
// its conversation store has no writer).
func CloseAgyACPSession(owner string) { acpcli.CloseAgentSession(owner, agyACPAgent) }

// AgyACPSessionActive reports whether a chat runs on `agy acp` now.
func AgyACPSessionActive(owner string) bool { return acpcli.AgentSessionActive(owner, agyACPAgent) }

// AgyACPTurnSteerable reports whether a chat's running `agy acp` turn takes messages now (agy 1.5.0+, #3920).
func AgyACPTurnSteerable(owner string) bool { return acpcli.TurnSteerable(owner, agyACPAgent) }

// AgyACPSessionTooOldToSteer reports whether a chat runs on an `agy acp` older than 1.5.0, which queues a message
// sent mid-turn instead of reading it into the running turn.
func AgyACPSessionTooOldToSteer(owner string) bool {
	return AgyACPSessionActive(owner) && !acpcli.SessionSteersWithPrompt(owner, agyACPAgent)
}

// SendAgyACPInput hands a message to a chat's running `agy acp` turn as another session/prompt, which agy reads
// into the running turn. The error wraps llmtypes.ErrCodingAgentInputNotSent when no running turn took it.
func SendAgyACPInput(ctx context.Context, owner, message string) error {
	return acpcli.SteerTurn(ctx, owner, agyACPAgent, message)
}

// CancelAgyACPTurn interrupts a chat's running `agy acp` turn via ACP session/cancel.
func CancelAgyACPTurn(owner string) error {
	return acpcli.CancelAgentTurn(owner, agyACPAgent)
}

// AgyACPSessionCanFork reports whether owner runs `agy acp` in a release that advertises session/fork (agy 1.5.23+).
func AgyACPSessionCanFork(owner string) bool { return acpcli.AgentSessionCanFork(owner, agyACPAgent) }

// ForkAgyACPSession branches owner's running `agy acp` conversation via ACP session/fork (#5593), returning the new
// independent native conversation ID. Returns acpcli.ErrForkUnsupported when no fork-capable session is running.
func ForkAgyACPSession(ctx context.Context, owner, expectedNativeID, workdir string) (string, error) {
	return acpcli.ForkAgentSession(ctx, owner, agyACPAgent, expectedNativeID, workdir)
}

func closeAllAgyACPSessions() { acpcli.CloseAgentSessions(agyACPAgent) }

// GetStatusLine returns only this owner's active native session context record.
func (a *AgyCLIAdapter) GetStatusLine(_ context.Context, owner string) (*llmtypes.StatusLine, error) {
	if !AgyACPSessionActive(owner) {
		return nil, nil
	}
	return acpcli.StatusLine(owner), nil
}

// generateContentACP runs one chat turn on the chat's `agy acp` session.
func (a *AgyCLIAdapter) generateContentACP(ctx context.Context, messages []llmtypes.MessageContent, opts *llmtypes.CallOptions) (*llmtypes.ContentResponse, error) {
	effort, err := agyExecEffort(opts)
	if err != nil {
		return nil, err
	}
	model := strings.TrimSpace(a.modelID)
	if strings.TrimSpace(opts.Model) != "" {
		model = strings.TrimSpace(opts.Model)
	}
	if model == "" {
		model = DefaultModelID
	}
	call := *opts
	call.ReasoningEffort = effort
	metadata := llmtypes.Metadata{}
	if opts.Metadata != nil {
		metadata = *opts.Metadata
	}
	metadata.Custom = make(map[string]interface{}, 16)
	if opts.Metadata != nil {
		for k, v := range opts.Metadata.Custom {
			metadata.Custom[k] = v
		}
	}
	for from, to := range map[string]string{
		MetadataKeyWorkingDir:           acpcli.MetadataKeyWorkingDir,
		MetadataKeyInteractiveSessionID: acpcli.MetadataKeyInteractiveSessionID,
		MetadataKeyResumeSessionID:      acpcli.MetadataKeyResumeSessionID,
		MetadataKeyMCPConfig:            acpcli.MetadataKeyMCPConfig,
		MetadataKeyNativeToolsMode:      acpcli.MetadataKeyNativeToolsMode,
		MetadataKeyAttendedTurn:         acpcli.MetadataKeyAttendedTurn,
	} {
		metadata.Custom[to] = agyStringMetadata(opts, from)
	}
	call.Metadata = &metadata
	home := agyTranscriptHome(opts)
	agyACPCompactionFloor(home, agyStringMetadata(opts, MetadataKeyResumeSessionID))
	if llmtypes.CodingProviderIdleCompactFromOptions(opts) {
		return agyACPCompact(ctx, model, home, messages, &call)
	}
	owner := agyStringMetadata(opts, MetadataKeyInteractiveSessionID)
	resumeSession := agyStringMetadata(opts, MetadataKeyResumeSessionID)
	messages, goal, err := agyGoalTurn(ctx, owner, resumeSession, messages, opts)
	if err != nil {
		return nil, err
	}
	resp, err := acpcli.Generate(ctx, agyACPAgent, model, messages, &call)
	if goal != nil {
		goal.finish(ctx, resp, err)
	}
	nativeSession := resumeSession
	if handle, ok := llmtypes.ExtractCodingProviderSessionHandleFromResponse(resp); ok && handle.NativeSessionID != "" {
		nativeSession = handle.NativeSessionID
	}
	if nativeSession != "" {
		compacted := false
		for _, compaction := range agyACPTurnCompactions(home, nativeSession) {
			if compaction.Outcome == llmtypes.ContextCompactionOutcomeSuccess {
				compacted = true
			}
			if err == nil && opts.StreamChan != nil {
				opts.StreamChan <- llmtypes.ContextCompactionChunk(compaction)
			}
		}
		if compacted {
			acpcli.MarkAgentSessionCompacted(owner, agyACPAgent)
		}
	}
	return resp, err
}

// agyACPLaunch is agy's process setup for one chat: its own private home
// (MCP catalogue, settings, tool-mode hook), the sandbox, and the same
// permission rule as the JSON lane.
func agyACPLaunch(req acpcli.LaunchRequest) (*acpcli.LaunchSpec, error) {
	opts := req.Opts
	args := []string{"acp", "--disable-telemetry"}
	var servers []agyMCPServer
	if strings.TrimSpace(req.MCPConfig) != "" {
		var err error
		if servers, err = agyParseMCPServers(req.MCPConfig); err != nil {
			return nil, err
		}
	}
	// A mounted bridge or Full CLI runs without per-tool prompts; the
	// tool-mode hook still decides what may run.
	// Under Auto-review agy's own Auto mode approves instead, so it keeps its permission checks.
	// On agy >= 1.5.30 in Full CLI mode, agy acp honors settings.json permissions rules, so we
	// omit --dangerously-skip-permissions, run in accept-edits mode with granted write folders in
	// additionalDirectories, and pre-allow ordinary reads/commands. Ordinary work runs silently
	// while sensitive paths (.env, .git, ~/.gemini) reach the approval card on attended turns
	// (matching Claude #6873), and unattended turns auto-allow inside acpcli with zero restarts.
	preapproved, permReason := agyUseACPPreapprovedPermissions(req)
	skipPerms := !req.AutoReview && !preapproved && (strings.TrimSpace(req.MCPConfig) != "" || agyFullNativeToolsMode(req.ToolsMode))
	if skipPerms {
		args = append(args, "--dangerously-skip-permissions")
	}
	var extraAllows []string
	var defaultMode string
	var addDirs []string
	if preapproved {
		extraAllows = agyFullModePreapprovedRules
		defaultMode = agyACPPreapprovedMode
		addDirs = agyAdditionalWriteDirs(opts, req.WorkDir)
	}
	log.Printf("[AGY_PERMISSIONS] event=launch_mode preapproved=%t auto_review=%t full=%t skip_permissions=%t default_mode=%s add_dirs=%d reason=%s", preapproved, req.AutoReview, agyFullNativeToolsMode(req.ToolsMode), skipPerms, defaultMode, len(addDirs), permReason)
	privateHome, releaseHome, err := agyIsolatedHomeForCallWithAllows(servers, req.WorkDir, opts, extraAllows)
	if err != nil {
		return nil, err
	}
	releaseHook, err := agyHoldToolModeHookForCall(req.WorkDir, privateHome, req.ToolsMode, opts, agyBridgeHostPorts(req.MCPConfig)...)
	if err != nil {
		releaseHome()
		return nil, err
	}
	env := make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "HOME=") {
			env = append(env, entry)
		}
	}
	env = agyPinHome(agyAccountEnv(llmtypes.MergeCodingAgentSecretEnvironment(append(env, "HOME="+privateHome, "NO_OPEN_BROWSER=1"), opts), opts), privateHome)
	agyLogLaunch(env)
	transcriptHome := agyTranscriptHome(opts)
	return &acpcli.LaunchSpec{
		Args: args,
		Env:  env,
		Confine: func(cmd *exec.Cmd) (func(), error) {
			return agyLandlockCmd(opts, cmd, req.WorkDir, privateHome)
		},
		Release: func() { releaseHook(); releaseHome() },
		CrashSummary: func() string {
			return agyCrashSummary(privateHome)
		},
		AutoApprove: true, // agy's tool-mode hook decides what may run, as on its other lanes
		// agy asks the person its own questions as permission requests with these ids (T3 Code reads them the same way).
		QuestionIDPrefix: "interaction_",
		NoSessionMCP:     true, // the MCP catalogue is in agy's private home
		Outcome:          agyACPOutcome{home: transcriptHome},
		BaseInstructions: func(sessionID string) (string, bool) {
			return agyACPLoadedSystemPrompt(transcriptHome, sessionID)
		},
		PreApproved:           agyOwnMCPToolRequest,
		GeneratedImageRoot:    filepath.Join(privateHome, ".gemini", "antigravity-cli", "brain"),
		DefaultMode:           defaultMode,
		AdditionalDirectories: addDirs,
	}, nil
}

// agyOwnMCPToolRequest: a permission request for a tool of an MCP server AgentWorks mounted in this chat's private
// agy home (named agentworks-<name>-<pid>-<hex>, agycli_isolated_home.go). Those tools are already authorised for
// the chat, so under Auto-review they run without asking, as in Claude Code (T3 Code does the same for its own
// server). Only agy's call_mcp_tool proxy ("MCP Tool <tool>") carries a server and tool in rawInput; in every
// other call rawInput is the tool's own arguments, so a ServerName there proves nothing (T3 Code #41978). A direct
// call is recognised by agy's own title, "Run mcp_<server>_<tool>".
func agyOwnMCPToolRequest(title string, rawInput json.RawMessage) bool {
	title = strings.TrimSpace(title)
	var input struct {
		ServerName  *string `json:"ServerName"`
		ToolName    *string `json:"ToolName"`
		CommandLine *string `json:"CommandLine"`
	}
	_ = json.Unmarshal(rawInput, &input)
	if m := agyProxiedMCPTitle.FindStringSubmatch(title); m != nil {
		return input.ServerName != nil && strings.HasPrefix(*input.ServerName, "agentworks-") &&
			input.ToolName != nil && *input.ToolName == m[1]
	}
	if input.CommandLine != nil {
		return false
	}
	return agyOwnMCPTitle.MatchString(title)
}

var (
	agyOwnMCPTitle     = regexp.MustCompile(`^Run mcp_agentworks-[a-z0-9-]+_[A-Za-z0-9_]+\??$`)
	agyProxiedMCPTitle = regexp.MustCompile(`^MCP Tool ([A-Za-z0-9_]+)\??$`)
)

// agyLogLaunch records what an agy launch gets, names only: its HOME, whether a Gemini key is in its environment, and
// the mode of the settings that select key mode (a slot's agy kept asking for a Google login, PLAT-872-86).
func agyLogLaunch(env []string) {
	key, home := false, ""
	for _, entry := range env {
		if strings.HasPrefix(entry, "HOME=") {
			home = strings.TrimPrefix(entry, "HOME=")
		}
		if strings.HasPrefix(entry, "GEMINI_API_KEY=") && len(entry) > len("GEMINI_API_KEY=") {
			key = true
		}
	}
	settings := "missing"
	if info, err := os.Stat(agySettingsPath(home)); err == nil {
		settings = info.Mode().String()
	}
	log.Printf("[AGY_LAUNCH] home=%s gemini_key=%t settings=%s", home, key, settings)
}

// agyPinHome makes HOME the run's own agy home again after the account merge: a confined CLI's sandbox home replaces
// HOME there, so agy ran in the plain sandbox home without its per-run settings (modelProvider gemini, MCP catalogue,
// hooks) and asked for a Google login ("Authentication required", PLAT-872-86).
func agyPinHome(env []string, home string) []string {
	if home == "" {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, "HOME=") {
			out = append(out, entry)
		}
	}
	return append(out, "HOME="+home)
}

// agyACPCompact runs only agy's own compaction on the chat's conversation
// (idle compaction, compact early, Compact now): agy's /compact command, sent
// without streaming anything into the chat. agy's conversation store decides
// whether it compacted.
func agyACPCompact(ctx context.Context, model, home string, messages []llmtypes.MessageContent, call *llmtypes.CallOptions) (*llmtypes.ContentResponse, error) {
	prompt := append(append([]llmtypes.MessageContent{}, messages...), llmtypes.MessageContent{Role: llmtypes.ChatMessageTypeHuman, Parts: []llmtypes.ContentPart{llmtypes.TextContent{Text: "/compact"}}})
	call.StreamChan = nil
	resp, err := acpcli.Generate(ctx, agyACPAgent, model, prompt, call)
	owner := agyStringMetadata(call, acpcli.MetadataKeyInteractiveSessionID)
	session := agyStringMetadata(call, acpcli.MetadataKeyResumeSessionID)
	if handle, ok := llmtypes.ExtractCodingProviderSessionHandleFromResponse(resp); ok && handle.NativeSessionID != "" {
		session = handle.NativeSessionID
	}
	result := llmtypes.IdleCompactResult{Reason: llmtypes.IdleCompactReasonNothing}
	for _, compaction := range agyACPTurnCompactions(home, session) {
		if compaction.Outcome == llmtypes.ContextCompactionOutcomeSuccess {
			result = llmtypes.IdleCompactResult{Compacted: true, Reason: llmtypes.IdleCompactReasonCompacted}
		} else if !result.Compacted {
			result.Reason = llmtypes.IdleCompactReasonFailed
		}
	}
	if result.Compacted {
		acpcli.MarkAgentSessionCompacted(owner, agyACPAgent)
	}
	if err != nil && !result.Compacted {
		log.Printf("[AGY_ACP] action=compact_failed err=%v", err)
		result.Reason = llmtypes.IdleCompactReasonFailed
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0] == nil {
		resp = llmtypes.IdleCompactSkipResponse("agy-cli", result.Reason)
	}
	if resp.Choices[0].GenerationInfo == nil {
		resp.Choices[0].GenerationInfo = &llmtypes.GenerationInfo{}
	}
	resp.Choices[0].Content = ""
	llmtypes.AttachIdleCompactResult(resp.Choices[0].GenerationInfo, result)
	return resp, nil
}
