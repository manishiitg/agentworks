package server

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/common"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/knowledgebase"
)

// lastVaultSlackPromptLine keeps the last known Vault Slack prompt line per
// (workspace, caller, owner) so a transient Vault timeout keeps the prompt
// stable instead of dropping the line and busting the prompt cache (#4560).
var lastVaultSlackPromptLine sync.Map // "workspace\x00caller\x00owner" -> string

// buildConnectedToolsPrompt returns a compact summary of integrations currently
// connected to this project so the agent knows what is available without extra
// discovery calls. It never contacts external providers, never prints
// credentials, and respects caller permissions (Run mode, guest asks, and local
// vs server mode).
func (api *StreamingAPI) buildConnectedToolsPrompt(ctx context.Context, profileID string, claims *UserClaims, workspacePath string, crewAskOnly, readOnly bool) string {
	if !isProjectProfileID(profileID) || strings.TrimSpace(workspacePath) == "" {
		return ""
	}
	callerID := ""
	if claims != nil {
		callerID = strings.TrimSpace(claims.UserID)
	}
	owner, hasOwner := crewProjectOwnerID(workspacePath)
	if !hasOwner {
		owner = callerID
	}
	lines := []string{}

	// 1. GitHub: only when the turn receives project secrets (not guest asks).
	if !crewAskOnly && owner != "" {
		if rec, err := projectGitHubConnection(ctx, owner, workspacePath); err == nil && rec != nil && strings.TrimSpace(rec.Login) != "" {
			lines = append(lines, "- **GitHub**: connected as `"+strings.TrimSpace(rec.Login)+"` (use `integrations action=github operation=...` or `$SECRET_GITHUB_TOKEN`)")
		}
	}

	// 2. Slack as me: Vault personal Slack first, falling back to legacy place attachments.
	slackAdded := false
	if vaultConfigured() {
		slackCacheKey := workspacePath + "\x00" + callerID + "\x00" + owner
		vaultCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		servers, chosenOnly, selErr := projectAppSelection(vaultCtx, workspacePath)
		if selErr == nil {
			vaultLookupFailed := false
			checkVaultSlack := func(person string, isOwner bool) (string, bool) {
				if person == "" {
					return "", false
				}
				conns, err := ownVaultSlacks(vaultCtx, person)
				if err != nil {
					vaultLookupFailed = true
					return "", false
				}
				var matched *personalSlackConnection
				if isOwner {
					if chatID := common.SlackConnectionFromContext(ctx); chatID != "" {
						for i := range conns {
							if conns[i].Status == "active" && conns[i].ID == chatID {
								matched = &conns[i]
								break
							}
						}
					}
					if matched == nil {
						if activeID, _, _, isOff := resolvePersonalSlackForProject(vaultCtx, person, workspacePath, servers, chosenOnly, conns); !isOff && activeID != "" {
							for i := range conns {
								if conns[i].Status == "active" && conns[i].ID == activeID {
									matched = &conns[i]
									break
								}
							}
						}
					}
				} else {
					// On shared projects, only an explicitly selected workspace applies (never another person's all-projects default).
					for i := range conns {
						if conns[i].Status == "active" && containsExactString(servers, vaultServerName(conns[i].ID)) {
							matched = &conns[i]
							break
						}
					}
				}
				if matched == nil {
					return "", false
				}
				label := firstNonBlank(formatSlackIdentity(readVaultSlackIdentity(matched.ID)), strings.TrimSpace(matched.Label), "Slack")
				if isOwner {
					return "- **Slack as me**: " + label + " (full access via Slack MCP tools)", true
				}
				return "- **Slack as me**: " + label + " (send-only via Slack MCP tools; only the account owner can read or search)", true
			}
			if line, ok := checkVaultSlack(callerID, true); ok {
				lines = append(lines, line)
				lastVaultSlackPromptLine.Store(slackCacheKey, line)
				slackAdded = true
			} else if owner != "" && owner != callerID {
				if line, ok := checkVaultSlack(owner, false); ok {
					lines = append(lines, line)
					lastVaultSlackPromptLine.Store(slackCacheKey, line)
					slackAdded = true
				}
			}
			if !slackAdded {
				if vaultLookupFailed {
					if prev, ok := lastVaultSlackPromptLine.Load(slackCacheKey); ok && prev.(string) != "" {
						lines = append(lines, prev.(string))
						slackAdded = true
					}
				} else {
					lastVaultSlackPromptLine.Delete(slackCacheKey)
				}
			}
		} else if prev, ok := lastVaultSlackPromptLine.Load(slackCacheKey); ok && prev.(string) != "" {
			lines = append(lines, prev.(string))
			slackAdded = true
		}
		cancel()
	}
	if !slackAdded {
		if attachments, err := placeMCPAttachmentsFor(projectRootOf(workspacePath)); err == nil && len(attachments) > 0 {
			sort.Slice(attachments, func(i, j int) bool {
				if attachments[i].Owner != attachments[j].Owner {
					return attachments[i].Owner < attachments[j].Owner
				}
				if attachments[i].Server != attachments[j].Server {
					return attachments[i].Server < attachments[j].Server
				}
				return attachments[i].Scope < attachments[j].Scope
			})
			for _, a := range attachments {
				if a.Scope != "user" {
					continue
				}
				server, err := personalSlackServer(a.Owner, a.Server)
				if err != nil {
					continue
				}
				dir, err := placeMCPDir(a.Owner)
				if err != nil || !placeMCPServerConnected(dir, a.Owner, server) {
					continue
				}
				label := firstNonBlank(strings.TrimSpace(server.Label), "Slack")
				if callerID != "" && a.Owner == callerID {
					lines = append(lines, "- **Slack as me**: "+label+" (full access via Slack MCP tools)")
				} else {
					lines = append(lines, "- **Slack as me**: "+label+" (send-only via Slack MCP tools; only the account owner can read or search)")
				}
			}
		}
	}

	// 3. Google apps: active connected account for this chat/project (#7447).
	if !crewAskOnly && !readOnly {
		if svc := services.GetGmailService(); svc != nil {
			scope := gmailToolScope(workspacePath)
			scope.UserID = callerID
			scope.ChatConnectionID = common.GoogleConnectionFromContext(ctx)
			var conns []services.GmailConnection
			if conn, err := svc.ConnectionForScope("", scope); err == nil {
				conns = []services.GmailConnection{conn}
			} else {
				conns = svc.ConnectionsUsableFrom(scope)
			}
			sort.Slice(conns, func(i, j int) bool { return conns[i].ID < conns[j].ID })
			for _, conn := range conns {
				if !conn.Enabled || conn.Status != services.GmailConnectionConnected {
					continue
				}
				label := firstNonBlank(strings.TrimSpace(conn.Email), strings.TrimSpace(conn.DisplayName))
				if label == "" {
					continue
				}
				grants := connectedGoogleGrants(conn)
				if len(grants) > 0 {
					lines = append(lines, "- **Google apps**: "+label+" ("+strings.Join(grants, ", ")+"; use `integrations action=google`)")
				} else {
					lines = append(lines, "- **Google apps**: "+label+" (connected; check grants with `integrations action=google_connections`)")
				}
			}
		}
	}

	// 4. Computer use: local Mac, owner/Builder only, when explicitly enabled.
	if IsLocalMode() && !readOnly && !crewAskOnly && computerUseAllowed(claims) && websiteDeviceClaims(claims) && callerID != "" && crewProjectOwnedByCaller(callerID, workspacePath) {
		if settings, err := readComputerUse(workspacePath); err == nil && settings.Enabled {
			lines = append(lines, "- **Computer use**: enabled on this computer (use `computer_use`; read `crew-laptop` skill)")
		}
	}

	// 5. Slack bot: server projects only.
	if !IsLocalMode() {
		if connID, err := productSlackConnectionID(ctx, profileID, workspacePath); err == nil && connID != "" {
			if svc := services.GetSlackService(); svc != nil {
				if conn, ok := svc.GetConnection(connID); ok && conn.Enabled && conn.BotToken != "" && conn.AppToken != "" {
					name := firstNonBlank(strings.TrimSpace(conn.DisplayName), "Saved Slack bot")
					if name == "Default" {
						name = "Saved Slack bot"
					}
					lines = append(lines, "- **Slack bot**: "+name+" (configured for this project)")
				}
			}
		}
	}

	// 6. Company Brain: compact, cache-safe folder map when enabled on this project.
	if brainLine := connectedBrainPromptLine(ctx, claims, workspacePath, crewAskOnly, readOnly); brainLine != "" {
		lines = append(lines, brainLine)
	}

	// 7. GitHub-backed Knowledge Bases: deterministic local mirror paths & README summaries.
	if brainReposLine := connectedBrainReposPromptLine(ctx, workspacePath); brainReposLine != "" {
		lines = append(lines, brainReposLine)
	}

	if len(lines) == 0 {
		return ""
	}
	return "\n## Connected here\n\n" + strings.Join(lines, "\n") + "\n"
}

