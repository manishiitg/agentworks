package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/workspace/localfiles"
)

// Crew owners share the project's saved laptop connection and folder grants.
// A person's MCP connection acts as that person; product, device-only, Brain and
// attached-agent credentials do not become a personal laptop connection.
func personalLaptopSettingsClaims(c *UserClaims) bool {
	if c == nil || c.UserID == "" || c.Scope != "" || c.ExecutionPrincipal != nil || c.BotRouteGrant != "" || !userAccessForClaims(c).CanEdit {
		return false
	}
	if websiteDeviceClaims(c) {
		return true
	}
	t := c.AccessToken
	deviceOnly := t != nil && len(t.Scopes) == 1 && t.Scopes[0] == "devices:connect"
	return t != nil && t.ProjectKind == "" && t.ProjectIdentity == "" && t.BoundAgentID == "" && t.BoundAgentName == "" && t.KnowledgebaseIdentityID == "" && !deviceOnly && c.Provider != "bot_route" && c.Provider != "bot_owner" && c.Provider != slackDMProvider
}

// Capture the same tool callback used by the website, with an MCP-request
// owner check instead of a website chat-turn check. No synthetic chat is made.
type laptopToolCallRegistrar struct {
	name    string
	execute func(context.Context, map[string]interface{}) (string, error)
	timeout time.Duration
}

func (c *laptopToolCallRegistrar) RegisterCustomTool(name, description string, schema map[string]interface{}, execute func(context.Context, map[string]interface{}) (string, error), category string) error {
	return c.RegisterCustomToolWithTimeout(name, description, schema, execute, 180*time.Second, category)
}
func (c *laptopToolCallRegistrar) RegisterCustomToolWithTimeout(name, _ string, _ map[string]interface{}, execute func(context.Context, map[string]interface{}) (string, error), timeout time.Duration, _ string) error {
	if name == c.name {
		c.execute, c.timeout = execute, timeout
	}
	return nil
}

