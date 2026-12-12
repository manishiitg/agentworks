package server

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gorilla/mux"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/cmd/server/services"
)

type personalGoogleAccountRow struct {
	personalConnectionPermissions
	ID            string                  `json:"id"`
	Owner         string                  `json:"owner"`
	Label         string                  `json:"label"`
	Selected      bool                    `json:"selected"`
	ChatSelected  bool                    `json:"chat_selected,omitempty"`
	DefaultForAll bool                    `json:"default_for_all,omitempty"`
	Connected     bool                    `json:"connected"`
	Mine          bool                    `json:"mine"`
	Google        GmailConnectionResponse `json:"google"`
}

// The website and Builder/MCP use the same saved records and operations.
func (api *StreamingAPI) personalGoogleOperation(r *http.Request, workspace string, args map[string]interface{}) (any, error) {
	action, _ := args["action"].(string)
	sessionID, _ := args["session_id"].(string)
	if scopeArg, _ := args["scope"].(string); scopeArg == "chat" {
		if action != "attach" && action != "detach" {
			return nil, fmt.Errorf("Choose attach or detach to pick this chat's Google account.")
		}
		id, _ := args["connection_id"].(string)
		return api.setChatGoogleAccount(r, sessionID, id, action == "attach")
	}
	if action != "detach" && action != "set_default" && action != "use_default" && action != "project_off" && action != "project_on" {
		if err := personalAccountManagementScope(r, workspace, action == "connect"); err != nil {
			return nil, err
		}
	}
	svc, err := ensureGmailService()
	if err != nil {
		return nil, err
	}
	actor := personalConnectionActor(r.Context())
	id, _ := args["connection_id"].(string)
	switch action {
	case "list_saved":
		accounts := []personalGoogleAccountRow{}
		scope := gmailToolScope(workspace)
		scope.UserID = actor
		scope.Workspace = personalConnectionItemRoot(actor, workspace)
		defaultConn, hasDefault := svc.PersonalDefaultFor(actor)
		activePersonal, personalSource, hasActivePersonal := svc.ResolvePersonalProjectAccount(actor, scope.Workspace)
		projectOff := workspace != "" && personalSource == "off"
		projectOverride := workspace != "" && personalSource == "override"
		chatID := ""
		if sessionID = strings.TrimSpace(sessionID); sessionID != "" {
			if _, cid, found := chatGoogleConnectionFor(r.Context(), productWorkspaceUserID(r.Context()), sessionID); found && cid != "" {
				chatID = cid
			}
		}
		for _, c := range svc.ListConnections() {
			explicitSelected := workspace != "" && c.UsableFrom(scope)
			isMine := c.OwnerID == actor
			if c.IsPrivate() && !isMine && !explicitSelected || !c.IsPrivate() && (workspace != "" || !currentUserIsAdmin(r)) {
				continue
			}
			selected := explicitSelected
			if workspace != "" && c.Personal && isMine {
				selected = hasActivePersonal && activePersonal.ID == c.ID
			}
			conn := projectGmailConnection(r, svc, c, svc.GetConfig().DefaultConnectionID)
			permissions := personalConnectionAccess(r, c.OwnerID, workspace, selected, "Google", "Connections")
			if !c.IsPrivate() {
				permissions.CanManage, permissions.CanReconnect = conn.CanManage, conn.CanReconnect
			}
			accounts = append(accounts, personalGoogleAccountRow{
				personalConnectionPermissions: permissions,
				ID:                            c.ID,
				Owner:                         c.OwnerID,
				Label:                         conn.Email,
				Selected:                      selected,
				ChatSelected:                  isMine && chatID != "" && c.ID == chatID,
				DefaultForAll:                 c.Personal && isMine && hasDefault && c.ID == defaultConn.ID,
				Connected:                     conn.Auth.Authenticated,
				Mine:                          isMine,
				Google:                        conn,
			})
		}
		result := map[string]any{
			"accounts":         accounts,
			"can_connect":      personalAccountManagementScope(r, workspace, true) == nil,
			"notice":           googleAccountSharingNotice,
			"project_off":      projectOff,
			"project_override": projectOverride,
		}
		if hasDefault {
			result["default_connection_id"] = defaultConn.ID
		}
		if chatID != "" {
			for _, acct := range accounts {
				if acct.ChatSelected {
					result["chat_connection_id"] = chatID
					break
				}
			}
		}
		// Which Google account this item actually uses for its Google apps, so the screen can say so
		// even when the answer is the company default and no personal account is attached here.
		if workspace != "" {
			if effective, scopeErr := svc.ConnectionForScope("", scope); scopeErr == nil {
				if conn := projectGmailConnection(r, svc, effective, svc.GetConfig().DefaultConnectionID); conn.Auth.Authenticated {
					result["in_use"] = map[string]any{"id": effective.ID, "email": conn.Email, "company_default": !effective.IsPrivate()}
				}
			}
		}

		return result, nil
	case "attach", "detach":
		if err := selectGoogleAccount(r, id, workspace, action == "attach"); err != nil {
			return nil, err
		}
		return map[string]any{"selected": action == "attach", "notice": googleAccountSharingNotice}, nil
	case "set_default":
		if actor == "" || !canManagePersonalConnection(r, actor) {
			return nil, fmt.Errorf("Sign in to manage your Google accounts.")
		}
		if err := svc.SetPersonalDefault(r.Context(), actor, id); err != nil {
			return nil, err
		}
		return map[string]any{"default_connection_id": id, "message": "This Google account is now your default across all projects."}, nil
	case "use_default":
		if actor == "" || !canManagePersonalConnection(r, actor) {
			return nil, fmt.Errorf("Sign in to manage your Google accounts.")
		}
		root := personalConnectionItemRoot(actor, workspace)
		if err := svc.ResetPersonalProjectToDefault(r.Context(), actor, root); err != nil {
			return nil, err
		}
		return map[string]any{"project_override": false, "project_off": false, "message": "This project now follows your all-projects default Google account."}, nil
	case "project_off", "project_on":
		if actor == "" || !canManagePersonalConnection(r, actor) {
			return nil, fmt.Errorf("Sign in to manage your Google accounts.")
		}
		root := personalConnectionItemRoot(actor, workspace)
		off := action == "project_off"
		if err := svc.SetPersonalProjectOff(r.Context(), actor, root, off); err != nil {
			return nil, err
		}
		msg := "Google apps are back on in this project."
		if off {
			msg = "Google apps are turned off in this project. Your other projects keep your default."
		}
		return map[string]any{"project_off": off, "message": msg}, nil
	case "connect":
		var input struct {
			GoogleAppConnectRequest
			ClientName string `json:"client_name"`
		}
		raw, _ := json.Marshal(args)
		if err := json.Unmarshal(raw, &input); err != nil {
			return nil, fmt.Errorf("Choose the Google services to connect.")
		}
		// One-click sign-in (#7349): every Google app on, with full access (Gmail reads, drafts and sends; the
		// others read and edit). Choose access… sends its own list instead.
		if everything, _ := args["everything"].(bool); everything {
			on := true
			input.Services, input.AllowReadAccess, input.AllowAgentWriteAccess = services.AllGoogleServiceGrants(), &on, &on
			names := make([]string, 0, len(input.Services))
			for _, grant := range input.Services {
				names = append(names, grant.Service)
			}
			log.Printf("[GOOGLE_ACCOUNTS] event=one_click_connect actor=%s workspace=%q services=%s gmail=send company_app=%t", actor, workspace, strings.Join(names, ","), input.ClientName == "")
		}
		if input.ClientName == "" {
			clientID, clientSecret, ok := platformGoogleApp()
			if !ok {
				return nil, fmt.Errorf("Ask an administrator to set up Google sign-in, or choose your own Google app in your project's Vault panel or in chat.")
			}
			if _, err := services.EnsurePlatformOAuthClient(r.Context(), clientID, clientSecret); err != nil {
				return nil, err
			}
			input.ClientName = services.PlatformGoogleClientName
		}
		// Never accept credential paths, owner, or product selections from the body.
		// New personal connections become the owner's all-projects default automatically
		// once signed in (#7447) — never silently attaching to a shared project for teammates.
		if root := personalConnectionItemRoot(actor, workspace); root != "" && svc.IsPersonalProjectOff(actor, root) {
			_ = svc.SetPersonalProjectOff(r.Context(), actor, root, false)
		}
		create := services.GmailConnectionInput{Personal: true, OwnerID: actor, DisplayName: googleAppDisplayName(input.DisplayName), ClientName: input.ClientName, AllowReadAccess: input.AllowReadAccess, AllowAgentWriteAccess: input.AllowAgentWriteAccess, Services: input.Services, ServicesSet: true}
		conn, err := svc.CreateOrReusePersonalGooglePending(r.Context(), create)
		if err != nil {
			return nil, err
		}
		id = conn.ID
	case "disconnect", "reconnect", "set_inbox_account":
	default:
		return nil, fmt.Errorf("Choose list_saved, connect, attach, detach, set_default, use_default, project_off, project_on, reconnect, disconnect or set_inbox_account.")
	}
	c, ok := svc.GetConnection(id)
	if !ok || !canManageGoogleAccount(r, c) {
		return nil, fmt.Errorf("Ask the account owner to manage this connection in your project's Vault panel or in chat.")
	}
	if action == "set_inbox_account" {
		if IsLocalMode() {
			return nil, fmt.Errorf("Personal Gmail Watchers are available on server deployments")
		}
		if !c.Personal || c.OwnerID != actor {
			log.Printf("[GOOGLE_ACCOUNTS] actor=%q connection=%s account_owner=%q personal=%t claims_present=%t reason=inbox_owner_mismatch", actor, id, c.OwnerID, c.Personal, GetUserFromContext(r.Context()) != nil)
			return nil, fmt.Errorf("Choose a Gmail account you own. Ask me to list your saved accounts, or choose one in your project's Vault panel or in chat.")
		}
		status, _ := svc.AuthStatusForConnectionBlocking(r.Context(), c.ID)
		if !status.Authenticated || !services.GoogleScopesGrant(status.Scopes, services.GmailReadonlyScope) {
			return nil, fmt.Errorf("Use Change access to allow Gmail reading and complete Google sign-in first")
		}
		if err := svc.SetAgentInboxAccount(r.Context(), actor, id); err != nil {
			return nil, err
		}
		log.Printf("[GOOGLE_ACCOUNTS] actor=%s connection=%s reason=select_personal_gmail_watcher_account", actor, id)
		return map[string]any{"message": "This Gmail account is selected for your personal Gmail Watchers. Watchers run only when you enable them."}, nil
	}
	if action == "disconnect" {
		if err := svc.DeleteConnection(r.Context(), id); err != nil {
			return nil, err
		}
		log.Printf("[GOOGLE_ACCOUNTS] actor=%s connection=%s reason=disconnect_everywhere", actor, id)
		return map[string]any{"message": "Google account disconnected everywhere."}, nil
	}
	if c.IsPrivate() && c.OwnerID != actor {
		return nil, fmt.Errorf("Only the account owner can sign in again. Ask them to reconnect in your project's Vault panel or in chat.")
	}
	if action == "reconnect" {
		var update GoogleAppConnectRequest
		raw, _ := json.Marshal(args)
		if err := json.Unmarshal(raw, &update); err != nil {
			return nil, err
		}
		_, servicesSet := args["services"]
		c, err = svc.UpdateConnection(r.Context(), id, services.GmailConnectionInput{AllowReadAccess: update.AllowReadAccess, AllowAgentWriteAccess: update.AllowAgentWriteAccess, Services: update.Services, ServicesSet: servicesSet})
		if err != nil {
			return nil, err
		}
	}
	// Reuse the existing OAuth path, including local callbacks and client rotation.
	authRequest := r.Clone(r.Context())
	authRequest = mux.SetURLVars(authRequest, map[string]string{"id": c.ID})
	rec := httptest.NewRecorder()
	startGmailOAuthHandler(api)(rec, authRequest)
	if rec.Code != http.StatusOK {
		return nil, fmt.Errorf("%s", strings.TrimSpace(rec.Body.String()))
	}
	var started GmailOAuthStartResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		return nil, err
	}
	auth := started.AuthURL
	log.Printf("[GOOGLE_ACCOUNTS] actor=%s connection=%s reason=%s", actor, id, action)
	return map[string]any{"connection_id": c.ID, "auth_url": auth, "next": "Finish signing in with Google, then come back to this chat or your project's Vault panel. Use here adds this account to an item.", "notice": googleAccountSharingNotice}, nil
}

