package step_based_workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/projectfunctions"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/redaction"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents"
	transcriptevents "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/runlog"
	"github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
	mcpagent "github.com/manishiitg/mcpagent/agent"
	"github.com/manishiitg/mcpagent/events"
	"github.com/manishiitg/mcpagent/mcpclient"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

type pythonAgentSelectionKey struct{}
type pythonAgentSelection struct {
	Servers []string
	Scripts []mcpagent.ToolDefinition
	Browser bool
	Runtime pythonScriptRuntime // Executed source and dependencies, bound by the server.
}

// The helper omits implicit browser tools; the ordinary factory keeps its own
// baseline independently of this private selection.
func (s *pythonAgentSelection) filterTools(tools []llmtypes.Tool, executors map[string]interface{}) ([]llmtypes.Tool, map[string]interface{}) {
	filtered := make([]llmtypes.Tool, 0, len(tools))
	selected := make(map[string]interface{}, len(executors))
	for _, tool := range tools {
		if tool.Function == nil || tool.Function.Name == "agent_browser" && !s.Browser {
			continue
		}
		filtered = append(filtered, tool)
		if execute, ok := executors[tool.Function.Name]; ok {
			selected[tool.Function.Name] = execute
		}
	}
	return filtered, selected
}

// This hook is private to a Python helper invocation. Ordinary step assembly,
// including its owned Place connections, keeps its existing behaviour.
func (s *pythonAgentSelection) apply(config *agents.OrchestratorAgentConfig) {
	config.ServerNames = normalizeServerNames(append([]string{}, s.Servers...))
	// Keep the normal factory's per-tool restrictions. Selecting a connection
	// must not turn a read-only tool selection into server:*.
	previousTools := config.SelectedTools
	config.SelectedTools = nil
	normalizer := mcpagent.NewToolFilter(nil, nil, nil, nil, nil)
	for _, selected := range previousTools {
		server, _, qualified := strings.Cut(selected, ":")
		if !qualified {
			continue
		}
		for _, requested := range s.Servers {
			if normalizer.NormalizeServerName(server) == normalizer.NormalizeServerName(requested) {
				config.SelectedTools = append(config.SelectedTools, selected)
				break
			}
		}
	}
	filtered := mcpclient.RuntimeOverrides{}
	for name, override := range config.RuntimeOverrides {
		if slices.Contains(s.Servers, name) {
			filtered[name] = override
		}
	}
	config.RuntimeOverrides = filtered
	config.DirectTools = append(config.DirectTools, s.Scripts...)
}

type pythonAgentArguments struct {
	Name           string   `json:"name"`
	Messages       []string `json:"messages"`
	Model          string   `json:"model"`
	Tier           string   `json:"tier"`
	Reasoning      string   `json:"reasoning"`
	Scripts        []string `json:"scripts"`
	MCP            []string `json:"mcp"`
	Skills         []string `json:"skills"`
	Tools          []string `json:"tools"`
	Apps           []string `json:"apps"`
	Browser        bool     `json:"browser"`
	TimeoutSeconds *float64 `json:"timeout_seconds"`
	ConversationID string   `json:"conversation_id"`
}

type pythonAgentConversation struct {
	NativeExpired bool `json:"native_expired,omitempty"`
	WorkflowContinuationState
	ParentStepID string               `json:"parent_step_id"`
	Name         string               `json:"name"`
	FirstMessage string               `json:"first_message"`
	Settings     pythonAgentArguments `json:"settings"`
	Config       AgentConfigs         `json:"config"`
	Session      agentSequenceSession `json:"session"`
}

func (hcpo *StepBasedWorkflowOrchestrator) pythonAgentConversationPath(id string) (string, error) {
	if !strings.HasPrefix(id, "python-agent-") {
		return "", fmt.Errorf("Use a conversation_id returned by agent() in this run.")
	}
	if _, err := uuid.Parse(strings.TrimPrefix(id, "python-agent-")); err != nil {
		return "", fmt.Errorf("Use a conversation_id returned by agent() in this run.")
	}
	return filepath.ToSlash(filepath.Join(hcpo.GetWorkspacePath(), "runs", hcpo.selectedRunFolder, "helpers", "conversations", id+".json")), nil
}

// Agent transcripts are service-written evidence, separate from the run's
// writable output folder. Reuse helper-state modes for the existing slot group.
func (hcpo *StepBasedWorkflowOrchestrator) protectPythonAgentArtifacts(id string) error {
	if _, err := hcpo.pythonAgentConversationPath(id); err != nil {
		return err
	}
	root, relative, err := workflowfiles.OpenWorkflowDirectory(GetPromptDocsRoot(), hcpo.GetWorkspacePath(), filepath.ToSlash(filepath.Join("runs", hcpo.selectedRunFolder, "execution")))
	if err != nil {
		return err
	}
	defer root.Close()
	execution, err := workflowfiles.OpenDirectory(root, relative, true)
	if err != nil {
		return err
	}
	defer execution.Close()
	info, err := execution.Stat(".")
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSetgid != 0 {
		// This parent also holds ordinary outputs: preserve its write bits.
		if err := execution.Chmod(".", info.Mode()|0050); err != nil {
			return err
		}
	}
	artifacts, err := workflowfiles.OpenDirectory(execution, id, true)
	if err != nil {
		return err
	}
	defer artifacts.Close()
	return workflowfiles.ProtectServerTree(artifacts)
}