func (api *StreamingAPI) externalLaptopToolCall(w http.ResponseWriter, r *http.Request, name string, args map[string]any) {
	c := GetUserFromContext(r.Context())
	if !personalLaptopSettingsClaims(c) {
		log.Printf("[CREW_LAPTOP] event=tool_refused tool=%s actor=%s reason=not_personal_builder", name, logUsernameForUserID(GetUserIDFromContext(r.Context())))
		externalError(w, 403, "forbidden", "Use your own Builder connection and choose laptop folders with manage_laptop_access first.")
		return
	}
	root, ok := api.externalLaptopRoot(w, r, args)
	if !ok {
		return
	}
	settings, err := readLaptopSettings(c.UserID, root)
	if err != nil || settings.DeviceID == "" || len(settings.Folders) == 0 {
		log.Printf("[CREW_LAPTOP] event=tool_refused tool=%s crew=%q actor=%s device=%q folders=%d reason=laptop_unavailable", name, root, logUsernameForUserID(c.UserID), settings.DeviceID, len(settings.Folders))
		externalError(w, 400, "laptop_unavailable", "Choose your computer and folders with manage_laptop_access, or connect a computer in the project's Local laptop panel or in chat and select it in the project’s Local laptop panel.")
		return
	}
	check := func(ctx context.Context) (*UserClaims, error) {
		if !personalLaptopSettingsClaims(c) || !laptopProjectAllowed(ctx, c, root) {
			return nil, fmt.Errorf("Laptop tools require your project and your own connected computer")
		}
		identity := accesstokens.Token{UserID: c.UserID, Username: c.Username, Email: c.Email, Provider: c.Provider}
		live, err := accessTokenClaims(identity)
		if err != nil || !userAccessForClaims(live).CanEdit {
			return nil, fmt.Errorf("Your account no longer has Builder access")
		}
		current, err := readLaptopSettings(c.UserID, root)
		if err != nil || current.DeviceID != settings.DeviceID || len(current.Folders) == 0 {
			return nil, fmt.Errorf("Laptop access was removed from this project")
		}
		return c, nil
	}
	if _, err := check(r.Context()); err != nil {
		log.Printf("[CREW_LAPTOP] event=tool_refused tool=%s crew=%q actor=%s device=%q reason=check_failed err=%v", name, root, logUsernameForUserID(c.UserID), settings.DeviceID, err)
		externalError(w, 403, "forbidden", err.Error())
		return
	}
	registrar := &laptopToolCallRegistrar{name: name}
	if err := api.registerGrantedLaptopTools(registrar, newProductToolGate(nil), "", root, settings, check); err != nil {
		log.Printf("[CREW_LAPTOP] event=tool_failed tool=%s crew=%q actor=%s device=%q reason=register_failed err=%v", name, root, logUsernameForUserID(c.UserID), settings.DeviceID, err)
		externalError(w, 500, "tool_unavailable", "Laptop tool could not be prepared.")
		return
	}
	if registrar.execute == nil {
		log.Printf("[CREW_LAPTOP] event=tool_refused tool=%s crew=%q actor=%s device=%q commands=%t reason=commands_not_allowed", name, root, logUsernameForUserID(c.UserID), settings.DeviceID, settings.Commands)
		externalError(w, 403, "folder_access", "Commands need the Run terminal commands switch on and a Read & write folder. Change them with manage_laptop_access or in project settings.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), registrar.timeout)
	defer cancel()
	result, err := registrar.execute(ctx, args)
	if err != nil {
		log.Printf("[CREW_LAPTOP] event=tool_failed tool=%s crew=%q actor=%s device=%q err=%v", name, root, logUsernameForUserID(c.UserID), settings.DeviceID, err)
		externalError(w, 400, "laptop_operation_failed", err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, result)
}

// MCP settings may browse names and validate choices, never dispatch file or
// command operations. Those retain the live interactive-turn checks.
func (api *StreamingAPI) laptopSettingsDeviceCall(ctx context.Context, c *UserClaims, device string, request localfiles.Request) (localfiles.Response, error) {
	if !personalLaptopSettingsClaims(c) || request.Operation != "browse_folders" && request.Operation != "validate_folders" {
		return localfiles.Response{}, fmt.Errorf("Use your own Builder connection to choose laptop folders")
	}
	return api.localDeviceCallForOwner(ctx, c, device, request)
}

// The laptop tools that act on files or run commands, as opposed to manage_laptop_access which only chooses folders.
func isExternalLaptopFileTool(name string) bool {
	switch name {
	case "execute_local_shell_command", "copy_local_file_to_project", "list_local_files", "write_local_file":
		return true
	}
	return false
}

func externalLaptopAccessDefinition(register func(string, string, bool, bool, map[string]any, ...string)) {
	add := func(name, description string, mutation, workflow bool, properties map[string]any, required ...string) {
		properties["workspace_id"] = externalString("Project workspace_id from workspace action=list. Pass workspace_id or crew_id, exactly one. Only action=devices may omit both.")
		properties["crew_id"] = externalString("Project ID, the same project as workspace_id; pass one of them.")
		register(name, description, mutation, workflow, properties, required...)
	}
	add("manage_laptop_access", "Manage the shared laptop connection and folders of a project you own. get returns the saved access and setup steps; devices with no project lists your own connected computers and setup steps; with a project it also includes that project's selected computer; browse lists folder names; set saves the complete folder selection with Read or Read & write; remove disconnects the project. Uses the same settings as the project's Local laptop panel. Install and sign in to AgentWorks on that computer once, then keep it running. Folders cover files (terminal action=local_files, terminal action=local_copy, and terminal action=local_write for Read & write); commands (terminal action=local_execute) need the separate commands switch.", true, false, map[string]any{
		"action":       map[string]any{"type": "string", "enum": []any{"get", "devices", "browse", "set", "remove"}},
		"workspace_id": externalString("Your project's stable workspace_id from workspace action=list."),
		"device_id":    externalString("Your connected computer from action=devices; required for browse or set with folders."),
		"path":         externalString("Folder to browse on your computer; omit to start from its home folder."),
		"commands":     map[string]any{"type": "boolean", "description": "Allow terminal commands (terminal action=local_execute) on the computer. Folder access covers files only. Needs a Read & write folder to run. Omit to keep the saved choice."},
		"folders": map[string]any{"type": "array", "maxItems": 32, "description": "The complete selection for this project. Omitted previous folders lose access. Read permits listing and copying files into the project; write also permits terminal action=local_write (files only; commands are the separate commands switch).", "items": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"id":     externalString("Keep the saved folder id when changing its access; omit for a new folder."),
			"path":   externalString("Absolute local folder path returned by browse."),
			"access": map[string]any{"type": "string", "enum": []any{"read", "write"}},
		}, "required": []any{"path", "access"}}},
	}, "action")
	add("execute_local_shell_command", "Run a command on the connected laptop for a project you own. Requires commands turned on and a Read & write folder saved by manage_laptop_access. Commands start in that folder and run under your computer's existing permissions. Normal project shell stays on the server; server environment and secrets are never forwarded. A timed-out/disconnected call may have run: do not retry it blindly.", true, false, map[string]any{
		"workspace_id": externalString("Your project's workspace_id from workspace action=list."), "folder": externalString("Granted folder ID from manage_laptop_access action=get; optional when only one is granted."), "command": externalString("Command to run on your laptop."), "timeout": externalInteger(1, 300),
	}, "command")
	add("list_local_files", "List one folder on the connected laptop for a project you own, using a granted Read or Read & write folder. path is relative to that folder; omit it for the folder itself. One level, in name order, a page at a time (200 by default; the reply gives total, truncated and next_offset); find a file in a big folder with query. An error is not an empty folder.", true, false, map[string]any{
		"workspace_id": externalString("Your project's workspace_id from workspace action=list."), "folder": externalString("Granted folder ID from manage_laptop_access action=get; optional when only one is granted."), "path": externalString("Folder inside the granted folder; omit for the folder itself."),
		"query": externalString("Only names containing this text (not case-sensitive), for finding a file in a big folder."),
		"limit": map[string]any{"type": "integer", "description": "Entries per page; default 200, at most 1000."}, "offset": map[string]any{"type": "integer", "description": "Where the page starts, from next_offset of the previous page."},
	})
	add("write_local_file", "Create or replace one text file in a Read & write folder on the connected laptop for a project you own. Replaces the whole file; text only, at most 11 MiB.", true, false, map[string]any{
		"workspace_id": externalString("Your project's workspace_id from workspace action=list."), "folder": externalString("Granted folder ID from manage_laptop_access action=get; optional when only one is writable."), "path": externalString("File path relative to the granted folder."), "content": externalString("The complete new text of the file."),
	}, "path", "content")
	add("copy_local_file_to_project", "Copy one local file into a project you own, using your granted Read or Read & write folder. local_path is relative to that laptop folder; project_path is relative to the project on the server. Text or binary, at most 11 MiB; bytes go directly to the normal guarded project writer. Replaces the destination; no sync or server-to-laptop copy. File content is not returned through the model.", true, false, map[string]any{
		"workspace_id": externalString("Your project's workspace_id from workspace action=list."), "folder": externalString("Granted folder ID from manage_laptop_access action=get; optional when only one is granted."), "local_path": externalString("File relative to the granted laptop folder."), "project_path": externalString("Editable destination relative to this project."),
	}, "local_path", "project_path")
}

func (api *StreamingAPI) externalLaptopAccessCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	c := GetUserFromContext(r.Context())
	if !personalLaptopSettingsClaims(c) {
		externalError(w, 403, "forbidden", "Use your own Builder connection to manage laptop access, or connect a computer in the project's Local laptop panel or in chat and select it in the project’s Local laptop panel.")
		return
	}
	if externalArg(args, "action") == "devices" && externalArg(args, "workspace_id") == "" && externalArg(args, "crew_id") == "" {
		w.Header().Set("Cache-Control", "no-store")
		externalJSON(w, api.personalLaptopConnections(c))
		return
	}
	root, ok := api.externalLaptopRoot(w, r, args)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.laptopAccessAction(w, r, c, root, args)
}

