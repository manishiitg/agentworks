package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/sessiontransfer"
)

// A native conversation is an explicit choice for this exact folder and account.
// Claude/Codex open independent copies; Cursor explicitly continues the original CLI conversation.
func (api *StreamingAPI) resumeLocalProjectSession(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID  string `json:"project_id"`
		ID         string `json:"id"`
		RecentOnly bool   `json:"recent_only"`
		// From: another folder on this Mac whose chat to bring in, instead of the project's own (#6258).
		From string `json:"from"`
		// ClaudeDir: another Claude folder to read Claude chats from, such as a second login's (#7241).
		ClaudeDir string `json:"claude_dir"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxAgentProfileRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || input.ID == "" {
		externalError(w, 400, "invalid_request", "Choose a conversation from this folder's session list.")
		return
	}
	crew, roots, ok := api.localProjectAccessFor(w, r, input.ProjectID, true, strings.TrimSpace(input.From) != "")
	if !ok {
		return
	}
	if r, ok = withClaudeChatsDir(w, r, input.ProjectID, input.ClaudeDir); !ok {
		return
	}
	folder, ok := chatImportFolder(w, r, input.ProjectID, roots.Files, input.From)
	if !ok {
		return
	}
	sessions, _, err := api.chatImportSessions(r, crew, roots, folder)
	if err != nil {
		externalError(w, 503, "sessions_unavailable", "Your local conversations could not be checked. Try again.")
		return
	}
	var selected *localProjectNativeSession
	for i := range sessions {
		if sessions[i].ID == input.ID {
			selected = &sessions[i]
			break
		}
	}
	if selected == nil {
		externalError(w, 404, "session_unavailable", "This session is no longer available on this computer. Refresh the session list.")
		return
	}

	result, _, status, errCode, errMsg := api.importLocalNativeSession(r, crew, roots, input.ProjectID, folder, *selected, input.RecentOnly)
	if status != http.StatusOK {
		if status >= 500 && errCode == "" {
			externalFailure(w, fmt.Errorf("%s", errMsg))
		} else {
			externalError(w, status, errCode, errMsg)
		}
		return
	}
	writeAgentProfileJSON(w, 200, result)
}

// importLocalNativeSession imports a single discovered CLI conversation (Claude Code, Codex, or Cursor) into an owned
// project on this machine. Shared by single-chat import (resumeLocalProjectSession) and 1-click batch machine import
// (#8767). Idempotent: when the deterministic import tab already has saved history, it returns alreadyImported=true
// without overwriting subsequent history or account choices.
func (api *StreamingAPI) importLocalNativeSession(
	r *http.Request,
	crew crewProjectBinding,
	roots crewroot.Roots,
	projectID, folder string,
	selected localProjectNativeSession,
	recentOnly bool,
) (map[string]any, bool, int, string, string) {
	key := projectID + codeChatSideMarker + "import-" + selected.ID
	if recentOnly {
		key += "-recent"
	}
	profile, err := api.agentProfiles.Resolve("work", 0, roots.Owner)
	if err != nil {
		return nil, false, http.StatusInternalServerError, "", err.Error()
	}
	applyCrewNativeToolPolicy(&profile, crewProjectOwnedByCaller(roots.Owner, crew.Binding.WorkspacePath), crew.Binding.ProjectNativeAgentTools)
	mode := crewCLIMode(!crewProjectOwnedByCaller(roots.Owner, crew.Binding.WorkspacePath))
	engine, model := "", ""
	for _, option := range profile.Runtime.ProviderOptions {
		if option.Provider == selected.Provider {
			engine, model = option.ID, option.ModelID
			break
		}
	}
	if engine == "" || model == "" {
		return nil, false, 422, "provider_unavailable", "This agent is unavailable here. Choose an available account in the model menu in the message box."
	}
	// Use the current admitted model for that provider; the old model may no
	// longer exist. The copied conversation keeps its original account.
	query := QueryRequest{Provider: selected.Provider, ModelID: model, ConnectionID: selected.Source.ConnectionID}
	if err := constrainProductChatModel(r.Context(), &query); err != nil {
		return nil, false, 422, "model_unavailable", err.Error()
	}
	model = query.ModelID
	request := r.Clone(r.Context())
	request.Header = r.Header.Clone()
	request.Header.Del("X-Session-ID")
	request.Header.Del("X-Conversation-Continuation")
	store := defaultProductConversationRegistryStore()
	// Import keys are deterministic and may be reopened after a person renamed
	// the tab. Only an initial automatic name gets generated-name provenance.
	identity, err := store.agentIdentity(r.Context(), roots.Owner, "work", key)
	if err != nil {
		return nil, false, http.StatusInternalServerError, "", err.Error()
	}
	name := selected.Title
	if identity.Name != "" {
		name = ""
	}
	request = request.WithContext(context.WithValue(request.Context(), generatedCallerTabNameKey{}, true))
	conversation, err := api.resolveAgentProfileConversation(request, profile, key, name)
	if err != nil {
		return nil, false, 422, "chat_unavailable", err.Error()
	}
	path, _ := workProjectChatHistoryConversationPath(roots.Owner, crew.Binding.WorkspacePath, conversation.SessionID, time.Now())
	if path == "" {
		return nil, false, 500, "chat_unavailable", "Could not save this private chat."
	}
	// Once adopted, reopening only selects the tab; it never overwrites its
	// subsequent history, account choice or an agent running in it.
	alreadyImported := false
	if _, found, err := FindChatHistoryConversationPathForSession(roots.Owner, conversation.SessionID, crew.Binding.WorkspacePath); err != nil {
		return nil, false, http.StatusInternalServerError, "", err.Error()
	} else if found {
		alreadyImported = true
	} else {
		if !recentOnly {
			if reason := localNativeCopyUnavailable(selected, roots.Private); reason != "" {
				log.Printf("[LOCAL_PROJECT] project=%s event=continue_refused provider=%s session=%s reason=%q", roots.ID, selected.Provider, conversation.SessionID, map[bool]string{true: "cursor_cli_not_continued", false: "native_copy_unavailable"}[selected.Provider == "cursor-cli"])
				return nil, false, http.StatusUnprocessableEntity, "native_copy_unavailable", reason
			}
		}
		messages, readErr := readLocalNativeMessages(selected)
		if readErr != nil || len(messages) == 0 {
			return nil, false, 404, "session_unavailable", "This session is no longer available on this computer. Refresh the session list."
		}
		history := []llmtypes.MessageContent{}
		for _, message := range filterNativeContinuityMessagesUncapped(messages) {
			role := llmtypes.ChatMessageTypeHuman
			if message.Role == "ai" || message.Role == "assistant" {
				role = llmtypes.ChatMessageTypeAI
			}
			parts := []string{}
			for _, part := range message.Parts {
				if part.Text != "" {
					parts = append(parts, part.Text)
				}
			}
			if len(parts) > 0 {
				history = append(history, llmtypes.TextPart(role, strings.Join(parts, "\n\n")))
			}
		}
		if len(history) == 0 {
			return nil, false, 422, "empty_session", "This conversation has no saved messages to resume. Start a new chat instead."
		}
		if _, err := store.setAgentModel(r.Context(), roots.Owner, "work", key, engine, model, "", selected.Source.ConnectionID, roots.Owner); err != nil {
			return nil, false, http.StatusInternalServerError, "", err.Error()
		}
		var runtime *ChatHistoryAgentRuntime
		if recentOnly {
			// A fresh provider chat gets only the selected recent messages.
			// It must never claim to resume the original native context.
			runtime = nil
		} else {
			runtime, err = api.copyLocalNativeRuntime(r, roots, folder, conversation, selected, model)
		}
		if err != nil {
			return nil, false, 422, "resume_unavailable", err.Error()
		}
		if runtime != nil {
			runtime.WorkshopMode, runtime.AgentToolsMode = mode, normalizeAgentToolsMode(profile.Runtime.AgentTools.Mode)
		}

		data, _ := json.Marshal(map[string]any{"session_id": conversation.SessionID, "user_id": roots.Owner, "agent_mode": "multi-agent", "workspace_path": crew.Binding.WorkspacePath, "workshop_mode": mode, "title": selected.Title, "conversation_history": history, "runtime": runtime, "local_history_notice": localHistoryNotice(recentOnly), "created_at": conversation.CreatedAt, "updated_at": time.Now().UTC().Format(time.RFC3339)})
		if err := writeRawFileToWorkspace(r.Context(), path, string(data)); err != nil {
			return nil, false, http.StatusInternalServerError, "", err.Error()
		}
		if err := writeChatHistoryResumeSnapshot(r.Context(), path, data); err != nil {
			return nil, false, http.StatusInternalServerError, "", err.Error()
		}
		if err := updatePersistedChatHistoryIndex(roots.Owner, conversation.SessionID, "multi-agent", history, runtime, path, int64(len(data)), time.Now(), nil); err != nil {
			return nil, false, http.StatusInternalServerError, "", err.Error()
		}
		// The saved history is the model's context; the chat screen reads the session's journal, so copy the
		// dialogue there too or the imported tab opens empty (owner, 8 Dec).
		journal := "ok"
		if _, err := api.seedChatJournalDialogue(roots.Owner, conversation, history); err != nil {
			journal = "failed"
			log.Printf("[LOCAL_PROJECT] project=%s event=journal_failed session=%s reason=%q", roots.ID, conversation.SessionID, err)
		}
		native := ""
		if runtime != nil {
			native = runtime.ExternalSessionID
		}
		log.Printf("[LOCAL_PROJECT] project=%s journal=%s action=continue provider=%s source_native=%s native=%s session=%s account=%s recent_only=%t messages=%d other_folder=%t", roots.ID, journal, selected.Provider, selected.NativeID, native, conversation.SessionID, selected.Source.ConnectionID, recentOnly, len(history), filepath.Clean(folder) != filepath.Clean(roots.Files))
	}
	next := localHistoryNotice(recentOnly)
	return map[string]any{"conversation_key": key, "conversation_id": conversation.ConversationID, "session_id": conversation.SessionID, "provider": selected.Provider, "connection_id": selected.Source.ConnectionID, "name": selected.Title, "account": selected.Account, "engine": engine, "model_id": model, "next": next, "recent_only": recentOnly}, alreadyImported, http.StatusOK, "", ""
}

// Preview uses the same owner/account/folder admission as importing. The caller
// supplies an opaque list key, never a native path or another user's identity.
func (api *StreamingAPI) previewLocalProjectSession(w http.ResponseWriter, r *http.Request, crew crewProjectBinding, roots crewroot.Roots) {
	r, ok := withClaudeChatsDir(w, r, crew.Binding.ResourceID, r.URL.Query().Get("claude_dir"))
	if !ok {
		return
	}
	folder, ok := chatImportFolder(w, r, crew.Binding.ResourceID, roots.Files, r.URL.Query().Get("from"))
	if !ok {
		return
	}
	sessions, _, err := api.chatImportSessions(r, crew, roots, folder)
	if err != nil {
		externalError(w, 503, "sessions_unavailable", "Your local conversations could not be checked. Try again.")
		return
	}
	writeLocalProjectPreview(w, r, sessions)
}

func writeLocalProjectPreview(w http.ResponseWriter, r *http.Request, sessions []localProjectNativeSession) {
	for _, session := range sessions {
		if session.ID != r.URL.Query().Get("native_id") {
			continue
		}
		messages, err := readLocalNativeMessages(session)
		if err != nil {
			externalError(w, 404, "session_unavailable", "This conversation is no longer available. Refresh the list.")
			return
		}
		messages = filterNativeContinuityMessagesUncapped(messages)
		total := len(messages)
		preview := []map[string]string{}
		for _, message := range messages {
			parts := []string{}
			for _, part := range message.Parts {
				if part.Text != "" {
					parts = append(parts, part.Text)
				}
			}
			body := strings.Join(parts, "\n\n")
			if body != "" {
				preview = append(preview, map[string]string{"role": message.Role, "text": body})
			}
		}
		// Newest first, so the preview opens on where the chat left off (owner, 11 Nov).
		for i, j := 0, len(preview)-1; i < j; i, j = i+1, j-1 {
			preview[i], preview[j] = preview[j], preview[i]
		}
		writeAgentProfileJSON(w, 200, map[string]any{"session": session, "messages": preview, "total_messages": total, "history_note": "Newest first. Older messages stay in the original chat.", "native_copy_unavailable": localNativeCopyUnavailable(session)})
		return
	}
	externalError(w, 404, "session_unavailable", "This conversation is no longer available. Refresh the list.")
}

func localProjectRecognitionAction(api *StreamingAPI, w http.ResponseWriter, r *http.Request, args map[string]any) {
	action := externalArg(args, "action")
	query := r.URL.Query()
	query.Set("project_id", externalArg(args, "crew_id"))
	if action == "native_list" || action == "native_preview" {
		query.Set("root_path", externalArg(args, "root_path"))
	}
	if action == "native_preview" {
		query.Set("native_id", externalArg(args, "native_id"))
	}
	if action == "native_list" {
		query.Set("sessions", "true")
	}
	if action == "native_resume" {
		status, body := scheduleHandler(r, api.handleLocalProject, http.MethodPost, "/api/agent-profiles/work/local-project", nil, nil, map[string]any{"project_id": externalArg(args, "crew_id"), "id": externalArg(args, "native_id"), "recent_only": args["recent_only"] == true})
		externalScheduleRespond(w, status, body)
		return
	}
	if action != "project_context" && action != "native_list" && action != "native_preview" {
		externalFailure(w, fmt.Errorf("unknown local project action"))
		return
	}
	request := r.Clone(r.Context())
	request.Method = http.MethodGet
	u := *r.URL
	u.RawQuery = query.Encode()
	request.URL = &u
	api.handleLocalProject(w, request)
}

func (api *StreamingAPI) copyLocalNativeRuntime(r *http.Request, roots crewroot.Roots, sourceFolder string, conversation ProductConversationRecord, selected localProjectNativeSession, model string) (*ChatHistoryAgentRuntime, error) {
	staging, err := os.MkdirTemp(roots.Private, "local-chat-fork-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)
	transport := "sdk"
	if selected.Provider == "codex-cli" {
		transport = "app-server"
	}
	bundle, err := sessiontransfer.ExportJSONL(selected.Provider, transport, filepath.Dir(selected.Source.Root), sourceFolder, selected.NativeID, filepath.Join(staging, "source"))
	if err != nil {
		return nil, err
	}
	cwd, err := crewCLIWorkingDir(roots.Virtual, roots.Owner, conversation.SessionID, selected.Provider, false)
	if err != nil {
		return nil, err
	}
	fork, err := sessiontransfer.ForkJSONL(bundle, filepath.Join(staging, "fork"), cwd)
	if err != nil {
		return nil, err
	}
	destination := conversation
	destination.Provider, destination.ModelID, destination.ConnectionID = selected.Provider, model, selected.Source.ConnectionID
	return api.importCrewNativeInto(r.Context(), GetUserFromContext(r.Context()), roots, destination, conversation.SessionID, fork, "")
}

// A large native fork is distinct from displaying recent messages. Refuse
// before exporting/staging anything; the explicit recent-only action still works.
func localNativeCopyUnavailable(session localProjectNativeSession, destinations ...string) string {
	if session.Provider == "cursor-cli" {
		// Owner, 9 Dec (#6722): Cursor runs on one lane, the SDK, which cannot open a Cursor CLI conversation, so
		// a CLI chat is never continued; its recent messages start a new chat instead.
		return "Cursor CLI chats can't be continued here. You can import its recent messages into a new chat; the original stays in Cursor."
	}
	info, err := os.Stat(session.Path)
	if err != nil {
		return "This conversation is no longer available. Refresh the list."
	}
	// The existing transfer makes and validates multiple full copies. Keep that
	// work out of the interactive path for large journals until native fork jobs land.
	if info.Size() > 64<<20 {
		return "This chat is too large to copy here. You can import its recent messages into a new chat; older history stays in the original."
	}
	destination := filepath.Dir(session.Path)
	if len(destinations) > 0 && destinations[0] != "" {
		destination = destinations[0]
	}
	free, err := localChatFreeBytes(destination)
	if err != nil {
		return "Available storage could not be checked. You can import recent messages instead."
	}
	if free < uint64(info.Size())*3+(256<<20) {
		return "There is not enough free space to copy this chat. You can import recent messages instead; the original stays unchanged."
	}
	return ""
}

func localHistoryNotice(recentOnly bool) string {
	if recentOnly {
		return "Recent messages imported into a new chat. Older context remains in the original chat."
	}
	return "Showing recent messages. Your agent keeps the original conversation context in its separate copy."
}

// chatImportFolder is the folder whose chats are listed and brought in: the project's own, or another folder on this
// Mac the person picked in the app (#6258).
func chatImportFolder(w http.ResponseWriter, r *http.Request, projectID, own, from string) (string, bool) {
	from = strings.TrimSpace(from)
	if from == "" || filepath.Clean(from) == filepath.Clean(own) {
		return own, true
	}
	if !otherFolderAllowed(w, GetUserFromContext(r.Context()), "LOCAL_PROJECT", projectID, from, "Bringing in a chat from another folder is done in the AgentWorks app: Continue a chat from this Mac, then Use another folder.") {
		return "", false
	}
	return from, true
}

// chatImportSessions lists the folder's chats. From another folder, Cursor chats are left out: Cursor keeps a chat in
// its own folder and can only continue it there, while Claude and Codex chats are copied into this project.
func (api *StreamingAPI) chatImportSessions(r *http.Request, crew crewProjectBinding, roots crewroot.Roots, folder string) ([]localProjectNativeSession, bool, error) {
	sessions, partial, err := api.localCrewNativeSessions(r, crew, folder, roots.Owner)
	if err != nil || filepath.Clean(folder) == filepath.Clean(roots.Files) {
		return sessions, partial, err
	}
	kept := sessions[:0]
	for _, session := range sessions {
		if session.Provider != "cursor-cli" {
			kept = append(kept, session)
		}
	}
	return kept, partial, nil
}

// claudeChatsDirKey carries another Claude folder (its config folder, holding projects/) to read Claude chats from.
type claudeChatsDirKey struct{}

// withClaudeChatsDir lets the person read Claude chats from another Claude folder on this machine, such as a second
// login's (#7241). "~" is this machine's home, so on an SSH machine it is that machine's. The folder itself or its
// projects/ folder may be given. Same rule as another project folder: the person in the app, never an agent token.
func withClaudeChatsDir(w http.ResponseWriter, r *http.Request, projectID, dir string) (*http.Request, bool) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return r, true
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, strings.TrimPrefix(dir, "~"))
		}
	}
	dir = filepath.Clean(dir)
	if filepath.Base(dir) == "projects" {
		dir = filepath.Dir(dir)
	}
	if !otherFolderAllowed(w, GetUserFromContext(r.Context()), "LOCAL_PROJECT", projectID, dir, "Reading chats from another Claude folder is done in the AgentWorks app: Import a chat, then Another Claude folder.") {
		return r, false
	}
	if info, err := os.Stat(filepath.Join(dir, "projects")); err != nil || !info.IsDir() {
		log.Printf("[LOCAL_PROJECT] event=refused project=%s reason=no_claude_chats folder=%s", projectID, filepath.Base(dir))
		externalError(w, 404, "no_claude_chats", "That folder has no Claude chats. Pick the Claude folder itself, such as ~/.claude-work, which holds a projects folder.")
		return r, false
	}
	logOnChange("claude_dir|"+projectID+"|"+dir, "[LOCAL_PROJECT] event=claude_folder project=%s folder=%s", projectID, filepath.Base(dir))
	return r.WithContext(context.WithValue(r.Context(), claudeChatsDirKey{}, dir)), true
}
