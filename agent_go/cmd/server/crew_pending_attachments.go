package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
)

// Pending attachments never grant file access: only a plan admitted for this
// caller's exact Crew conversation can be referenced by its subsequent send.
type pendingChatAttachment = apicontract.PendingChatAttachment
type pendingChatUploadKey struct{ User, Project, Conversation, Session, Hash string }
type pendingChatUpload struct {
	Ready   chan struct{}
	Path    string
	Bytes   int64
	Error   string
	Expires time.Time
}

const pendingChatUploadTTL = 15 * time.Minute
const pendingChatAttachmentWait = 60 * time.Second

func (api *StreamingAPI) planPendingChatUpload(key pendingChatUploadKey) {
	api.pendingChatUploadsMu.Lock()
	defer api.pendingChatUploadsMu.Unlock()
	if api.pendingChatUploads == nil {
		api.pendingChatUploads = make(map[pendingChatUploadKey]*pendingChatUpload)
	}
	now := time.Now()
	for k, item := range api.pendingChatUploads {
		if now.After(item.Expires) {
			delete(api.pendingChatUploads, k)
		}
	}
	if item := api.pendingChatUploads[key]; item != nil && item.Error == "" {
		return
	}
	api.pendingChatUploads[key] = &pendingChatUpload{Ready: make(chan struct{}), Expires: now.Add(pendingChatUploadTTL)}
}

// expectPendingChatUpload lets a message arrive before its file's plan: the composer sends as soon as it knows the
// file's hash, and the plan and upload follow. The entry names only this caller's own conversation and grants nothing
// until the authorized upload for it finishes; the turn waits for that (pendingChatAttachmentWait).
func (api *StreamingAPI) expectPendingChatUpload(key pendingChatUploadKey) error {
	api.pendingChatUploadsMu.Lock()
	item := api.pendingChatUploads[key]
	api.pendingChatUploadsMu.Unlock()
	if item == nil || time.Now().After(item.Expires) {
		api.planPendingChatUpload(key)
		return nil
	}
	if item.Error != "" {
		return errors.New(item.Error)
	}
	return nil
}
func (api *StreamingAPI) pendingChatUpload(key pendingChatUploadKey) (*pendingChatUpload, error) {
	api.pendingChatUploadsMu.Lock()
	defer api.pendingChatUploadsMu.Unlock()
	item := api.pendingChatUploads[key]
	if item == nil || time.Now().After(item.Expires) {
		return nil, errors.New("The attachment is unavailable. Attach it again, then send your message.")
	}
	if item.Error != "" {
		return nil, errors.New(item.Error)
	}
	return item, nil
}
func (api *StreamingAPI) finishPendingChatUpload(key pendingChatUploadKey, path string, bytes int64) {
	api.pendingChatUploadsMu.Lock()
	defer api.pendingChatUploadsMu.Unlock()
	if item := api.pendingChatUploads[key]; item != nil && item.Path == "" && item.Error == "" {
		item.Path = path
		item.Bytes = bytes
		close(item.Ready)
	}
}

// A rejected finish wakes an already-admitted message instead of timing out.
func (api *StreamingAPI) failPendingChatUpload(key pendingChatUploadKey) {
	api.pendingChatUploadsMu.Lock()
	defer api.pendingChatUploadsMu.Unlock()
	if item := api.pendingChatUploads[key]; item != nil && item.Path == "" && item.Error == "" {
		item.Error = "The file could not be saved. Attach it again."
		close(item.Ready)
	}
}