// laptopSetupSteps are the commands to put the AgentWorks program on a computer and connect it, built from this server's own
// public address; shown only while no computer is connected, so a chat can walk the person through first-time setup.
func laptopSetupSteps(noneConnected bool) map[string]any {
	base := strings.TrimRight(effectiveShareBaseURL(), "/")
	if !noneConnected || base == "" {
		return nil
	}
	return map[string]any{
		"mac_or_linux_install": "curl -fsSL '" + base + "/api/downloads/cli/install-agentworks.sh' | sh -s -- --server '" + base + "' --no-login",
		"windows_install":      "& ([scriptblock]::Create((Invoke-RestMethod '" + base + "/api/downloads/cli/install-agentworks.ps1'))) -Server '" + base + "' -NoLogin",
		"connect":              "agentworks start --server '" + base + "'",
		"steps":                "Run the install command in a terminal on that computer, then the connect command and sign in with the same account in the browser window it opens. Leave it running; then call devices again.",
	}
}

// laptopAccessAction runs one manage_laptop_access action for the project at root as the person c. The MCP tool and the project chat
// tool share it, so both apply the same owner-only checks and the same saved settings.
func (api *StreamingAPI) laptopAccessAction(w http.ResponseWriter, r *http.Request, c *UserClaims, root string, args map[string]any) {
	switch externalArg(args, "action") {
	case "devices":
		devices := api.localDeviceListForOwner(c)
		externalJSON(w, map[string]any{"devices": devices, "setup": laptopSetupSteps(len(devices) == 0), "next": "Choose your computer, browse its folders, then save Read or Read & write access. If none is connected, open the project's Local laptop panel for the download and sign-in steps. Install once on that computer, sign in and keep AgentWorks running (agentworks start for CLI users). The same app also connects AgentBridge."})
	case "get":
		settings, err := readLaptopSettings(c.UserID, root)
		if err != nil {
			externalError(w, 500, "settings_unavailable", "Laptop settings could not be read.")
			return
		}
		externalJSON(w, map[string]any{"settings": settings, "next": "Use devices, browse and set to choose laptop folders. For the first connection, open the project's Local laptop panel for the download/sign-in steps. Install once on that computer and keep AgentWorks running (agentworks start for CLI users); no folder is granted automatically. Normal project work stays on the server. Each folder is Read (list and copy files into the project) or Read & write (also write files). Terminal commands are a separate switch (commands) and also need a Read & write folder; they run under your computer's existing permissions."})
	case "browse":
		ctx, cancel := contextWithLaptopTimeout(r)
		defer cancel()
		response, err := api.laptopSettingsDeviceCall(ctx, c, externalArg(args, "device_id"), localfiles.Request{CrewID: root, Operation: "browse_folders", Path: externalArg(args, "path")})
		if err != nil {
			externalError(w, 400, "folder_unavailable", err.Error())
			return
		}
		externalJSON(w, response.Directory)
	case "set", "remove":
		settings := crewLaptopSettings{Folders: []localfiles.FolderSelection{}}
		if externalArg(args, "action") == "set" {
			if _, present := args["folders"]; !present || remarshalExternalArgs(args["folders"], &settings.Folders) != nil {
				externalError(w, 400, "invalid_arguments", "Send the complete folders selection, including an empty list to remove all folder access.")
				return
			}
			settings.DeviceID = externalArg(args, "device_id")
			if value, present := args["commands"].(bool); present {
				settings.Commands = value
			} else if previous, err := readLaptopSettings(c.UserID, root); err == nil {
				settings.Commands = previous.Commands
			}
		}
		data, _ := json.Marshal(settings)
		request := r.Clone(r.Context())
		request.Method = http.MethodPut
		request.Body = io.NopCloser(bytes.NewReader(data))
		request.ContentLength = int64(len(data))
		api.serveCrewLaptopSettings(w, request, root)
	default:
		externalError(w, 400, "invalid_arguments", "Choose get, devices, browse, set or remove.")
	}
}
