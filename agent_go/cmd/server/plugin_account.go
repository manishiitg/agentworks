package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	unifiedevents "github.com/manishiitg/mcpagent/events"
	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// Only a server-resolved slash selection in an attended foreground turn
// carries this binding. Nothing here can be supplied in a tool request.
type pluginReadTurn struct {
	file, session, run, provider string
	attempted                    *atomic.Bool
}
type pluginReadTurnKey struct{}
type pluginAccountContextKey struct{}
type pluginAccountContext struct {
	turn     pluginReadTurn
	selected pluginReadAuthority
}
type pluginAccountHost struct{ api *StreamingAPI }

func (api *StreamingAPI) pluginReadService() *pluginReadBroker {
	api.pluginReadOnce.Do(func() { api.pluginBroker = newPluginReadBroker(pluginMCPConnector{host: pluginAccountHost{api}}) })
	return api.pluginBroker
}

func pluginReadIdentity(rec *githubAccountRecord) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{rec.ID, rec.Login, rec.ConnectedAt, rec.VaultID, rec.SecretName, rec.Scopes}, "\x00"))))
}

func (h pluginAccountHost) Inspect(ctx context.Context, t pluginReadTarget) (pluginReadAuthority, error) {
	pc, _ := ctx.Value(pluginAccountContextKey{}).(pluginAccountContext)
	a, turn := pc.selected, pc.turn
	if !localDesktopImportAllowed() || os.Getenv("AGENTWORKS_PLUGIN_READ_PILOT") != "1" || turn.run == "" || turn.run != t.Run || turn.session == "" || turn.session != chatSessionIDFromContext(ctx) || turn.run != h.api.currentConversationTurnExecutionID(turn.session) || a.Actor == "" || a.Actor != mySkillsPerson(ctx) || !isOwnerOriginatedTurn(turn.session, a.Actor) || a.Project != t.Project || a.Package != t.Package || a.Repository != t.Repository || !crewProjectOwnedByCallerStrict(a.Actor, t.Project) {
		return pluginReadAuthority{}, pluginReadDenied("inactive_owner_turn")
	}
	rec, err := projectGitHubConnection(ctx, a.Actor, t.Project)
	if err != nil || rec == nil || rec.ID == "" || rec.Login == "" || rec.ConnectedAt == "" {
		return pluginReadAuthority{}, pluginReadDenied("connect_project_github")
	}
	a.Host = desktopMachineID()
	a.Account = rec.ID
	a.AccessRevision = pluginReadIdentity(rec)
	a.PolicyRevision = "desktop-owner-pull-v1"
	return a, nil
}

// This adapter is fixed by the platform, not loaded from the package.
// The MCP request is a selector only; use the frozen decision, never
// arbitrary tool arguments, to construct the actual read.
func (h pluginAccountHost) OpenRead(ctx context.Context, d pluginReadDecision) (*mcpclient.Client, error) {
	server := mcpserver.NewMCPServer("agentworks-pull-read", "1", mcpserver.WithToolCapabilities(false))
	server.AddTool(mcp.NewTool(pluginPullReadTool), func(_ context.Context, r mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		owner, repo, _ := strings.Cut(d.Target.Repository, "/")
		if len(r.GetArguments()) != 3 || r.GetString("owner", "") != owner || r.GetString("repo", "") != repo || r.GetInt("pull_number", 0) != d.Target.Pull {
			return nil, pluginReadDenied("read_target_changed")
		}
		a, err := h.Inspect(ctx, d.Target)
		if err != nil || a != d.Authority {
			return nil, pluginReadDenied("host_binding_changed")
		}
		current, err := h.api.pluginReadService().resolve(ctx, d.Target)
		if err != nil || current != d {
			return nil, pluginReadDenied("changed_before_read")
		}
		text, err := githubApprovedPull(ctx, d)
		if err != nil {
			return nil, pluginReadDenied("github_read_failed")
		}
		return mcp.NewToolResultText(text), nil
	})
	return mcpclient.NewInProcessClient(server)
}

const (
	pluginAllowOnce = "Read this pull request once"
	pluginAllowRepo = "Allow repository reads for 30 days"
	pluginDeny      = "Don't allow"
)

func pluginAnswer(auto bool, answers []unifiedevents.CodingAgentQuestionAnswer) string {
	if auto || len(answers) != 1 || answers[0].ID != "plugin_read" || answers[0].OtherText != "" || len(answers[0].SelectedLabels) != 1 {
		return pluginDeny
	}
	switch answers[0].SelectedLabels[0] {
	case pluginAllowRepo:
		return pluginAllowRepo
	case pluginAllowOnce:
		return pluginAllowOnce
	}
	return pluginDeny
}

