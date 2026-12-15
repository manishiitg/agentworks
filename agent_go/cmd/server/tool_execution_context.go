package server

import (
	"context"
	"fmt"
	"log"
	"strings"

	virtualtools "github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/virtual-tools"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productpolicy"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costobserver"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
	"github.com/manishiitg/mcpagent/executor"
	"github.com/manishiitg/mcpagent/mcpclient"
)

// bindToolExecutionContext captures the authenticated query's identity, not
// model arguments or a fallback local user. Every platform tool registered on
// the query's definition receives these claims, regardless of its transport.
// Action-specific authorization remains in the tool/UI handler.
func (api *StreamingAPI) bindToolExecutionContext(requestCtx context.Context, session string, req QueryRequest, readOnly bool) func(context.Context, string) (context.Context, error) {
	return api.bindToolExecutionContextForSession(requestCtx, session, session, req, readOnly)
}

// bindToolExecutionContextForSession separates the durable authority session
// from the session that actually invokes tools. Root agents use the same value
// for both. Delegated/background agents use an isolated tool session while
// retaining the parent's authenticated owner and revocation checks.
func (api *StreamingAPI) bindToolExecutionContextForSession(requestCtx context.Context, authoritySession, toolSession string, req QueryRequest, readOnly bool) func(context.Context, string) (context.Context, error) {
	var bound *UserClaims
	if claims := GetUserFromContext(requestCtx); claims != nil {
		copy := *claims
		if claims.ExecutionPrincipal != nil {
			principal := *claims.ExecutionPrincipal
			copy.ExecutionPrincipal = &principal
		}
		bound = &copy
	}
	// Typed functions may execute with the Crew owner's authority while their
	// records belong to the original caller. This trusted attribution already
	// survives queued turns; never accept a user ID from function arguments.
	dataCaller := costobserver.AttributionFromContext(requestCtx).ActorID
	if dataCaller == "" && bound != nil {
		dataCaller = firstNonEmptyTrimmed(crewGuestCallerForTurn(req, bound.UserID), bound.UserID)
	}
	return func(ctx context.Context, tool string) (context.Context, error) {
		if bound == nil || strings.TrimSpace(bound.UserID) == "" || strings.TrimSpace(authoritySession) == "" || strings.TrimSpace(toolSession) == "" {
			return nil, fmt.Errorf("%s requires an authenticated session", tool)
		}
		if !builderProductSelection(bound).AllowsTool(tool) {
			return nil, fmt.Errorf("%s belongs to a product unavailable in this installation or to this account", tool)
		}
		// An MCP connection acts with its person's role: the Run denylist applies
		// only to a Run turn, never to an owner's or editor's Builder turn.
		if readOnly && accessTokenRunToolDenied(bound, tool) {
			return nil, fmt.Errorf("%s is unavailable to external access tokens", tool)
		}
		callerSession := executor.SessionIDFromContext(ctx)
		if callerSession == "" {
			callerSession, _ = ctx.Value(common.ChatSessionIDKey).(string)
		}
		// Workflow steps use registered child/group MCP sessions for their
		// session-scoped HTTP bridge. They are owned by the authenticated parent
		// HTTP run and must retain that run's bound identity. Do not admit a
		// merely similar-looking session ID: only the live registry relationship
		// established by RegisterHTTPSession is authoritative.
		callerOwnedBySession := toolSession == authoritySession && callerSession != "" &&
			mcpclient.GetSessionRegistry().HTTPSessionForMCPSession(callerSession) == authoritySession
		if callerSession != "" && callerSession != toolSession && !callerOwnedBySession {
			// A rejection is rare and hard to diagnose from the error alone (PLAT-514): record which sessions disagreed.
			log.Printf("[TOOL_OWNERSHIP] rejected %s: caller=%q tool_session=%q authority=%q caller_parent=%q", tool, callerSession, toolSession, authoritySession, mcpclient.GetSessionRegistry().HTTPSessionForMCPSession(callerSession))
			return nil, fmt.Errorf("%s caller does not own this tool session", tool)
		}
		if claims := GetUserFromContext(ctx); claims != nil && (claims.UserID != bound.UserID || claims.Provider != bound.Provider || claims.BotRouteGrant != bound.BotRouteGrant) {
			return nil, fmt.Errorf("%s caller identity conflicts with its authenticated session", tool)
		}
		if userID, _ := ctx.Value(common.UserIDKey).(string); userID != "" && userID != bound.UserID {
			return nil, fmt.Errorf("%s caller identity conflicts with its authenticated session", tool)
		}
		if api.eventStore != nil {
			if owner := api.eventStore.GetSessionOwner(authoritySession); owner != "" && owner != bound.UserID {
				return nil, fmt.Errorf("%s session ownership changed; start a new turn", tool)
			}
		}
		// bot_route (Slack channel grants, revalidated below) and bot_owner
		// (WhatsApp turns as the paired owner, authenticated at message
		// ingress) are the two principals a bot-marked session may execute
		// under. Anything else bound here means the session changed origin
		// underneath its tools.
		if bound.Provider != "bot_route" && bound.Provider != "bot_owner" && bound.Provider != slackDMProvider {
			if _, bot := api.botExecutionForSession(authoritySession); bot {
				return nil, fmt.Errorf("%s session origin changed; start a new turn", tool)
			}
			// A bot-marked session whose current turn is the owner's own
			// Slack DM or WhatsApp message keeps the tools its CLI was
			// launched with: the owner check above holds, and one person has
			// one chat (senderProfileTurn), so a DM continues a warm CLI a
			// web turn started. Only a shared channel route may not run on a
			// person's tools. Refusing every bot-marked session broke all
			// tools of a Crew's main chat when a Slack DM followed a web turn
			// (server A 2026-09-28).
			if active, _ := api.getActiveSession(authoritySession); active != nil && (active.BotPlatform != "" || strings.HasPrefix(active.TriggeredBy, "bot:")) && !ownersOwnBotTurn(active.TurnProvider) {
				return nil, fmt.Errorf("%s session origin changed; start a new turn", tool)
			}
		}
		copy := *bound
		if ask := crewAskInputFromContext(requestCtx); ask != nil && toolSession == authoritySession {
			ctx = context.WithValue(ctx, crewAskInputKey{}, ask)
		}
		if sharedAsk, ok := requestCtx.Value(crewMacSharedAskKey{}).(*crewMacSharedAsk); ok && sharedAsk != nil && toolSession == authoritySession {
			ctx = context.WithValue(ctx, crewMacSharedAskKey{}, sharedAsk)
		}
		// Never transfer a selected plugin to a child session or a warm CLI's later turn.
		var pluginTurn pluginReadTurn
		if !readOnly && toolSession == authoritySession && !callerOwnedBySession && req.pluginTurn.session == toolSession && req.pluginTurn.run != "" {
			pluginTurn = req.pluginTurn
		}
		ctx = context.WithValue(ctx, pluginReadTurnKey{}, pluginTurn)
		// A delegated or different product binding must not inherit setup authority.
		ctx = context.WithValue(ctx, vaultBuilderKey{}, nil)
		ctx = context.WithValue(ctx, knowledgeProjectBuilderKey{}, nil)
		if operationID := virtualtools.FeedbackOperationFromContext(requestCtx); operationID != "" {
			ctx = virtualtools.WithFeedbackOperation(ctx, operationID)
		}
		ctx = context.WithValue(ctx, UserContextKey, &copy)
		ctx = context.WithValue(ctx, common.UserIDKey, copy.UserID)
		if strings.TrimSpace(copy.Username) != "" {
			// Change log entries name the person, not only the account ID.
			ctx = context.WithValue(ctx, common.UsernameKey, copy.Username)
		}
		ctx = workspace.WithDatabaseCaller(ctx, dataCaller)
		// All registered step/delegated tool sessions retain the authenticated
		// root controller. A child may not invent a different browser owner.
		ctx = context.WithValue(ctx, common.WorkflowSessionIDKey, authoritySession)
		ctx = executor.WithSessionID(ctx, toolSession)

		if copy.AccessToken != nil || copy.Provider == "bot_route" || copy.Provider == slackDMProvider {
			validated, err := api.revalidateExecutionPrincipal(ctx, req)
			if err != nil {
				return nil, err
			}
			ctx = validated
			copy = *GetUserFromContext(ctx)
		} else if access := userAccessForClaims(&copy); access.Disabled || directoryUserIsUnknown(&copy) {
			common.RevokeProcessBridgeCredential(authoritySession, "account_unavailable")
			return nil, fmt.Errorf("%s account is unavailable", tool)
		}
		access, err := api.conversationTargetAccess(ctx, req)
		if err != nil {
			return nil, err
		}
		if access == WorkflowAccessNone || (!readOnly && access == WorkflowAccessRead) {
			common.RevokeProcessBridgeCredential(authoritySession, "access_changed")
			return nil, fmt.Errorf("%s session permissions changed; start a new turn", tool)
		}
		if !builderProductSelection(&copy).AllowsTool(tool) || readOnly && accessTokenRunToolDenied(&copy, tool) {
			return nil, fmt.Errorf("%s is unavailable to this connection", tool)
		}
		if vaultBuilderQuery(req, &copy, authoritySession, toolSession, readOnly) {
			if !canUseCapLayerProfile(ctx, req.AgentProfileID) || api.mcpSessionPerson(authoritySession) != copy.UserID {
				return nil, fmt.Errorf("Vault builder requires an administrator-owned session")
			}
			ctx = context.WithValue(ctx, vaultBuilderKey{}, vaultBuilderAuthority{copy.UserID, toolSession})
		}
		if knowledgeProjectBuilderQuery(req, &copy, authoritySession, toolSession, readOnly) &&
			(callerSession == "" || callerSession == toolSession) {
			ctx = context.WithValue(ctx, knowledgeProjectBuilderKey{}, knowledgeProjectBuilderAuthority{copy.UserID, req.SelectedFolder, toolSession})
		} else if isProjectProfileID(req.AgentProfileID) && isKnowledgeProjectTool(tool) {
			log.Printf("[KB_PROJECT] no Builder authority for %s: phase=%s mode=%s triggered_by=%q bot=%q caller=%q tool_session=%q authority=%q owned=%v read_only=%v",
				tool, req.PhaseID, req.AgentMode, req.TriggeredBy, req.BotPlatform, callerSession, toolSession, authoritySession, callerOwnedBySession, readOnly)
		}

		action := ""
		switch tool {
		// A dashboard save is what people open (no drafts, owner 9 Dec 2026), so it needs the Team's publish right
		// that the old publish step needed.
		case "create_dashboard", "update_dashboard", "restore_dashboard", "delete_dashboard", "undelete_dashboard", "publish_dashboard_online", "link_dashboard_app", "share_dashboard_with_team":
			action = "publish"
		}
		if action != "" && strings.HasPrefix(req.SelectedFolder, "Workflow/") {
			if err := authorizeTeamAction(ctx, req.SelectedFolder, action); err != nil {
				return nil, err
			}
		}
		refreshLinkedCrewSessionAccess(ctx, toolSession)
		activeReq := req
		if api != nil {
			api.lastQueryMu.RLock()
			if current, known := api.lastQueryRequests[authoritySession]; known {
				activeReq = current
			}
			api.lastQueryMu.RUnlock()
		}
		// A warm session can receive a teammate's message after registration.
		if IsLocalMode() && macBrainTool(tool) && (readOnly || dataCaller != copy.UserID || !macBrainOwnerTurn(activeReq)) {
			log.Printf("[BRAIN_PROXY] event=refused tool=%s reason=not_owner_turn", tool)
			return nil, fmt.Errorf("Use Brain from your own project chat")
		}
		turnRefs := activeReq.authorizedWorkflowContextReadPaths
		if len(turnRefs) == 0 {
			turnRefs = activeReq.WorkflowContextPaths
		}
		ctx = withTurnReachReferences(ctx, turnRefs)
		ctx = withTurnAgentReferences(ctx, activeReq.authorizedTurnAgentTargets)
		return productpolicy.WithSelection(ctx, builderProductSelection(&copy)), nil
	}
}

// ownersOwnBotTurn reports a bot turn that runs as the session's own person:
// their 1:1 Slack DM or their WhatsApp. A channel route, or a turn whose
// principal is unknown, is not.
func ownersOwnBotTurn(provider string) bool {
	return provider == slackDMProvider || provider == "bot_owner"
}