// Upload endpoints already authorize the Crew and file writer. Bind optional
// send-while-uploading plans to an admitted, saved conversation, not a label.
func (api *StreamingAPI) admitPendingChatUpload(w http.ResponseWriter, r *http.Request, project, conversation, session string) bool {
	if conversation == "" || session == "" || crewResourceProjectID(conversation) != project {
		log.Printf("[CHAT_ATTACHMENTS] action=admit_refused project=%q conversation=%q session=%q reason=invalid_scope", project, conversation, session)
		writeAgentProfileError(w, 400, "Open this project chat, then attach the file again.")
		return false
	}
	user, slot, ok := api.agentProfileConversationSlot(w, r, conversation)
	if !ok {
		log.Printf("[CHAT_ATTACHMENTS] action=admit_refused project=%q conversation=%q session=%q reason=slot_denied", project, conversation, session)
		return false
	}
	if slot.binding.ResourceID != project {
		log.Printf("[CHAT_ATTACHMENTS] action=admit_refused caller=%q project=%q conversation=%q session=%q bound_project=%q reason=project_mismatch", user, project, conversation, session, slot.binding.ResourceID)
		writeAgentProfileError(w, 403, "Attach files in their own project chat.")
		return false
	}
	current, has, previous, err := defaultProductConversationRegistryStore().history(r.Context(), user, slot.profile, slot.binding)
	if err != nil {
		log.Printf("[CHAT_ATTACHMENTS] action=admit_refused caller=%q project=%q conversation=%q session=%q reason=store_unavailable", user, project, conversation, session)
		writeAgentProfileError(w, 503, "Chat attachments are unavailable. Try again.")
		return false
	}
	found := has && current.SessionID == session
	for _, record := range previous {
		if record.SessionID == session {
			found = true
		}
	}
	if !found {
		log.Printf("[CHAT_ATTACHMENTS] action=admit_refused caller=%q project=%q conversation=%q session=%q has_current=%t reason=session_not_found", user, project, conversation, session, has)
		writeAgentProfileError(w, 403, "Open this chat again before attaching files.")
		return false
	}
	return true
}
func pendingAttachmentKey(user, session string, req QueryRequest, hash string) pendingChatUploadKey {
	return pendingChatUploadKey{user, crewResourceProjectID(req.AgentProfileConversationKey), req.AgentProfileConversationKey, session, hash}
}
func (api *StreamingAPI) validatePendingChatAttachments(user, session string, req QueryRequest) error {
	if len(req.PendingAttachments) == 0 {
		return nil
	}
	if len(req.PendingAttachments) > 100 {
		return errors.New("Attach at most 100 files in one message.")
	}
	if req.AgentProfileID != crewProfileID || req.AgentProfileConversationKey == "" {
		return errors.New("Attach these files in a project chat before sending.")
	}
	for _, file := range req.PendingAttachments {
		if len(file.Hash) != 64 || strings.Trim(file.Hash, "0123456789abcdef") != "" {
			return errors.New("The attachment was not understood. Attach it again.")
		}
		if err := api.expectPendingChatUpload(pendingAttachmentKey(user, session, req, file.Hash)); err != nil {
			return err
		}
	}
	return nil
}
func (api *StreamingAPI) resolvePendingChatAttachments(ctx context.Context, user, session string, req *QueryRequest) error {
	if len(req.PendingAttachments) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, pendingChatAttachmentWait)
	defer cancel()
	log.Printf("[CHAT_ATTACHMENTS] caller=%q project=%q session=%q count=%d outcome=waiting", user, crewResourceProjectID(req.AgentProfileConversationKey), session, len(req.PendingAttachments))
	paths := make([]string, 0, len(req.PendingAttachments))
	for _, file := range req.PendingAttachments {
		item, err := api.pendingChatUpload(pendingAttachmentKey(user, session, *req, file.Hash))
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.New("The file did not finish uploading. Send again.")
		case <-item.Ready:
			if item.Error != "" {
				return errors.New(item.Error)
			}
			// The writer supplied this path after a successful authorized commit.
			paths = append(paths, item.Path)
			req.admittedAttachments = append(req.admittedAttachments, admittedChatAttachmentFor(user, session, *req, file.Hash, item.Path, item.Bytes))
		}
	}
	req.Query += "\n\n📁 Files in context: " + strings.Join(paths, ", ")
	req.PendingAttachments = nil
	log.Printf("[CHAT_ATTACHMENTS] caller=%q session=%q count=%d outcome=ready", user, session, len(paths))
	return nil
}
func pendingAttachmentSubmissionQuery(req QueryRequest) string {
	query := req.Query
	if req.RequestedSkillID != "" {
		query += "\n[requested skill identity]" + req.RequestedSkillID
	}
	if len(req.PendingAttachments) == 0 {
		return query
	}
	data, _ := json.Marshal(req.PendingAttachments)
	return query + "\n[pending attachment identity]" + string(data)
}

// A claimed steer already owns this queued message. Sending it back through
// queue admission would reject it forever instead of waiting for its files.
func shouldQueuePendingAttachments(ctx context.Context, req QueryRequest) bool {
	return len(req.PendingAttachments) > 0 && !conversationTurnQueueExecution(ctx) && !isQueuedMessageSteer(ctx)
}

// Recall/edit receives only writer-committed paths from this caller's exact
// queued request. Until all files are ready, the server marks recall unavailable.
func (api *StreamingAPI) projectPendingChatAttachments(user, session string, turns []queuedConversationTurn, messages []PendingQueuedMessage) {
	requests := make(map[string]QueryRequest)
	for _, turn := range turns {
		if turn.UserID == user && turn.SessionID == session {
			requests[turn.ID] = turn.Request
		}
	}
	for i := range messages {
		req := requests[messages[i].MessageID]
		if len(req.PendingAttachments) == 0 {
			continue
		}
		messages[i].AttachmentPending = true
		var paths []string
		for _, file := range req.PendingAttachments {
			entry, err := api.pendingChatUpload(pendingAttachmentKey(user, session, req, file.Hash))
			if err != nil {
				break
			}
			select {
			case <-entry.Ready:
				if entry.Error == "" && entry.Path != "" {
					paths = append(paths, entry.Path)
				}
			default:
			}
		}
		if len(paths) == len(req.PendingAttachments) {
			messages[i].AttachmentPaths = paths
			messages[i].AttachmentPending = false
		} else {
			messages[i].QueueDetail = "Waiting for attachments"
		}
	}
}