func (hcpo *StepBasedWorkflowOrchestrator) preparePythonAgent(ctx context.Context, parent PlanStepInterface, args pythonAgentArguments) (*pythonAgentConversation, *pythonAgentSelection, error) {
	if strings.TrimSpace(args.Name) == "" || len(args.Messages) == 0 {
		return nil, nil, fmt.Errorf("An agent needs a name and at least one message.")
	}
	for _, message := range args.Messages {
		if strings.TrimSpace(message) == "" {
			return nil, nil, fmt.Errorf("Agent messages must not be empty.")
		}
	}
	if args.Reasoning != "" && !slices.Contains([]string{"low", "medium", "high"}, args.Reasoning) {
		return nil, nil, fmt.Errorf("Choose reasoning=low, medium or high, or omit it to keep the model's default.")
	}
	if args.Model != "" && args.Tier != "" {
		return nil, nil, fmt.Errorf("Choose model or tier, not both.")
	}
	if args.TimeoutSeconds != nil && (*args.TimeoutSeconds <= 0 || *args.TimeoutSeconds >= float64((1<<63-1)/time.Second)) {
		return nil, nil, fmt.Errorf("timeout_seconds must be a positive representable duration; the parent deadline still applies.")
	}
	var saved pythonAgentConversation
	if args.ConversationID != "" {
		path, err := hcpo.pythonAgentConversationPath(args.ConversationID)
		if err != nil {
			return nil, nil, err
		}
		raw, err := hcpo.ReadWorkspaceFile(ctx, path)
		if err != nil {
			return nil, nil, fmt.Errorf("This conversation is unavailable in this run; start a fresh agent.")
		}
		if err = json.Unmarshal([]byte(raw), &saved); err != nil {
			return nil, nil, fmt.Errorf("This conversation's saved state cannot be read; inspect its run.")
		}
		if saved.WorkspacePath != hcpo.GetWorkspacePath() || saved.RunFolder != hcpo.selectedRunFolder || saved.ParentStepID != parent.GetID() || saved.StepID != args.ConversationID {
			return nil, nil, fmt.Errorf("This conversation does not belong to this script and run.")
		}
		if args.Reasoning != "" && args.Reasoning != saved.Settings.Reasoning || args.Model != "" && args.Model != saved.Settings.Model || args.Tier != "" && args.Tier != saved.Settings.Tier || len(args.MCP) > 0 && !reflect.DeepEqual(args.MCP, saved.Settings.MCP) || len(args.Skills) > 0 && !reflect.DeepEqual(args.Skills, saved.Settings.Skills) || len(args.Scripts) > 0 && !reflect.DeepEqual(args.Scripts, saved.Settings.Scripts) || len(args.Tools) > 0 && !reflect.DeepEqual(args.Tools, saved.Settings.Tools) || len(args.Apps) > 0 && !reflect.DeepEqual(args.Apps, saved.Settings.Apps) || args.Browser && !saved.Settings.Browser {
			return nil, nil, fmt.Errorf("A continued conversation keeps its original model, tier, reasoning and resource selections. Start a fresh agent to change them.")
		}
	} else {
		saved = pythonAgentConversation{WorkflowContinuationState: WorkflowContinuationState{SchemaVersion: 1, WorkspacePath: hcpo.GetWorkspacePath(), RunFolder: hcpo.selectedRunFolder, StepID: "python-agent-" + uuid.NewString(), OwnerKind: "python_agent"}, ParentStepID: parent.GetID(), Name: args.Name, FirstMessage: args.Messages[0], Settings: args}
		if parentConfig := getAgentConfigs(parent); parentConfig != nil {
			raw, _ := json.Marshal(parentConfig)
			if err := json.Unmarshal(raw, &saved.Config); err != nil {
				return nil, nil, err
			}
		}
		saved.Settings.Messages = nil
		saved.Settings.ConversationID = ""
		saved.Settings.TimeoutSeconds = nil
		saved.Config.SelectedServers = normalizeServerNames(args.MCP)
		saved.Config.EnabledSkills = append([]string{}, args.Skills...)
		if args.Model != "" {
			provider, model, valid := strings.Cut(args.Model, "/")
			if !valid || provider == "" || model == "" {
				return nil, nil, fmt.Errorf("model must name a configured provider/model; alternatively choose a tier.")
			}
			provider = strings.ToLower(strings.TrimSpace(provider))
			connection := ""
			if selected := saved.Config.ExecutionLLM; selected != nil && strings.EqualFold(selected.Provider, provider) {
				connection = selected.ConnectionID
			}
			saved.Config.ExecutionLLM = &AgentLLMConfig{Provider: provider, ModelID: model, ConnectionID: connection}
			saved.Config.ExecutionTier = ""
		} else if args.Tier != "" {
			if NormalizeTierOverride(args.Tier) == "" || hcpo.tierResolver == nil {
				return nil, nil, fmt.Errorf("Choose an available high, medium or low tier configured for this workflow.")
			}
			saved.Config.ExecutionLLM = nil
			saved.Config.ExecutionTier = NormalizeTierOverride(args.Tier)
		}
		// Resolve once using the normal account/tier path, then retain that model
		// snapshot instead of silently switching an existing native conversation.
		resolved := hcpo.selectExecutionLLM(ctx, &saved.Config, saved.StepID)
		if resolved == nil {
			return nil, nil, fmt.Errorf("No agent model is configured for this automation; choose its model in the project chat.")
		}
		saved.Config.ExecutionLLM = &AgentLLMConfig{Provider: resolved.Primary.Provider, ModelID: resolved.Primary.ModelID, ConnectionID: resolved.Primary.ConnectionID, Options: resolved.Primary.Options}
		if args.Reasoning != "" {
			model := saved.Config.ExecutionLLM
			metadata, err := orchestrator.CodingAgentModelMetadata(model.Provider, model.ModelID)
			if err != nil || metadata == nil || !metadata.SupportsReasoningEffort || !slices.Contains(metadata.ReasoningEffortLevels, args.Reasoning) {
				return nil, nil, fmt.Errorf("Model %s/%s does not offer reasoning=%s. Omit reasoning or choose a model that supports that level.", model.Provider, model.ModelID, args.Reasoning)
			}
			model.Options = maps.Clone(model.Options)
			if model.Options == nil {
				model.Options = map[string]interface{}{}
			}
			model.Options["reasoning_effort"] = args.Reasoning
		}

	}
	// Owner decision (2026-12-09): every Python workflow agent may write the
	// workflow's knowledgebase/notes/, like reports/; there is no per-agent
	// knowledge choice. A legacy "knowledge" argument is ignored.
	saved.Config.KnowledgebaseAccess = KBAccessReadWrite

	selection := &pythonAgentSelection{Servers: append([]string{}, saved.Settings.MCP...), Browser: saved.Settings.Browser}
	selection.Runtime, _ = ctx.Value(pythonScriptRuntimeKey{}).(pythonScriptRuntime)
	saved.Config.EnabledCustomTools = []string{"workspace_advanced:*"}
	appTools, err := pythonAppSelections(saved.Settings.Apps)
	if err != nil {
		return nil, nil, err
	}
	requestedTools := append(append([]string{}, saved.Settings.Tools...), appTools...)
	for _, requested := range requestedTools {
		// Files, terminal and browser use the coding agent's native tools.
		// Old step lists may carry this category; it adds no optional app.
		if strings.HasPrefix(requested, "workspace_advanced:") {
			continue
		}
		if err := orchestrator.ValidateCustomToolSelection(requested); err != nil {
			return nil, nil, err
		}
		pool, executors := hcpo.filterOrdinaryStepTools(hcpo.WorkspaceTools, hcpo.WorkspaceToolExecutors)
		functionSelection := strings.HasPrefix(requested, projectfunctions.ExecutionTools().Category+":")
		if functionSelection {
			var err error
			pool, executors, err = hcpo.pythonFunctionTools(ctx, saved.StepID)
			if err != nil {
				return nil, nil, err
			}
		}
		matched, enabled := orchestrator.FilterCustomToolsByCategory(pool, executors, []string{requested})
		if len(matched) == 0 {
			return nil, nil, fmt.Errorf("Tool %q is unavailable to this automation; select an available tool in its project.", requested)
		}
		for _, tool := range matched {
			name := tool.Function.Name
			if name == "agent_browser" && !saved.Settings.Browser {
				return nil, nil, fmt.Errorf("Use browser=True to enable this automation's browser.")
			}
			if enabled[name] == nil {
				return nil, nil, fmt.Errorf("Tool %q is unavailable to this automation.", requested)
			}
			if functionSelection {
				execute, ok := enabled[name].(func(context.Context, map[string]interface{}) (string, error))
				if !ok {
					return nil, nil, fmt.Errorf("Tool %q has no execution binding.", requested)
				}
				raw, err := json.Marshal(tool.Function.Parameters)
				if err != nil {
					return nil, nil, err
				}
				var schema map[string]interface{}
				if err := json.Unmarshal(raw, &schema); err != nil {
					return nil, nil, err
				}
				selection.Scripts = append(selection.Scripts, mcpagent.ToolDefinition{Name: name, Description: tool.Function.Description, InputSchema: schema, DisplayGroup: projectfunctions.ExecutionTools().Category, Execute: execute})
			} else {
				saved.Config.EnabledCustomTools = append(saved.Config.EnabledCustomTools, requested)
			}
		}
	}
	for toolName, requested := range map[string]bool{"agent_browser": saved.Settings.Browser} {
		if !requested {
			continue
		}
		found := false
		for _, tool := range hcpo.WorkspaceTools {
			if tool.Function != nil && tool.Function.Name == toolName && hcpo.WorkspaceToolExecutors[toolName] != nil {
				found = true
				break
			}
		}
		if !found {
			if toolName == "agent_browser" {
				return nil, nil, fmt.Errorf("This automation's browser is not available. In its project chat, ask to choose and connect its browser, then retry.")
			}
			return nil, nil, fmt.Errorf("The requested %s tool is unavailable to this automation; connect it in the project or turn off that selection.", toolName)
		}
	}
	available := append([]string{}, hcpo.GetSelectedServers()...)
	if PlaceMCPServers != nil {
		names, _ := PlaceMCPServers(ctx, hcpo.GetWorkspacePath())
		available = append(available, names...)
	}
	for _, name := range selection.Servers {
		if name == mcpclient.NoServers || !slices.Contains(available, name) {
			return nil, nil, fmt.Errorf("MCP connection %q is unavailable to this automation. Choose one of its existing connections.", name)
		}
	}
	for _, name := range saved.Config.EnabledSkills {
		if _, err := skills.ValidateSkillName(name); err != nil {
			return nil, nil, fmt.Errorf("Skill %q is unavailable; choose an installed skill.", name)
		}
		if len(skills.LoadAttachableIn(getWorkspaceAPIURL(), hcpo.GetWorkspacePath(), []string{name})) != 1 {
			return nil, nil, fmt.Errorf("Skill %q is unavailable to this automation; install it or remove the selection.", name)
		}
	}
	for _, id := range saved.Settings.Scripts {
		child, _, err := hcpo.preparePythonScriptCall(ctx, parent, map[string]interface{}{"id": id, "inputs": map[string]interface{}{}})
		if err != nil {
			return nil, nil, err
		}
		props := map[string]interface{}{}
		required := []string{}
		for _, input := range child.Definition.Inputs {
			schema := map[string]interface{}{}
			for k, v := range input.Schema {
				schema[k] = v
			}
			kind := input.Type
			if kind == "" {
				kind = "string"
			}
			schema["type"] = kind
			schema["description"] = input.Description
			props[input.Name] = schema
			if input.Required && input.Value == "" {
				required = append(required, input.Name)
			}
		}
		toolName := "script_" + strings.ReplaceAll(child.Definition.ID, "-", "_")
		selection.Scripts = append(selection.Scripts, mcpagent.ToolDefinition{Name: toolName, Description: child.Definition.Name + ": " + child.Definition.Description, InputSchema: map[string]interface{}{"type": "object", "properties": props, "required": required, "additionalProperties": false}, Execute: func(callCtx context.Context, inputs map[string]interface{}) (string, error) {
			// Re-resolve the same owning-Crew resource for every tool invocation.
			arguments := map[string]interface{}{"id": child.Definition.ID, "inputs": inputs}
			current, stack, err := hcpo.preparePythonScriptCall(callCtx, parent, arguments)
			if err != nil {
				data, _ := json.Marshal(pythonHelperReply{Error: err.Error()})
				return string(data), nil
			}
			reply := hcpo.runPythonSavedScript(context.WithValue(callCtx, pythonScriptStackKey{}, stack), parent, current, arguments, "python-"+uuid.NewString())
			data, err := json.Marshal(reply)
			return string(data), err
		}})
	}
	return &saved, selection, nil
}

var pythonBrowserSecretNamePattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// sanitizePythonHelperArguments strips ephemeral secret values from helper
// request payloads before writing helper logs, resume records, or evidence.
func sanitizePythonHelperArguments(action string, arguments map[string]interface{}) map[string]interface{} {
	if action != "agent" || arguments == nil {
		return arguments
	}
	raw, exists := arguments["browser_secrets"]
	if !exists || raw == nil {
		return arguments
	}
	sanitized := maps.Clone(arguments)
	switch secretsMap := raw.(type) {
	case map[string]interface{}:
		redacted := make(map[string]string, len(secretsMap))
		for key := range secretsMap {
			redacted[key] = "[REDACTED]"
		}
		sanitized["browser_secrets"] = redacted
	case map[string]string:
		redacted := make(map[string]string, len(secretsMap))
		for key := range secretsMap {
			redacted[key] = "[REDACTED]"
		}
		sanitized["browser_secrets"] = redacted
	default:
		sanitized["browser_secrets"] = "[REDACTED]"
	}
	return sanitized
}

func parsePythonAgentBrowserSecrets(arguments map[string]interface{}) (map[string]string, error) {
	raw, exists := arguments["browser_secrets"]
	if !exists || raw == nil {
		return nil, nil
	}
	var entries map[string]interface{}
	switch typed := raw.(type) {
	case map[string]interface{}:
		entries = typed
	case map[string]string:
		entries = make(map[string]interface{}, len(typed))
		for k, v := range typed {
			entries[k] = v
		}
	default:
		return nil, fmt.Errorf("browser_secrets must be an object mapping key names to non-empty strings.")
	}
	if len(entries) == 0 {
		return nil, nil
	}
	secrets := make(map[string]string, len(entries))
	for rawKey, rawVal := range entries {
		name := strings.TrimSpace(rawKey)
		name = strings.TrimPrefix(name, "SECRET_")
		if name == "" || !pythonBrowserSecretNamePattern.MatchString(name) || strings.HasPrefix(name, "AGENTWORKS_BROWSER_INPUT_") {
			return nil, fmt.Errorf("Invalid browser_secrets key %q: use letters, digits, and underscores (for example SITE_PASSWORD).", rawKey)
		}
		value, ok := rawVal.(string)
		if !ok || value == "" {
			return nil, fmt.Errorf("browser_secrets value for %q must be a non-empty string.", name)
		}
		envKey := "SECRET_" + name
		if prev, dup := secrets[envKey]; dup && prev != value {
			return nil, fmt.Errorf("Duplicate browser_secrets key %q.", name)
		}
		secrets[envKey] = value
	}
	return secrets, nil
}