func (api *StreamingAPI) handlePersonalGoogleAccounts(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}
	args := map[string]interface{}{"action": "list_saved"}
	workspace := r.URL.Query().Get("workspace_path")
	if session := strings.TrimSpace(r.URL.Query().Get("session_id")); session != "" {
		args["session_id"] = session
	}
	if r.Method == http.MethodPost {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&args) != nil {
			writeAgentProfileError(w, 400, "Choose a Google account and action.")
			return
		}
		workspace, _ = args["workspace_path"].(string)
	}
	result, err := api.personalGoogleOperation(r, workspace, args)
	if err != nil {
		writeAgentProfileError(w, 403, err.Error())
		return
	}
	writeAgentProfileJSON(w, 200, result)
}

func (api *StreamingAPI) registerPersonalGoogleAccountTool(reg definitionToolRegistrar, workspace, sessionID string) error {
	return reg.RegisterCustomTool("manage_google_account",
		"Manage personal Google accounts saved in your Vault. Connect once and your default Google account works across all your projects automatically; each project uses at most one at a time, and one chat can use another of your own (attach/detach with scope chat: only on turns you type in this chat; schedules and Watchers keep the project's). list_saved shows reusable accounts, your all-projects default, and what is used here. connect saves your account and returns a Google sign-in link. attach/detach selects one account for this project (or for this chat with scope chat) or turns it off here; set_default makes an account your default across all projects; use_default resets this project to your all-projects default; project_off/project_on turns personal Google off or back on for just this project; disconnect removes it everywhere; reconnect signs in again and can update permissions. On servers, set_inbox_account selects one of your own connected Gmail accounts with read access for personal Gmail Watchers. Company accounts stay administrator-managed. "+googleAccountSharingNotice,
		map[string]interface{}{"type": "object", "properties": map[string]interface{}{
			"action":                   map[string]interface{}{"type": "string", "enum": []string{"list_saved", "connect", "attach", "detach", "set_default", "use_default", "project_off", "project_on", "disconnect", "reconnect", "set_inbox_account"}},
			"connection_id":            map[string]interface{}{"type": "string"},
			"scope":                    map[string]interface{}{"type": "string", "enum": []string{"project", "chat"}, "description": "attach/detach only: project (default) or chat, for this chat only."},
			"client_name":              map[string]interface{}{"type": "string", "description": "Optional saved Google sign-in app; omit to use the company app."},
			"everything":               map[string]interface{}{"type": "boolean", "description": "connect only: one-click sign-in with every Google app on (Gmail reads, drafts and sends; Drive, Docs, Sheets, Slides and Calendar read and edit). Use it when the person just wants their Google connected; it overrides services and the Gmail switches."},
			"allow_read_access":        map[string]interface{}{"type": "boolean"},
			"allow_agent_write_access": map[string]interface{}{"type": "boolean"},
			"services":                 map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "object", "properties": map[string]interface{}{"service": map[string]interface{}{"type": "string", "enum": []string{"drive", "sheets", "docs", "slides", "calendar"}}, "write": map[string]interface{}{"type": "boolean"}}, "required": []string{"service"}}},
		}, "required": []string{"action"}}, func(ctx context.Context, args map[string]interface{}) (string, error) {
			target := "/"
			if action, _ := args["action"].(string); action == "connect" || action == "reconnect" {
				target = strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_URL")), "/")
				if target == "" {
					return "", fmt.Errorf("Open your project's Vault panel on the website to finish Google sign-in.")
				}
			}
			// The chat is always the one this tool runs in, never one named in the arguments.
			delete(args, "session_id")
			if strings.TrimSpace(sessionID) != "" {
				args["session_id"] = sessionID
			}
			req := httptest.NewRequest(http.MethodPost, target, nil).WithContext(ctx)
			result, err := api.personalGoogleOperation(req, workspace, args)
			if err != nil {
				return "", err
			}
			raw, err := json.Marshal(result)
			return string(raw), err
		}, "gmail_connection_management")
}