func (api *StreamingAPI) readPluginPull(ctx context.Context, root string, args map[string]any) (string, error) {
	turn, _ := ctx.Value(pluginReadTurnKey{}).(pluginReadTurn)
	if os.Getenv("AGENTWORKS_PLUGIN_READ_PILOT") != "1" || !localDesktopImportAllowed() {
		return "", fmt.Errorf("the guarded GitHub plugin pilot is not enabled on this host")
	}
	actor := personalPluginActor(ctx, root)
	parts := strings.Split(turn.file, "/")
	if actor == "" || len(parts) != 5 || parts[0] != "plugins" || parts[4] != "SKILL.md" || turn.run == "" || turn.session != chatSessionIDFromContext(ctx) || turn.run != api.currentConversationTurnExecutionID(turn.session) || codingAgentAsksWithoutWaiting(turn.provider) {
		return "", pluginReadDenied("select_plugin_in_own_chat")
	}
	repo := stringToolArg(args, "plugin_repo")
	number, err := strconv.Atoi(stringToolArg(args, "plugin_pull"))
	if err != nil || number < 1 || !pluginRepo.MatchString(repo) || strings.Contains(repo, "..") {
		return "", fmt.Errorf("choose owner/repository and a positive pull number")
	}
	b := api.pluginReadService()
	inventory, err := b.inventory(ctx, root)
	if err != nil {
		return "", err
	}
	a, err := bindPluginRead(pluginReadAuthority{Actor: actor, Project: root, Package: parts[1], Repository: repo}, inventory, parts[3])
	if err != nil || a.Release != parts[2] || !a.declared {
		return "", pluginReadDenied("undeclared_or_stale_selection")
	}
	ctx = context.WithValue(ctx, pluginAccountContextKey{}, pluginAccountContext{turn, a})
	target := pluginReadTarget{root, a.Package, turn.run, repo, number}
	decision, err := b.resolve(ctx, target)
	if err != nil {
		return "", fmt.Errorf("check the selected GitHub account and open this plugin in your own project chat")
	}
	b.mu.Lock()
	granted := b.now().Before(b.grants[decision.Authority])
	b.mu.Unlock()
	if granted {
		return b.dispatch(ctx, pluginReadTicket{Decision: decision}, false, true)
	}
	if turn.attempted == nil || !turn.attempted.CompareAndSwap(false, true) {
		return "", pluginReadDenied("approval_already_requested")
	}
	id, err := b.propose(ctx, target)
	if err != nil {
		return "", err
	}
	defer func() { b.mu.Lock(); delete(b.pending, id); b.mu.Unlock() }()
	b.mu.Lock()
	frozen := b.pending[id].Decision
	b.mu.Unlock()
	rec, err := projectGitHubConnection(ctx, actor, root)
	if err != nil || rec == nil || pluginReadIdentity(rec) != frozen.Authority.AccessRevision || frozen != decision {
		return "", pluginReadDenied("account_changed")
	}
	prompt := fmt.Sprintf("Let /%s read %s #%d using GitHub @%s? The title, description and changed lines will go to this chat and its coding app. No posting. A 30-day choice covers other pull requests in this repository only, for this plugin version, project, login and computer. Restart or revoke_reads clears access.", parts[3], repo, number, rec.Login)
	question := map[string]any{"native_request_kind": "command_approval", "questions": []any{map[string]any{"id": "plugin_read", "header": "Plugin access", "question": prompt, "options": []any{map[string]any{"label": pluginDeny}, map[string]any{"label": pluginAllowOnce}, map[string]any{"label": pluginAllowRepo}}}}}
	response := make(chan string, 1)
	ask, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	_, err = api.waitForCodingAgentClarification(withClarificationSettled(ask, func(auto bool, answers []unifiedevents.CodingAgentQuestionAnswer) {
		response <- pluginAnswer(auto, answers)
	}), turn.session, turn.provider, question)
	if err != nil {
		return "", pluginReadDenied("approval_interrupted")
	}
	select {
	case action := <-response:
		if action == pluginDeny {
			return "", pluginReadDenied("declined")
		}
		log.Printf("[PLUGIN_READ] event=approved session=%s run=%s package=%s remember=%t", turn.session, turn.run, a.Package, action == pluginAllowRepo)
		return b.confirm(ctx, id, action == pluginAllowRepo)
	default:
		return "", pluginReadDenied("no_owner_answer")
	}
}
func newPluginAttempt() *atomic.Bool { return new(atomic.Bool) }