func pythonBrowserSecretRedactValues(secrets map[string]string) []string {
	if len(secrets) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(secrets)*2)
	for _, value := range secrets {
		if len(value) < 3 {
			continue
		}
		set[value] = struct{}{}
		if encoded, err := json.Marshal(value); err == nil && len(encoded) >= 2 {
			escaped := string(encoded[1 : len(encoded)-1])
			if len(escaped) >= 3 {
				set[escaped] = struct{}{}
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func redactPythonAgentText(text string, values []string) string {
	out := redaction.Text(text)
	for _, value := range values {
		if len(value) < 3 {
			continue
		}
		out = strings.ReplaceAll(out, value, "[REDACTED]")
	}
	return out
}

// Plain log scope is provider_transcript, not byte-complete OS stdout. Keep
// the existing normalized transcript/redaction contract and record every delta
// actually emitted by the provider alongside it, with original timestamps.
type pythonAgentLogObserver struct {
	log          *runlog.Log
	redactValues []string
}

func (o *pythonAgentLogObserver) Name() string { return "python-provider-transcript" }
func (o *pythonAgentLogObserver) HandleEvent(_ context.Context, event *events.AgentEvent) error {
	if event == nil {
		return nil
	}
	if chunk, ok := event.Data.(*events.StreamingChunkEvent); ok {
		data, _ := json.Marshal(map[string]interface{}{"source": chunk.Source, "delta": chunk.IsDelta, "text": redactPythonAgentText(chunk.Content, o.redactValues), "turn_id": event.TurnID, "index": chunk.ChunkIndex})
		o.log.WriteAt("provider_chunk", append(data, '\n'), event.Timestamp)
	} else if thinking, ok := event.Data.(*events.ConversationThinkingEvent); ok {
		text := redactPythonAgentText(thinking.Thinking, o.redactValues)
		if text != "" && (thinking.IsDelta || strings.TrimSpace(text) != "") {
			ts := event.Timestamp
			if ts.IsZero() {
				ts = thinking.Timestamp
			}
			data, _ := json.Marshal(map[string]interface{}{"timestamp": ts.UTC(), "text": text, "delta": thinking.IsDelta, "turn_id": event.TurnID})
			o.log.WriteAt("thinking", append(data, '\n'), ts)
		}
	} else if normalized, ok := transcriptevents.NormalizeBackgroundTranscriptEvent(event); ok {
		transcript := transcriptevents.BackgroundAgentTranscript{Events: []transcriptevents.BackgroundAgentTranscriptEvent{normalized}}
		transcript.RedactSensitiveText()
		data, _ := json.Marshal(transcript.Events[0])
		if len(o.redactValues) > 0 {
			data = []byte(redactPythonAgentText(string(data), o.redactValues))
		}
		o.log.WriteAt(normalized.Type, append(data, '\n'), event.Timestamp)
	}
	return nil
}

func (hcpo *StepBasedWorkflowOrchestrator) runPythonAgent(ctx context.Context, parent PlanStepInterface, arguments map[string]interface{}, attempt string) (reply pythonHelperReply) {
	raw, err := json.Marshal(arguments)
	if err != nil {
		return pythonHelperReply{Error: err.Error()}
	}
	var args pythonAgentArguments
	if err = json.Unmarshal(raw, &args); err != nil {
		return pythonHelperReply{Error: "Invalid agent arguments: " + err.Error()}
	}
	expect, err := parsePythonAgentExpect(arguments)
	if err != nil {
		return pythonHelperReply{Error: err.Error()}
	}
	browserSecrets, err := parsePythonAgentBrowserSecrets(arguments)
	if err != nil {
		return pythonHelperReply{Error: err.Error()}
	}
	saved, selection, err := hcpo.preparePythonAgent(ctx, parent, args)
	if err != nil {
		return pythonHelperReply{Error: err.Error()}
	}
	resolvedProvider, resolvedModel := "", ""
	if saved.Config.ExecutionLLM != nil {
		resolvedProvider = saved.Config.ExecutionLLM.Provider
		resolvedModel = saved.Config.ExecutionLLM.ModelID
		hcpo.updatePythonAgentEvidenceModel(ctx, attempt, resolvedProvider, resolvedModel)
	}
	if legacy := retiredKnowledgeArgument(arguments); legacy != "" {
		hcpo.GetLogger().Info(fmt.Sprintf("[PYTHON_AGENT] event=knowledge_option_ignored run=%s step=%s value=%s kb_access=%s reason=option_retired", hcpo.selectedRunFolder, saved.StepID, legacy, resolveKnowledgebaseAccess(&saved.Config, hcpo.UseKnowledgebase())))
	}
	if len(browserSecrets) > 0 && !saved.Settings.Browser {
		return pythonHelperReply{Error: "Use browser=True when passing browser_secrets."}
	}
	secretRedactValues := pythonBrowserSecretRedactValues(browserSecrets)
	defer func() {
		if err := hcpo.protectPythonAgentArtifacts(saved.StepID); err != nil {
			reply.OK = false
			reply.Error = "The agent's run files could not be made readable: " + redaction.Text(err.Error())
		}
	}()
	if args.TimeoutSeconds != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*args.TimeoutSeconds*float64(time.Second)))
		defer cancel()
	}
	log, err := hcpo.openPythonHelperLog(attempt + "-provider")
	if err != nil {
		return pythonHelperReply{Error: "Cannot prepare agent transcript.", LogError: err.Error()}
	}
	reply = pythonHelperReply{ConversationID: saved.StepID, LogFile: log.Path(), LogKind: "provider_transcript", Provider: resolvedProvider, Model: resolvedModel}
	log.Note("provider_transcript: normalized messages/tool records and streamed chunks emitted by the provider, with existing redaction; not uncaptured OS stdout")
	defer func() { log.Close(); reply.LogComplete, reply.LogError = log.Error() == "", log.Error() }()
	if saved.NativeExpired {
		note := "conversation expired: this call restarts fresh"
		if err := hcpo.upsertRunMetadata(ctx, hcpo.selectedRunFolder, func(meta map[string]interface{}) {
			warnings, _ := meta["warnings"].([]interface{})
			meta["warnings"] = append(warnings, boundedRunEvidenceText(saved.Name+": "+note))
		}); err != nil {
			return pythonHelperReply{Error: "Cannot record the expired conversation restart: " + err.Error()}
		}
		log.Note(note)
		saved.AgentSessionHandle = nil
		saved.Session = agentSequenceSession{}
		saved.FirstMessage = args.Messages[0]
		saved.NativeExpired = false
	}
	step := &AgentPlanStep{Type: StepTypeAgent, CommonStepFields: CommonStepFields{ID: saved.StepID, Title: saved.Name, Description: saved.FirstMessage}, AgentConfigs: &saved.Config}
	runRoot := filepath.ToSlash(filepath.Join(hcpo.GetWorkspacePath(), "runs", hcpo.selectedRunFolder))
	// The native cwd is this writable run root. Frozen source uses read-only
	// modes; deliberate chmod by the service UID is an accepted boundary limit.
	read, write := hcpo.setupAgentFolderGuard(saved.StepID, saved.StepID, &saved.Config, AgentWriteAccess{DB: true, Knowledgebase: true})
	write = append(write, hcpo.GetWorkspacePath()+"/.sandbox-cache")
	// A native continuation retains its original private cwd and owner session.
	// Derive the runtime identity only from this validated, server-owned
	// conversation, never from a Python-supplied runtime/provider handle. Each
	// call closes its live runtime before returning; restore current guards and
	// resource selection when rebuilding the same conversation's next call.
	toolsSession := "python-runtime-" + saved.StepID
	hcpo.closeAgentRuntime(&agentSequenceSession{runtime: &agentSequenceRuntime{SessionID: toolsSession, Provider: saved.Config.ExecutionLLM.Provider, PreserveWorkspace: true}}, "rebuilding the saved Python agent conversation")
	mcpagent.ClearSessionsStopped([]string{toolsSession})
	agentCtx := context.WithValue(ctx, pythonAgentSelectionKey{}, selection)
	agentCtx = context.WithValue(agentCtx, agentSequenceFolderGuardOverrideKey{}, &agentSequenceFolderGuardOverride{ReadPaths: read, WritePaths: write, OutputPath: runRoot})
	agentCtx = context.WithValue(agentCtx, agentSequenceRuntimeSessionOverrideKey{}, &agentSequenceRuntimeSessionOverride{SessionID: toolsSession, KeepAlive: true})
	agentCtx, finish := hcpo.beginAgentExecution(agentCtx, step)
	var failure error
	defer func() { finish(reply.Text, failure) }()
	var runtime agents.OrchestratorAgent
	// Own cleanup before factory setup can allocate a tool session.
	cleanup := &agentSequenceSession{runtime: &agentSequenceRuntime{SessionID: toolsSession, PreserveWorkspace: true}}
	defer func() {
		common.ClearSessionBrowserSecrets(toolsSession)
		hcpo.closeAgentRuntime(cleanup, "Python agent call finished")
	}()
	saved.Session.delegation = &agentSequenceDelegation{ReadPaths: read, WritePaths: write, CreateAgent: func(turnCtx context.Context) (agents.OrchestratorAgent, error) {
		made, err := hcpo.createExecutionOnlyAgent(turnCtx, "execution_only", saved.StepID, saved.Name, &saved.Config, step, saved.StepID, "")
		if err != nil {
			return nil, err
		}
		runtime = made
		cleanup.runtime.Agent = made
		cleanup.runtime.Provider = made.GetConfig().LLMConfig.Primary.Provider
		if err := hcpo.protectPythonAgentArtifacts(saved.StepID); err != nil {
			return nil, err
		}
		common.SetSessionWorkingDir(toolsSession, workflowAbsPath(runRoot))
		if len(browserSecrets) > 0 {
			common.SetSessionBrowserSecrets(toolsSession, browserSecrets)
		}
		if err = made.GetBaseAgent().AddObserver(&pythonAgentLogObserver{log: log, redactValues: secretRedactValues}); err != nil {
			return nil, err
		}
		if handle := saved.AgentSessionHandle; handle != nil && !handle.Empty() {
			if err = made.GetBaseAgent().Resume(turnCtx, handle); err != nil {
				return nil, err
			}
		}
		return made, nil
	}, TurnVars: func(item AgentItem, message string, opening bool) map[string]string {
		vars := hcpo.buildAgentTemplateVars(agentCtx, step, item, 0, saved.StepID, message, read, write, AgentWriteAccess{DB: true, Knowledgebase: true})
		vars["WorkspacePath"], vars["StepExecutionPath"] = workflowAbsPath(runRoot), workflowAbsPath(runRoot)
		vars["BaseDescription"] = message
		return vars
	}}
	path, _ := hcpo.pythonAgentConversationPath(saved.StepID)
	persist := func() error {
		saved.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		body, err := json.Marshal(saved)
		if err != nil {
			return err
		}
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return hcpo.writePythonHelperState(writeCtx, path, string(body))
	}
	if err = persist(); err != nil {
		failure = err
		reply.Error = "Cannot save this agent conversation: " + err.Error()
		return reply
	}
	var finalAnswer string
	runTurn := func(message string) bool {
		item := AgentItem{ID: fmt.Sprintf("turn-%d", saved.Session.ExecutionTurnCount+1), Type: "user_message", Message: message, WriteAccess: AgentWriteAccess{DB: true}}
		result, turnErr := hcpo.executeAgentUserMessage(agentCtx, step, item, 0, saved.StepID, &saved.Session)
		finalAnswer = redactPythonAgentText(result, secretRedactValues)
		log.WriteAt("answer", []byte(finalAnswer+"\n"), time.Now().UTC())
		reply.Text = scriptOutputPreview(finalAnswer, log.Path())
		saved.AgentSessionHandle = currentAgentSessionHandle(runtime)
		if saveErr := persist(); saveErr != nil {
			failure = saveErr
			reply.Error = "The agent ran, but its continuation state could not be saved: " + redactPythonAgentText(saveErr.Error(), secretRedactValues)
			return false
		}
		if turnErr != nil {
			failure = turnErr
			redactedErr := redactPythonAgentText(turnErr.Error(), secretRedactValues)
			reply.Error = scriptOutputPreview(redactedErr, log.Path())
			log.Note("agent call failed: " + redactedErr)
			return false
		}
		return true
	}
	for _, message := range args.Messages {
		if !runTurn(message) {
			return reply
		}
	}
	// expect= (#3616): check the output without a model; failures go back to the same agent for a few
	// correction turns, then the call fails with the checks that still fail.
	if expect != nil {
		for try := 0; ; try++ {
			data, failures, checkErr := hcpo.checkPythonAgentExpect(ctx, expect, runRoot, attempt, try, finalAnswer)
			if checkErr != nil {
				failure = checkErr
				reply.Error = "The agent answered, but its output could not be checked: " + redaction.Text(checkErr.Error())
				return reply
			}
			if len(failures) == 0 {
				reply.Value = data
				break
			}
			log.Note(fmt.Sprintf("expect check %d failed: %s", try+1, strings.Join(failures, "; ")))
			if try >= pythonAgentExpectTries {
				failure = fmt.Errorf("output checks failed")
				reply.Error = scriptOutputPreview("The output still failed its checks after "+fmt.Sprint(pythonAgentExpectTries)+" corrections:\n- "+strings.Join(failures, "\n- "), log.Path())
				return reply
			}
			if !runTurn(pythonAgentCorrection(failures)) {
				return reply
			}
		}
	}
	answerPath := filepath.ToSlash(filepath.Join("runs", hcpo.selectedRunFolder, "helpers", "answers", attempt+".txt"))
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := hcpo.writePythonHelperState(writeCtx, answerPath, finalAnswer); err != nil {
		failure = err
		reply.Error = "The agent answered, but its full final answer could not be saved: " + redaction.Text(err.Error())
		return reply
	}
	reply.AnswerFile = workflowAbsPath(hcpo.GetWorkspacePath(), answerPath)
	reply.OK = true
	return reply
}