func connectedBrainPromptLine(ctx context.Context, claims *UserClaims, workspacePath string, crewAskOnly, readOnly bool) string {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || !productEnabled("knowledgebase") || !knowledgebaseMCPAllowed(claims) {
		return ""
	}
	project, err := knowledgeProjectLoad(ctx, claims.UserID, workspacePath, false)
	if err != nil || project.BrainMode() == "off" {
		return ""
	}
	service, err := knowledgebaseService()
	if err != nil {
		return ""
	}
	access := userAccessForClaims(claims)
	principal := knowledgebase.Principal{
		IdentityID: claims.UserID,
		IsAdmin:    access.Admin && !access.Disabled,
	}
	folders, total, canRead, canWrite := service.PromptFolderSummary(principal, 2, 12)
	if !canRead {
		return ""
	}
	effectiveWrite := !readOnly && !crewAskOnly && project.BrainMode() == "write" && canWrite
	modeLabel := "read-only"
	writeHint := ""
	if effectiveWrite {
		modeLabel = "read & write"
		writeHint = "; save durable company knowledge there (never secrets)"
	}
	if len(folders) == 0 {
		return "- **Brain**: " + modeLabel + " (search via `brain` `action=search` or `action=entries` before guessing on company architecture, decisions, or runbooks" + writeHint + ")"
	}
	quoted := make([]string, len(folders))
	for i, f := range folders {
		quoted[i] = "`" + f + "`"
	}
	folderList := strings.Join(quoted, ", ")
	if total > len(folders) {
		folderList += fmt.Sprintf(" (+%d more)", total-len(folders))
	}
	return "- **Brain**: " + modeLabel + " — folders: " + folderList + " (search via `brain` `action=search` or `action=entries` before guessing on company architecture, decisions, or runbooks" + writeHint + ")"
}

func connectedGoogleGrants(conn services.GmailConnection) []string {
	grants := []string{}
	gmailRead := conn.AllowReadAccess && services.GoogleScopesGrant(conn.Scopes, services.GmailReadonlyScope)
	gmailWrite := conn.AllowAgentWriteAccess && services.GoogleScopesGrant(conn.Scopes, services.GmailComposeScope)
	switch {
	case gmailRead && gmailWrite:
		grants = append(grants, "Gmail read/compose")
	case gmailRead:
		grants = append(grants, "Gmail read")
	case gmailWrite:
		grants = append(grants, "Gmail compose")
	}
	seen := map[string]bool{}
	for _, g := range conn.Services {
		scope, display, ok := services.GoogleServiceScopeURI(g.Service, g.Write)
		if !ok || !services.GoogleScopesGrant(conn.Scopes, scope) {
			continue
		}
		name := firstNonBlank(strings.TrimSpace(display), strings.TrimSpace(g.Service))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		mode := "read"
		if g.Write {
			mode = "read/write"
		}
		grants = append(grants, name+" "+mode)
	}
	return grants
}