// Called by the existing run finalizer, never between helper calls or while
// waiting for capacity. Only these server-generated, run-owned sessions retire.
func (hcpo *StepBasedWorkflowOrchestrator) finishPythonAgentSessions(status string) {
	if status != "completed" && status != "failed" && status != "stopped" && status != "cancelled" {
		return
	}
	if hcpo.selectedRunFolder == "" {
		return
	}
	if err := visitPythonAgentConversations(GetPromptDocsRoot(), hcpo.GetWorkspacePath(), hcpo.selectedRunFolder, func(saved pythonAgentConversation) {
		if status == "failed" {
			// Close live processes/connections but retain the native history for
			// a later Resume. The existing server sweep expires it after 72h.
			provider := ""
			if saved.Config.ExecutionLLM != nil {
				provider = saved.Config.ExecutionLLM.Provider
			}
			hcpo.closeAgentRuntime(&agentSequenceSession{runtime: &agentSequenceRuntime{SessionID: "python-runtime-" + saved.StepID, Provider: provider, PreserveWorkspace: true}}, "failed Python run awaiting resume")
		} else {
			mcpagent.CloseSession("python-runtime-" + saved.StepID)
		}
	}); err != nil {
		hcpo.GetLogger().Warn(fmt.Sprintf("Cannot read Python agent homes for terminal cleanup: %v", err))
	}
}

const pythonAgentExpiryMarkerFile = ".native_expired.json"

type pythonAgentExpiryMarker struct {
	ExpiredForCompletedAt string `json:"expired_for_completed_at"`
}

// PythonAgentExpiryStats reports what one ExpireFailedPythonAgentSessions pass
// did on a run folder so callers can log scanned vs marker-skipped counts.
type PythonAgentExpiryStats struct {
	Expired       int
	SkippedMarked bool
	Scanned       bool
	FilesRead     int
}

// Only protected, run-owned conversation records can identify a native home.
// Never walk arbitrary provider temp directories or accept a saved disk path.
func visitPythonAgentConversations(docs, workspace, folder string, visit func(pythonAgentConversation)) error {
	_, _, err := visitPythonAgentConversationsWithStats(docs, workspace, folder, visit)
	return err
}

func visitPythonAgentConversationsWithStats(docs, workspace, folder string, visit func(pythonAgentConversation)) (bool, int, error) {
	view := workflowfiles.WorkflowFS{Docs: docs, Root: workspace}
	dir := filepath.ToSlash(filepath.Join("runs", folder, "helpers", "conversations"))
	entries, err := view.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, 0, nil
		}
		return false, 0, err
	}
	filesRead := 0
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".json")
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || !strings.HasPrefix(id, "python-agent-") {
			continue
		}
		if _, err := uuid.Parse(strings.TrimPrefix(id, "python-agent-")); err != nil {
			continue
		}
		filesRead++
		raw, err := fs.ReadFile(view, dir+"/"+entry.Name())
		var saved pythonAgentConversation
		if err != nil || json.Unmarshal(raw, &saved) != nil || saved.StepID != id || saved.WorkspacePath != workspace || saved.RunFolder != folder || saved.OwnerKind != "python_agent" {
			continue
		}
		visit(saved)
	}
	return true, filesRead, nil
}

// ExpireFailedPythonAgentSessions runs in the server's existing two-minute
// cleanup sweep. Disk metadata survives restarts; active runs are never expired.
// Run outputs and conversation evidence remain available after native expiry.
func ExpireFailedPythonAgentSessions(docs, workspace, folder string, now time.Time) (int, error) {
	stats, err := ExpireFailedPythonAgentSessionsWithStats(docs, workspace, folder, now)
	return stats.Expired, err
}

// ExpireFailedPythonAgentSessionsWithStats expires native homes for a failed
// run older than 72h and writes a marker keyed on the run's completed_at inside
// the protected conversations directory so subsequent sweeps skip re-reading
// every conversation JSON. If the run is later resumed and fails again, its
// completed_at changes and the marker self-invalidates.
func ExpireFailedPythonAgentSessionsWithStats(docs, workspace, folder string, now time.Time) (PythonAgentExpiryStats, error) {
	if err := ValidateWorkflowRunFolder(folder); err != nil {
		return PythonAgentExpiryStats{}, err
	}
	view := workflowfiles.WorkflowFS{Docs: docs, Root: workspace}
	raw, err := fs.ReadFile(view, filepath.ToSlash(filepath.Join("runs", folder, "run_metadata.json")))
	if err != nil {
		return PythonAgentExpiryStats{}, nil
	}
	var metadata struct {
		Status      string    `json:"status"`
		CompletedAt time.Time `json:"completed_at"`
	}
	if json.Unmarshal(raw, &metadata) != nil || metadata.Status != "failed" || metadata.CompletedAt.IsZero() || now.Before(metadata.CompletedAt.Add(72*time.Hour)) {
		return PythonAgentExpiryStats{}, nil
	}
	completedKey := metadata.CompletedAt.UTC().Format(time.RFC3339Nano)
	convDir := filepath.ToSlash(filepath.Join("runs", folder, "helpers", "conversations"))
	if markerRaw, readErr := fs.ReadFile(view, convDir+"/"+pythonAgentExpiryMarkerFile); readErr == nil {
		var marker pythonAgentExpiryMarker
		if json.Unmarshal(markerRaw, &marker) == nil && marker.ExpiredForCompletedAt == completedKey {
			return PythonAgentExpiryStats{SkippedMarked: true}, nil
		}
	}
	var (
		stats    PythonAgentExpiryStats
		writeErr error
	)
	dirExists, filesRead, err := visitPythonAgentConversationsWithStats(docs, workspace, folder, func(saved pythonAgentConversation) {
		if saved.NativeExpired {
			return
		}
		// Persist expiry first so a later follow-up can restart plainly rather
		// than attempting an invalid native handle after the home is removed.
		saved.NativeExpired = true
		data, marshalErr := json.Marshal(saved)
		if marshalErr != nil {
			writeErr = marshalErr
			return
		}
		root, relative, openErr := workflowfiles.OpenWorkflowDirectory(docs, workspace, convDir)
		if openErr != nil {
			writeErr = openErr
			return
		}
		defer root.Close()
		directory, openErr := workflowfiles.OpenDirectory(root, relative, false)
		if openErr != nil {
			writeErr = openErr
			return
		}
		defer directory.Close()
		if err := workflowfiles.WriteServerFile(directory, saved.StepID+".json", data); err != nil {
			writeErr = err
			return
		}
		mcpagent.CloseSession("python-runtime-" + saved.StepID)
		stats.Expired++
	})
	stats.Scanned = dirExists
	stats.FilesRead = filesRead
	if err != nil {
		return stats, err
	}
	if writeErr != nil {
		return stats, writeErr
	}
	if dirExists {
		markerData, marshalErr := json.Marshal(pythonAgentExpiryMarker{ExpiredForCompletedAt: completedKey})
		if marshalErr != nil {
			return stats, marshalErr
		}
		root, relative, openErr := workflowfiles.OpenWorkflowDirectory(docs, workspace, convDir)
		if openErr != nil {
			return stats, openErr
		}
		defer root.Close()
		directory, openErr := workflowfiles.OpenDirectory(root, relative, false)
		if openErr != nil {
			return stats, openErr
		}
		defer directory.Close()
		if err := workflowfiles.WriteServerFile(directory, pythonAgentExpiryMarkerFile, markerData); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

// retiredKnowledgeArgument reports a legacy agent(knowledge=...) value an older
// script still passes, as "read", "write" or "other", so the log can name
// scripts to clean up without echoing script text. "" when none was passed.
func retiredKnowledgeArgument(arguments map[string]interface{}) string {
	value, ok := arguments["knowledge"].(string)
	if !ok || strings.TrimSpace(value) == "" {
		return ""
	}
	switch value {
	case "read", "write":
		return value
	}
	return "other"
}
