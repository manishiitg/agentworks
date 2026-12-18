package server

// A Mac Crew's owner can use its Mac conversation from the website. The server
// keeps only recent events and in-flight commands; history and execution stay
// on the Mac (transport: crew_relay_socket.go).
import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"

	"golang.org/x/sync/singleflight"
)

const pairedMacSessionPrefix = "paired-mac-"
const crewChatMaxReply = 8 << 20

type crewChatCall struct {
	RequestedSkillID   string                  `json:"requested_skill_id,omitempty"`
	PlanMode           bool                    `json:"plan_mode,omitempty"`
	PendingAttachments []pendingChatAttachment `json:"pending_attachments,omitempty"`
	PairAttachments    []crewPairAttachment    `json:"pair_attachments,omitempty"`
	// Pair send # tags, already checked by the server against both the chat's owner and the teammate.
	WorkflowContextRefs []workflowContextRef `json:"workflow_context_refs,omitempty"`
	AgentContextRefs    []agentContextRef    `json:"agent_context_refs,omitempty"`
	Source              string               `json:"source,omitempty"` // Fixed diagnostic route label; never caller identity.
	SubmissionID        string               `json:"submission_id,omitempty"`
	ConversationID      string               `json:"conversation_id,omitempty"`
	ID                  string               `json:"id"`
	ComposerInput       bool                 `json:"composer_input,omitempty"`
	Dictated            bool                 `json:"dictated,omitempty"`
	Operation           string               `json:"operation"`
	Message             string               `json:"message,omitempty"`
	DeliveryMode        string               `json:"delivery_mode,omitempty"`
	Query               url.Values           `json:"query,omitempty"`
	Answer              json.RawMessage      `json:"answer,omitempty"`
	Path                string               `json:"path,omitempty"`
	// Workspace: the owner's own AI app call (ask, read_chat, reply_input), run on the Mac as its named tab.
	Action     string          `json:"action,omitempty"`
	Args       json.RawMessage `json:"args,omitempty"`
	Caller     string          `json:"caller,omitempty"`
	SenderName string          `json:"sender_name,omitempty"`
	// SenderLine: the pairing person's own When <person> asks line (Online Agents v1, #9057); never the general rule.
	SenderLine string `json:"sender_line,omitempty"`
	// Provenance for Operation=="workspace" relayed from the server: isolates
	// each remote connection's Ask scope on the Mac and preserves whether the
	// caller used an external/API token (non-attended).
	CallerConnection    string `json:"caller_connection,omitempty"`
	CallerExternalToken bool   `json:"caller_external_token,omitempty"`
	// Tab: one of the Mac Crew's own side tabs (the <id> of "<project>:chat:<id>"); empty is the default agent. Name names a new one.
	Tab  string `json:"tab,omitempty"`
	Name string `json:"name,omitempty"`
	// TeamTabPolicy: server-owned per-tab Team visibility policy sent alongside
	// Operation=="tabs" (team_preview=1) so the Mac does not boomerang a
	// GET /api/crew-teams/{project} back to the server on every 15 s poll (#6917).
	TeamTabPolicy *crewTeamTabPolicy `json:"team_tab_policy,omitempty"`
}

// crewTeamTabPolicy carries the server-owned visibility gate for the relay
// owner's own tabs on one Team project (in-team membership; a Team chat is readable, #7509).
type crewTeamTabPolicy struct {
	On         bool     `json:"on"`
	Member     bool     `json:"member"`
	InTeamTabs []string `json:"in_team_tabs,omitempty"`
}

// One rule on both sides for a tab id carried over the relay: the ids the app makes (8 characters of a UUID, or
// "agent-" plus one), never path characters.
var crewMacTabPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func crewMacTabID(id string) bool { return crewMacTabPattern.MatchString(id) }

// crewMacTabName is a new tab's name as the Mac's own + New agent takes it: plain text, trimmed, at most 60 characters.
func crewMacTabName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if utf8.RuneCountInString(name) > 60 {
		name = string([]rune(name)[:60])
	}
	return name
}

type crewChatResult struct {
	ID     string          `json:"id"`
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

func crewChatWebsiteClaims(c *UserClaims) bool {
	return c != nil && c.AccessToken == nil && personalLaptopSettingsClaims(c) && websiteDeviceClaims(c)
}

func (api *StreamingAPI) crewChatPair(r *http.Request, project, pair string) (*crewroot.SyncBinding, error) {
	c := GetUserFromContext(r.Context())
	if !crewChatWebsiteClaims(c) || !crewMacTeamWatchAllowed(r, project) {
		return nil, fmt.Errorf("Open this project using its owner's website sign-in.")
	}
	// A Team member watching someone else's Mac agent is strictly read-only.
	if _, watching := r.Context().Value(crewMacTeamWatchKey{}).(crewMacTeamWatch); watching {
		if read, _ := r.Context().Value(crewRelayReadKey{}).(bool); !read {
			return nil, fmt.Errorf("You can only watch a teammate's Mac agent here.")
		}
	}
	// A Team member whose own agents work on their Mac relays their own Mac chats through their own pair (#4947).
	if memberPair, ok := crewTeamMemberMacPair(project, c.UserID); ok {
		if pair != "" && memberPair != pair {
			return nil, fmt.Errorf("This project is not currently connected to its Mac conversation. Reopen the project.")
		}
		b, err := crewroot.ReadSync(project)
		if err == nil && b == nil {
			b = &crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local"} // a Crew on the server
		}
		if err != nil || b == nil || b.Side != "server" {
			return nil, fmt.Errorf("This project is not currently connected to its Mac conversation. Reopen the project.")
		}
		member := *b
		member.PairID = memberPair
		return &member, nil
	}
	if err := api.crewRelayOwnerGate(r.Context(), c, project); err != nil {
		return nil, err
	}
	b, err := crewroot.ReadSync(project)
	if err != nil || b == nil || b.Side != "server" || b.Editing != "local" || b.PendingAction != "" || (pair != "" && b.PairID != pair) {
		return nil, fmt.Errorf("This project is not currently connected to its Mac conversation. Reopen the project.")
	}
	return b, nil
}

func (api *StreamingAPI) callCrewMac(r *http.Request, project string, call crewChatCall) crewChatResult {
	failure := func(code int, message string) crewChatResult {
		data, _ := json.Marshal(map[string]any{"error": message})
		return crewChatResult{Status: code, Body: data}
	}
	b, err := api.crewChatPair(r, project, "")
	if err != nil {
		return failure(403, err.Error())
	}
	owner := GetUserIDFromContext(r.Context())
	sock := crewMacSocketFor(owner, project, b.PairID)
	if sock == nil {
		logCrewMacNoSocket(r, owner, project, call.Operation)
		return failure(503, crewMacOffMessage)
	}
	timeout := crewMacCommandTimeout(call.Operation)
	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	result, dispatched, err := sock.command(ctx, project, call)
	if err != nil {
		return classifyCrewMacCommandError(r.Context(), GetUserIDFromContext(r.Context()), project, call.Operation, sock, dispatched, err, started,
			"Your Mac did not respond. Reopen the chat to check whether your message arrived before sending it again.")
	}
	if _, err := api.crewChatPair(r, project, b.PairID); err != nil {
		return failure(403, err.Error())
	}
	if call.Operation == "send" || call.Operation == "resolve" || call.Operation == "upload" {
		log.Printf("[CREW_CHAT_RELAY] completed owner=%s project=%s operation=%s request=%s status=%d", GetUserIDFromContext(r.Context()), project, call.Operation, result.ID, result.Status)
	}
	// The browser addresses the pair. Native IDs remain in the local
	// journal; a top-level runtime ID must not redirect its event cursor.
	var envelope map[string]json.RawMessage
	if json.Unmarshal(result.Body, &envelope) == nil && envelope != nil {
		if _, ok := envelope["session_id"]; ok {
			envelope["session_id"], _ = json.Marshal(crewChatSessionID(project, call.ConversationID))
			result.Body, _ = json.Marshal(envelope)
		}
	}
	return result
}

// crewMacNoSocketInteractiveOperation separates explicit chat/user actions from
// repeat polling reads so missing-socket failures log every interactive request
// with its request_id while keeping background polls deduplicated (#8995).
func crewMacNoSocketInteractiveOperation(operation string) bool {
	switch operation {
	case "resolve", "send", "cancel", "answer", "forward", "upload", "file",
		"set_chat_model", "chat_context_set", "slack_watch_update":
		return true
	default:
		return false
	}
}

func logCrewMacNoSocket(r *http.Request, actor, project, operation string) {
	safeActor := sanitizeUserIDForPath(actor)
	op := strings.TrimSpace(operation)
	if op == "" {
		op = "unknown"
	}
	if !crewMacNoSocketInteractiveOperation(op) {
		logOnChange("crew_relay_no_socket|"+safeActor+"|"+project+"|"+op,
			"[CREW_CHAT_RELAY] event=command_failed project=%s actor=%s operation=%s reason=no_socket",
			project, safeActor, op)
		return
	}
	reqID := requestLogID(r)
	if len(reqID) > 128 {
		reqID = reqID[:128]
	}
	log.Printf("[CREW_CHAT_RELAY] event=command_failed project=%s actor=%s operation=%s reason=no_socket request_id=%q",
		project, safeActor, op, reqID)
}

// classifyCrewMacCommandError distinguishes dead-socket write errors, client
// cancellations, and real timeouts from sock.command, logs the reason, and
// unregisters broken sockets immediately so dead relays do not trigger bursts
// of fast 504s (#6312).
func classifyCrewMacCommandError(reqCtx context.Context, owner, project, operation string, sock *crewMacSocket, dispatched bool, err error, started time.Time, timeoutMessage string) crewChatResult {
	elapsedMS := time.Since(started).Milliseconds()
	safeOwner := sanitizeUserIDForPath(owner)
	failure := func(code int, message string) crewChatResult {
		data, _ := json.Marshal(map[string]any{"error": message})
		return crewChatResult{Status: code, Body: data}
	}
	if !dispatched {
		log.Printf("[CREW_CHAT_RELAY] event=command_failed owner=%s project=%s operation=%s reason=socket_write_error ms=%d err=%q",
			safeOwner, project, operation, elapsedMS, err.Error())
		if sock != nil {
			sock.unregister()
			if sock.close != nil {
				sock.close()
			}
		}
		return failure(503, crewMacOffMessage)
	}
	if reqCtx != nil && reqCtx.Err() != nil {
		log.Printf("[CREW_CHAT_RELAY] event=command_failed owner=%s project=%s operation=%s reason=client_canceled ms=%d",
			safeOwner, project, operation, elapsedMS)
		return failure(499, "Request canceled.")
	}
	reason := "timeout"
	if !errors.Is(err, context.DeadlineExceeded) {
		reason = "command_error"
	} else if timeouts, closed := sock.recordCommandTimeout(started); closed {
		reason = "command_timeout_dead_socket"
		log.Printf("[CREW_CHAT_RELAY] event=command_failed owner=%s project=%s operation=%s reason=%s consecutive_timeouts=%d ms=%d err=%q",
			safeOwner, project, operation, reason, timeouts, elapsedMS, err.Error())
		return failure(503, crewMacOffMessage)
	}
	log.Printf("[CREW_CHAT_RELAY] event=command_failed owner=%s project=%s operation=%s reason=%s ms=%d err=%q",
		safeOwner, project, operation, reason, elapsedMS, err.Error())
	return failure(504, timeoutMessage)
}

func writeCrewChatResult(w http.ResponseWriter, result crewChatResult) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(result.Status)
	_, _ = w.Write(result.Body)
}

// The Crew owner's website chats and a Team member's own Mac-paired chats route to their Mac (#4947).
// Teammates' watched agents and unattended/token-based callers keep their existing paths.
func (api *StreamingAPI) routeCrewMainChat(w http.ResponseWriter, r *http.Request, profile, key string, call crewChatCall) bool {
	if IsLocalMode() || profile != "work" || !crewChatWebsiteClaims(GetUserFromContext(r.Context())) {
		return false
	}
	project := crewResourceProjectID(key)
	if project == "" {
		return false
	}
	caller := GetUserIDFromContext(r.Context())
	_, memberOnMac := crewTeamMemberMacPair(project, caller)
	if memberOnMac {
		trimmed := strings.TrimSpace(key)
		if person, tab, ok := crewMemberMacTarget(project, trimmed); ok {
			if person != caller {
				return false
			}
			if tab != macDefaultTab {
				call.Tab = tab
				if call.Operation == "resolve" {
					call.Name = crewMacTabName(call.Name)
				}
			}
		} else if base, side, ok := strings.Cut(trimmed, codeChatSideMarker); ok {
			if base != project || !crewMacTabID(side) {
				externalError(w, 400, "invalid_tab", "This tab is unavailable.")
				return true
			}
			if strings.HasPrefix(side, "mac-") {
				return false
			}
			call.Tab = side
			if call.Operation == "resolve" {
				call.Name = crewMacTabName(call.Name)
			}
		} else if trimmed != project {
			return false
		}
	} else {
		if err := api.crewRelayOwnerGate(r.Context(), GetUserFromContext(r.Context()), project); err != nil {
			return false
		}
		b, err := crewroot.ReadSync(project)
		if err != nil || b == nil || b.Side != "server" || b.Editing != "local" {
			return false
		}
		// A side tab of a Crew that lives on the Mac is the Mac's own tab (PLAT-856-509); the server keeps none. The owner's
		// default agent under its physical key is the Mac's default agent.
		if base, side, ok := strings.Cut(strings.TrimSpace(key), codeChatSideMarker); ok {
			if base != project || !crewMacTabID(side) {
				externalError(w, 400, "invalid_tab", "This tab is unavailable.")
				return true
			}
			if crewMacAgentTabForKey(project, key) != macDefaultTab {
				call.Tab = side
				if call.Operation == "resolve" {
					call.Name = crewMacTabName(call.Name)
				}
			}
		} else {
			resolved, err := api.agentProfiles.Resolve(profile, 0, caller)
			if err != nil {
				return false
			}
			binding, _, err := resolveConversationBindingForUser(r.Context(), caller, resolved, key)
			if err != nil || binding.ConversationKey != binding.ProjectDefaultAgentKey {
				return false
			}
		}
	}
	if call.Operation == "rotate" {
		externalError(w, 409, "mac_main_chat", "Start a new main chat from your Mac, then reopen this project here.")
		return true
	}
	if call.Operation == "send" {
		selectedProject, generation := crewChatSessionParts(r.Header.Get("X-Session-ID"))
		if selectedProject != project || generation == "" {
			externalError(w, 409, "reopen_mac_chat", "Reopen this project to continue its current Mac conversation.")
			return true
		}
		call.ConversationID = generation
		call.SubmissionID = r.Header.Get("Idempotency-Key")
		call.ComposerInput = isComposerChatRequest(r)
	}
	owner := GetUserIDFromContext(r.Context())
	if call.Operation == "send" {
		crewRelayMessageState(owner, project, call.ConversationID, call.SubmissionID, "sent", "")
	}
	result := api.callCrewMac(r, project, call)
	if call.Operation == "send" {
		state, reason := "received", ""
		if result.Status >= 300 {
			state, reason = "failed", crewChatResultError(result)
		}
		crewRelayMessageState(owner, project, call.ConversationID, call.SubmissionID, state, reason)
	}
	if call.Operation == "resolve" && result.Status == 200 {
		var out map[string]any
		if json.Unmarshal(result.Body, &out) == nil {
			out["session_id"] = crewChatSessionID(project, fmt.Sprint(out["conversation_id"]))
			conversationKey := strings.TrimSpace(key)
			if memberOnMac {
				tab := call.Tab
				if tab == "" {
					tab = macDefaultTab
				}
				conversationKey = crewMacTabRow(project, crewMacTeamTab{Person: caller, Tab: tab}).ConversationKey
			}
			out["conversation_key"] = conversationKey
			out["tab_owner_id"] = GetUserIDFromContext(r.Context())
			out["tab_owner_name"] = GetUserFromContext(r.Context()).Username
			out["chat_location"] = "mac"
			delete(out, "connection_id")
			result.Body, _ = json.Marshal(out)
		}
	} else if call.Operation == "send" && result.Status < 300 {
		var out map[string]any
		if json.Unmarshal(result.Body, &out) == nil {
			out["session_id"] = crewChatSessionID(project, call.ConversationID)
			result.Body, _ = json.Marshal(out)
		}
	}
	writeCrewChatResult(w, result)
	return true
}

// handlePairedMacSessionRelayOnly is the fallback handler for /api/sessions/{session_id}/file and
// /changes routes registered on apiRouter so mux dispatches paired-mac-* requests through
// crewChatRelayMiddleware instead of returning SPA 404 (#5968).
func (api *StreamingAPI) handlePairedMacSessionRelayOnly(w http.ResponseWriter, r *http.Request) {
	externalError(w, http.StatusNotFound, "not_found", "This endpoint is only available for Mac-relayed chats.")
}

// A virtual session address selects a private pair, not a native session ID.
// The Mac resolves the canonical local conversation for every operation.
func (api *StreamingAPI) crewChatRelayMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if IsLocalMode() {
			next.ServeHTTP(w, r)
			return
		}
		session := mux.Vars(r)["session_id"]
		if session == "" {
			session = r.Header.Get("X-Session-ID")
		}
		if !strings.HasPrefix(session, pairedMacSessionPrefix) {
			// Every session route of a chat kept on this server; admins' audited reviews keep their own rule.
			if !strings.HasPrefix(r.URL.Path, "/api/admin/") {
				if limit := api.crewSessionChatLimit(r, mux.Vars(r)["session_id"]); limit != nil {
					limit.refuse(w, GetUserIDFromContext(r.Context()))
					return
				}
			}
			next.ServeHTTP(w, r)
			return
		}
		// A session header also accompanies unrelated app API calls. Only
		// session routes are handled here; profile sends have their own seam.
		if !strings.HasPrefix(r.URL.Path, "/api/sessions/") && !strings.HasPrefix(r.URL.Path, "/api/session/") {
			next.ServeHTTP(w, r)
			return
		}
		project, generation := crewChatSessionParts(session)
		if project == "" || generation == "" {
			externalError(w, 409, "reopen_mac_chat", "Reopen this project to continue its current Mac conversation.")
			return
		}
		operation := ""
		suffix := strings.TrimPrefix(r.URL.Path, "/api/sessions/"+session+"/")
		// A restored tab is not a grant. Reject a former/non-member before
		// the owner-only sync resolver can misdescribe it as a sync failure.
		if r.Method == http.MethodGet && (suffix == "events" || suffix == "events/stream" || suffix == "status" || suffix == "file") {
			viewer := GetUserIDFromContext(r.Context())
			// Every paired read already reaches crewChatPair, which requires
			// these same website/device claims; tokens never had a read bypass.
			if !crewChatWebsiteClaims(GetUserFromContext(r.Context())) {
				refuseCrewChatRead(w, r, project, session, "chat_signin_required", "interactive_signin_required")
				return
			}
			if viewer != ownerOfCrewProjectID(project) {
				team, err := readCrewTeam(project)
				if err != nil || !team.member(viewer) {
					refuseCrewChatRead(w, r, project, session, "chat_not_shared", "not_member")
					return
				}
			}
		}
		limit := api.crewMacChatLimit(r, project, generation)
		if limit != nil {
			limit.refuse(w, GetUserIDFromContext(r.Context()))
			return
		}
		// A Team member watches the owner's In team Mac agent: reads only, and only that conversation (crew_team_mac_watch.go).
		watchFile := false
		filePath := r.URL.Query().Get("path")
		if r.Method == "GET" && (suffix == "events/stream" || suffix == "events" || suffix == "status" || suffix == "file") {
			if watch, ok := api.crewMacTeamWatchContext(r, project, generation); ok {
				if suffix == "file" {
					rel, allowed := crewSharedChatAttachmentPath(filePath)
					if !allowed {
						log.Printf("[CREW_CHAT_RELAY] event=watch_file_refused project=%s actor=%s reason=not_chat_upload", project, logUsernameForUserID(GetUserIDFromContext(r.Context())))
						externalError(w, 403, "forbidden", "Only chat attachments can be opened from a teammate's shared chat.")
						return
					}
					filePath = rel
					watchFile = true
				}
				r = watch
			}
		}
		read := r.Method == "GET" && (suffix == "events/stream" || suffix == "events" || suffix == "status" || suffix == "queued-messages" || watchFile)
		if read {
			r = r.WithContext(context.WithValue(r.Context(), crewRelayReadKey{}, true))
		}
		switch {
		case r.Method == "GET" && suffix == "events/stream":
			api.serveCrewMacEvents(w, r, project, generation)
			return
		case r.Method == "GET" && suffix == "events":
			operation = "events"
		case r.Method == "GET" && suffix == "status":
			operation = "status"
		case r.Method == "GET" && suffix == "queued-messages":
			operation = "queue"
		case r.Method == "POST" && r.URL.Path == "/api/session/cancel-turn":
			operation = "cancel"
		case r.Method == "POST" && r.URL.Path == "/api/session/stop":
			operation = "cancel"
		case r.Method == "POST" && suffix == "coding-agent-question/answer":
			operation = "answer"
		case r.Method == "POST" && suffix == "coding-agent-question/forward":
			operation = "forward"
		case r.Method == "GET" && suffix == "file":
			operation = "file"
		case r.Method == "GET" && suffix == "changes":
			operation = "changes"
		default:
			// A Mac chat's side data (tool changes, helper tasks) lives on the Mac and is not served here: answer the
			// screen's polls with "nothing" instead of a 409 it retried for hours (#5050). Anything else is refused,
			// once per chat and action in the log, with its reason.
			if r.Method == http.MethodGet {
				if empty, ok := crewMacChatEmptySideData(session, suffix); ok {
					logOnChange("mac_side_data|"+session+"|"+suffix, "[CREW_CHAT_RELAY] project=%s event=mac_side_data_empty session=%s part=%s reason=not_served_from_mac", project, session, suffix)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write(empty)
					return
				}
			}
			logOnChange("mac_chat_action|"+session+"|"+r.Method+"|"+suffix, "[CREW_CHAT_RELAY] project=%s event=mac_chat_action_refused session=%s method=%s action=%q reason=only_on_mac", project, session, r.Method, suffix)
			externalError(w, 409, "mac_chat_action", "Use your Mac for this action. Messages, replies and Stop are available here.")
			return
		}
		query := crewChatEventQuery(r.URL.Query())
		if operation == "changes" {
			query = crewChatChangesQuery(r.URL.Query())
		}
		call := crewChatCall{Operation: operation, ConversationID: generation, Query: query, Path: filePath}
		if operation == "answer" || operation == "forward" {
			call.Answer, _ = io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
			if !json.Valid(call.Answer) {
				externalError(w, 400, "invalid_answer", "Send a valid answer.")
				return
			}
			if operation == "forward" {
				var req struct {
					PromptID string `json:"prompt_id"`
					Action   string `json:"action"`
				}
				if json.Unmarshal(call.Answer, &req) == nil && req.PromptID == workerNextCardPromptID && req.Action == "dismiss" {
					crewRelayStreams.clearNextCard(GetUserIDFromContext(r.Context()), project, generation)
				}
			}
		}
		// With the Mac off, history and the queue come from the server's own copy (the relay cache), never a 503:
		// a failed history read made the page look like a new Crew, and the queue lives on the Mac (PLAT-856-509).
		if operation == "events" || operation == "queue" {
			if b, err := api.crewChatPair(r, project, ""); err == nil && crewMacSocketFor(GetUserIDFromContext(r.Context()), project, b.PairID) == nil {
				writeCrewChatResult(w, api.crewMacOffRead(GetUserIDFromContext(r.Context()), project, generation, operation))
				return
			}
		}
		started := time.Now()
		var result crewChatResult
		if operation == "events" {
			// A Mac on a weak link gets smaller pages, and screens asking for the same page while one is still on its
			// way share that one read instead of piling more onto the link (#6567).
			owner := GetUserIDFromContext(r.Context())
			if link := crewPersonLinkState(owner); link != "" {
				if n, err := strconv.Atoi(query.Get("limit")); err != nil || n <= 0 || n > crewLinkSlowEventsLimit {
					logOnChange("events_capped|"+project+"|"+generation, "[CREW_CHAT_RELAY] event=events_capped project=%s conversation=%s link=%s limit=%q capped=%d", project, generation, link, query.Get("limit"), crewLinkSlowEventsLimit)
					query.Set("limit", strconv.Itoa(crewLinkSlowEventsLimit))
					call.Query = query
				}
			}
			v, _, shared := crewMacEventsFlight.Do(owner+"|"+project+"|"+generation+"|"+query.Encode(), func() (any, error) {
				return api.callCrewMac(r, project, call), nil
			})
			result = v.(crewChatResult)
			if !shared {
				logCrewMacEventsRead(project, generation, query, result, time.Since(started))
			}
		} else {
			result = api.callCrewMac(r, project, call)
		}
		writeCrewChatResult(w, result)
	})
}

// crewMacReadTimeout bounds read-only relay polls (events/queue) so a stalled
// Mac socket does not hold HTTP/2 streams or singleflight waiters for 55 s (#7049).
// The sidebar's list reads (tabs, agent groups, sidebar order, Slack watches) are
// read-only too: on a stalled Mac they held side-chats requests for ~45 s (14 Dec log check).
var (
	crewMacWriteTimeout = 55 * time.Second
	crewMacReadTimeout  = 15 * time.Second
)

func crewMacCommandTimeout(operation string) time.Duration {
	switch operation {
	case "events", "queue", "tabs", "agent_groups", "sidebar_order", "slack_watches":
		return crewMacReadTimeout
	default:
		return crewMacWriteTimeout
	}
}

// crewLinkSlowEventsLimit is the page size for a Mac whose link is rated slow or dropping (#6567).
const crewLinkSlowEventsLimit = 15

// crewMacEventsFlight shares one in-flight history read per Mac chat and page (#6567).
var crewMacEventsFlight singleflight.Group

func logCrewMacEventsRead(project, conversation string, query url.Values, result crewChatResult, elapsed time.Duration) {
	since := query.Get("since")
	if since != "0" && elapsed < 500*time.Millisecond {
		return
	}
	log.Printf("[CREW_CHAT_RELAY] event=events_read project=%s conversation=%s since=%q limit=%q view=%q status=%d bytes=%d ms=%d",
		project, conversation, since, query.Get("limit"), query.Get("view"), result.Status, len(result.Body), elapsed.Milliseconds())
}

// crewSharedChatAttachmentPath normalizes a chat upload path (uploads/<file>, shared/<user>/<file>, or with a
// Crew/<slug>/ prefix) and rejects any traversal or non-attachment path, so a Full-chat Team viewer can load
// screenshots from a teammate's shared chat without reading arbitrary files from their Mac (#5051).
func crewSharedChatAttachmentPath(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "\\") || strings.HasPrefix(trimmed, "/") {
		return "", false
	}
	parts := strings.Split(trimmed, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	if len(parts) >= 3 && parts[0] == "Crew" {
		parts = parts[2:]
	}
	if len(parts) >= 2 && parts[0] == "uploads" {
		return strings.Join(parts, "/"), true
	}
	if len(parts) >= 3 && parts[0] == "shared" {
		return strings.Join(parts, "/"), true
	}
	return "", false
}

// crewMacOffRead answers a read while the owner's Mac is off: the queue is empty here (it lives on the Mac), and the
// history is what the relay cache holds, marked so the page says earlier messages are on the Mac.
func (api *StreamingAPI) crewMacOffRead(owner, project, generation, operation string) crewChatResult {
	if operation == "queue" {
		return crewChatResult{Status: 200, Body: json.RawMessage(`{"messages":[],"mac_off":true}`)}
	}
	crewRelayStreams.Lock()
	batches := append([]crewRelayBatch(nil), crewRelayStreams.get(owner+"/"+project+"/"+generation).batches...)
	crewRelayStreams.Unlock()
	events := []json.RawMessage{}
	for _, batch := range batches {
		if batch.Kind != "event" {
			continue
		}
		var envelope struct {
			Events []json.RawMessage `json:"events"`
		}
		if json.Unmarshal(batch.Body, &envelope) == nil {
			events = append(events, envelope.Events...)
		}
	}
	onMac := true
	if len(events) > 200 {
		events = events[len(events)-200:]
	}
	body, _ := json.Marshal(map[string]any{
		"events":               events,
		"last_processed_index": crewRelayLastSeq(batches),
		"has_more":             false,
		"mac_off":              true,
		"history_on_mac":       onMac,
		"session_status":       "inactive",
		"display_status":       apicontract.SessionDisplayIdle,
		"runtime_state": &apicontract.RuntimeSnapshot{
			SessionID: crewChatSessionID(project, generation),
			Phase:     apicontract.RuntimePhaseIdle,
		},
	})
	logOnChange("crew_relay|mac_off_read|"+owner+"|"+project+"|"+generation+"|"+operation, "[CREW_RELAY] mac off read owner=%s project=%s conversation=%s operation=%s events=%d from_copy=%t", owner, project, generation, operation, len(events), !onMac)
	return crewChatResult{Status: 200, Body: body}
}

func crewChatEventQuery(in url.Values) url.Values {
	out := url.Values{}
	for _, name := range []string{"since", "limit", "offset", "before_sequence", "cursor_only", "durable_chat", "sync_native_transcript", "view", "working_set"} {
		if v := in.Get(name); v != "" {
			out.Set(name, v)
		}
	}
	return out
}

func crewChatChangesQuery(in url.Values) url.Values {
	out := url.Values{}
	for _, name := range []string{"op", "repo", "file"} {
		if v := in.Get(name); v != "" {
			out.Set(name, v)
		}
	}
	return out
}

// The browser keeps its SSE renderer. The Mac pushes over its one connection;
// events are numbered so a dropped viewer resumes from its last one (contract §3).
func (api *StreamingAPI) serveCrewMacEvents(w http.ResponseWriter, r *http.Request, project, generation string) {
	owner := GetUserIDFromContext(r.Context())
	b, err := api.crewChatPair(r, project, "")
	if err != nil {
		writeCrewChatResult(w, crewChatResult{Status: 403, Body: json.RawMessage(`{"error":"This project is not currently connected to its Mac conversation. Reopen the project."}`)})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		return
	}
	since := crewRelaySince(r)
	streamLog := newChatStreamLog(r, project, generation, since)
	defer streamLog.close()
	replay, gap, sub, stop := crewRelayStreams.subscribe(owner, project, generation, since)
	defer stop()
	sock := crewMacSocketFor(owner, project, b.PairID)
	// With the Mac on, it is the source: fetch what the viewer lacks, then the Mac pushes.
	var first *crewChatResult
	if sock != nil && (since == 0 || gap || len(replay) == 0) {
		q := crewChatEventQuery(r.URL.Query())
		q.Set("limit", "200")
		q.Set("since", strconv.Itoa(since))
		result := api.callCrewMac(r, project, crewChatCall{Operation: "events", ConversationID: generation, Query: q})
		if result.Status != 200 {
			writeCrewChatResult(w, result)
			return
		}
		first = &result
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	last := since
	allowed := func() bool {
		if crewMacTeamWatchAllowed(r, project) {
			return true
		}
		streamLog.reason = "access_revoked"
		log.Printf("[CREW_TEAM] project=%s event=watch_closed reason=access_revoked", project)
		return false
	}
	write := func(kind string, id int, body []byte) bool {
		if !allowed() {
			return false
		}
		if id > last {
			last = id
		}
		_, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", last, kind, bytes.TrimSpace(body))
		flusher.Flush()
		if err != nil {
			streamLog.reason = "write_error"
			return false
		}
		streamLog.sent++
		return true
	}
	if first != nil {
		var envelope struct {
			LastProcessedIndex int `json:"last_processed_index"`
		}
		_ = json.Unmarshal(first.Body, &envelope)
		crewRelayStreams.append(owner, project, generation, crewRelayBatch{Kind: "event", Seq: envelope.LastProcessedIndex, Body: first.Body})
		if !write("event", envelope.LastProcessedIndex, first.Body) {
			return
		}
		streamLog.resume(since, last, 1, false, "mac")
	} else if gap || sock == nil && (since == 0 || len(replay) == 0) {
		// The viewer is older than the cache, or the Mac is off: replace, not append.
		// With nothing cached (a server restart) the saved state still greys the Crew.
		events := []json.RawMessage{}
		for _, batch := range replay {
			if batch.Kind == "event" {
				var envelope struct {
					Events []json.RawMessage `json:"events"`
				}
				if json.Unmarshal(batch.Body, &envelope) == nil {
					events = append(events, envelope.Events...)
				}
			}
		}
		if len(events) > 50 {
			events = events[len(events)-50:]
		}
		state := crewMacState{State: "idle"}
		if s := readCrewMacState(project); s != nil {
			state = *s
		}
		lastSeq := since
		if len(replay) > 0 {
			lastSeq = crewRelayLastSeq(replay)
		}
		snapshot := map[string]any{"conversation": crewChatSessionID(project, generation), "state": state, "last_seq": lastSeq, "events": events}
		if sock == nil {
			snapshot["session_status"] = "inactive"
			snapshot["display_status"] = apicontract.SessionDisplayIdle
			snapshot["runtime_state"] = &apicontract.RuntimeSnapshot{
				SessionID: crewChatSessionID(project, generation),
				Phase:     apicontract.RuntimePhaseIdle,
			}
		}
		body, _ := json.Marshal(snapshot)
		if !write("snapshot", lastSeq, body) {
			return
		}
		streamLog.resume(since, lastSeq, len(events), true, map[bool]string{true: "cache", false: "saved_state"}[len(replay) > 0])
	} else {
		for _, batch := range replay {
			if !write(batch.Kind, batch.Seq, batch.Body) {
				return
			}
		}
		if sock == nil {
			if !write("status", last, crewRelayTurnStatusPayload(project, generation, "idle", "disconnected")) {
				return
			}
		}
		streamLog.resume(since, last, len(replay), false, "cache")
	}
	resume := func() {
		if sock := crewMacSocketFor(owner, project, b.PairID); sock != nil {
			_ = sock.send(crewRelayMessage{Type: "resume", Project: project, Conversation: generation, Since: last})
		}
	}
	resume()
	var presenceCh <-chan []crewChatPresencePerson
	if presenceAgent, presencePerson, ok := crewMacStreamPresence(r, project, generation); ok {
		var leavePresence func()
		presenceCh, leavePresence = crewChatPresence.join(project, presenceAgent, presencePerson)
		defer leavePresence()
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	refresh := time.NewTicker(3 * time.Minute)
	defer refresh.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case people := <-presenceCh:
			if !write("presence", last, marshalCrewPresenceJSON(people)) {
				return
			}
		case batch := <-sub:
			if batch.Kind == "event" && batch.Seq <= last {
				continue
			}
			if !write(batch.Kind, batch.Seq, batch.Body) {
				return
			}
		case <-heartbeat.C:
			if !allowed() {
				return
			}
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				streamLog.keepaliveMiss()
				return
			}
			flusher.Flush()
		case <-refresh.C:
			if !allowed() {
				return
			}
			resume()
		}
	}
}

// The route includes the canonical conversation generation. A Mac New chat
// must never reuse another transcript's browser cache or durable event cursor.
func crewChatSessionID(project, conversation string) string {
	return pairedMacSessionPrefix + base64.RawURLEncoding.EncodeToString([]byte(project)) + "." + conversation
}
func crewChatSessionParts(session string) (string, string) {
	if !strings.HasPrefix(session, pairedMacSessionPrefix) {
		return "", ""
	}
	project, conversation, ok := strings.Cut(strings.TrimPrefix(session, pairedMacSessionPrefix), ".")
	if !ok {
		return "", ""
	}
	decoded, err := base64.RawURLEncoding.DecodeString(project)
	if err != nil {
		return "", ""
	}
	return string(decoded), conversation
}

func crewChatResultError(result crewChatResult) string {
	var body struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(result.Body, &body) == nil && body.Error != "" {
		return body.Error
	}
	return http.StatusText(result.Status)
}

const crewMacOffMessage = "Your Mac is off. Your message will be answered when it's back on."

// callCrewMacFor sends one call to the Mac of a Crew's actual owner, for the owner's own callers that are not a
// website sign-in (their AI apps, a Slack direct message, their online schedules). The caller has already been
// checked to be that owner; the call goes only to the owner's own Mac connection.
func callCrewMacFor(ctx context.Context, owner, project string, call crewChatCall, timeout time.Duration) crewChatResult {
	failure := func(code int, message string) crewChatResult {
		data, _ := json.Marshal(map[string]any{"error": message})
		return crewChatResult{Status: code, Body: data}
	}
	b, err := crewroot.ReadSync(project)
	if err != nil || b == nil || b.Side != "server" || b.Editing != "local" || b.PendingAction != "" {
		return failure(409, "This project is not on its Mac right now.")
	}
	sock := crewMacSocketFor(owner, project, b.PairID)
	if sock == nil {
		return failure(503, crewMacOffMessage)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, _, err := sock.command(ctx, project, call)
	if err != nil {
		return failure(504, "Your Mac did not answer in time. Ask again to see whether your message arrived.")
	}
	line := "[CREW_CHAT_RELAY] completed owner=%s project=%s operation=%s action=%s caller=%q status=%d"
	if call.Operation == "agent_read" {
		// Pairing polls agent_read every few seconds; an unchanged result logs once per change (log check 9 Dec: 2.8/min).
		logOnChange("crew_chat_relay|"+owner+"|"+project+"|"+call.Caller, line, owner, project, call.Operation, call.Action, call.Caller, result.Status)
	} else {
		log.Printf(line, owner, project, call.Operation, call.Action, call.Caller, result.Status)
	}
	return result
}

// crewMacOwnerTabsCache remembers the last live Mac tab list per (owner, project) so transient Mac
// sleep/timeouts don't wipe the owner's sidebar rows into an empty list and make rows flicker (#8958).
var crewMacOwnerTabsCache struct {
	sync.RWMutex
	byKey map[string][]AgentProfileSideChat
}

func saveCrewMacOwnerTabsCache(owner, project string, rows []AgentProfileSideChat) {
	if owner == "" || project == "" {
		return
	}
	copied := make([]AgentProfileSideChat, len(rows))
	copy(copied, rows)
	crewMacOwnerTabsCache.Lock()
	if crewMacOwnerTabsCache.byKey == nil {
		crewMacOwnerTabsCache.byKey = map[string][]AgentProfileSideChat{}
	}
	if len(crewMacOwnerTabsCache.byKey) > 256 {
		crewMacOwnerTabsCache.byKey = map[string][]AgentProfileSideChat{}
	}
	crewMacOwnerTabsCache.byKey[owner+"\x00"+project] = copied
	crewMacOwnerTabsCache.Unlock()
}

func readCrewMacOwnerTabsCache(owner, project string, withDefault bool) []AgentProfileSideChat {
	if owner == "" || project == "" {
		return nil
	}
	crewMacOwnerTabsCache.RLock()
	cached := crewMacOwnerTabsCache.byKey[owner+"\x00"+project]
	crewMacOwnerTabsCache.RUnlock()
	if len(cached) == 0 {
		return nil
	}
	out := make([]AgentProfileSideChat, 0, len(cached))
	for _, row := range cached {
		if row.IsDefaultAgent && !withDefault {
			continue
		}
		out = append(out, row)
	}
	return out
}

func clearCrewMacOwnerTabsCache(owner, project string) {
	if owner == "" || project == "" {
		return
	}
	crewMacOwnerTabsCache.Lock()
	delete(crewMacOwnerTabsCache.byKey, owner+"\x00"+project)
	crewMacOwnerTabsCache.Unlock()
}

// routeCrewMacTabs lists a Mac Crew's own side tabs for its owner on the website (PLAT-856-509): the Mac's tab keys with
// the project part swapped to this server's copy. With the Mac off or transiently unreachable, cached own tabs remain
// listed (marked chat_location=mac) alongside published/online chats so open rows do not vanish or flicker (#8958).
func (api *StreamingAPI) routeCrewMacTabs(w http.ResponseWriter, r *http.Request, project string) bool {
	if IsLocalMode() || !crewChatWebsiteClaims(GetUserFromContext(r.Context())) {
		return false
	}
	owner := GetUserIDFromContext(r.Context())
	if owner == "" || owner != ownerOfCrewProjectID(project) {
		return false
	}
	b, err := api.crewChatPair(r, project, "")
	if err != nil || b.Mode != "relay" {
		return false
	}
	withDefault := r.URL.Query().Get("with_default") == "1"
	tabs := []AgentProfileSideChat{}
	loadedLive := false
	unavailableReason := "mac_offline"
	if crewMacSocketFor(owner, project, b.PairID) != nil {
		started := time.Now()
		result := api.callCrewMac(r, project, crewChatCall{Operation: "tabs"})
		var rows []AgentProfileSideChat
		if result.Status != http.StatusOK || json.Unmarshal(result.Body, &rows) != nil {
			// Who asked and how long the Mac had: a timeout right after the Mac app starts (its first full scan) reads
			// differently from a Mac that never answers.
			log.Printf("[CREW_CHAT_RELAY] project=%s event=mac_tabs_unavailable actor=%s status=%d waited_ms=%d timeout_ms=%d reason=%q", project, sanitizeUserIDForPath(owner), result.Status, time.Since(started).Milliseconds(), crewMacCommandTimeout("tabs").Milliseconds(), crewChatRelayReason(result))
			if result.Status == http.StatusForbidden || result.Status == http.StatusNotFound {
				clearCrewMacOwnerTabsCache(owner, project)
				unavailableReason = "revoked"
			} else {
				unavailableReason = "transient_error"
			}
			rows = nil
		} else {
			loadedLive = true
			allOwn := make([]AgentProfileSideChat, 0, len(rows))
			for _, row := range rows {
				if row.IsDefaultAgent && row.ConversationID != "" && row.ConversationKey == b.PeerProjectID {
					converted := AgentProfileSideChat{
						IsDefaultAgent: true, TabOwnerID: owner, TabOwnerName: GetUserFromContext(r.Context()).Username, CanWrite: true,
						ConversationKey: project, ConversationID: row.ConversationID, SessionID: crewChatSessionID(project, row.ConversationID),
						ChatLocation: "mac", Name: crewMacTabName(row.Name), Purpose: row.Purpose, Position: row.Position, Pinned: row.Pinned,
						SidebarMessagePreview: crewTeamMessagePreview{LastMessageAt: row.LastMessageAt},
					}
					allOwn = append(allOwn, converted)
					if withDefault {
						tabs = append(tabs, converted)
					}
					continue
				}
				base, id, ok := strings.Cut(row.ConversationKey, codeChatSideMarker)
				if !ok || base != b.PeerProjectID || !crewMacTabID(id) || row.ConversationID == "" {
					continue
				}
				// A fork's parent is another Mac tab under this server's copy too (#3288); a fork of the default agent stays on its own.
				parent := ""
				if base, parentID, ok := strings.Cut(row.ForkedFrom, codeChatSideMarker); ok && base == b.PeerProjectID && crewMacTabID(parentID) {
					parent = project + codeChatSideMarker + parentID
				}
				converted := AgentProfileSideChat{TabOwnerID: owner, TabOwnerName: GetUserFromContext(r.Context()).Username, CanWrite: true,
					ConversationKey: project + codeChatSideMarker + id, ConversationID: row.ConversationID, SessionID: crewChatSessionID(project, row.ConversationID),
					ChatLocation: "mac", MachineName: crewMacTabName(row.MachineName), Name: crewMacTabName(row.Name), Purpose: row.Purpose, Position: row.Position, Pinned: row.Pinned, ForkedFrom: parent, Worker: row.Worker && parent != "",
					SidebarMessagePreview: crewTeamMessagePreview{LastMessageAt: row.LastMessageAt}}
				allOwn = append(allOwn, converted)
				tabs = append(tabs, converted)
			}
			saveCrewMacOwnerTabsCache(owner, project, allOwn)
		}
	}
	if !loadedLive && unavailableReason != "revoked" {
		if cached := readCrewMacOwnerTabsCache(owner, project, withDefault); len(cached) > 0 {
			tabs = append(tabs, cached...)
			logOnChange("mac_tabs_cached|"+owner+"|"+project+"|"+unavailableReason, "[CREW_CHAT_RELAY] event=mac_tabs_cached project=%s actor=%s count=%d reason=%s", project, sanitizeUserIDForPath(owner), len(cached), unavailableReason)
		}
	}
	// The Team's members' own agents (owner, 5 Nov: "I need to see the other user's agent"): watch-only for the owner.
	tabs = append(tabs, crewTeamMacMemberTabs(r.Context(), project, owner)...)
	tabs = append(tabs, api.onlineProjectTabs(r, project, owner, true)...)
	writeAgentProfileJSON(w, http.StatusOK, tabs)
	return true
}

// crewMacTwinForOwner: the owner's website copy of a Crew that lives on the Mac, whose tabs are the Mac's.
func (api *StreamingAPI) crewMacTwinForOwner(r *http.Request, project string) bool {
	if IsLocalMode() || !crewChatWebsiteClaims(GetUserFromContext(r.Context())) {
		return false
	}
	caller := GetUserIDFromContext(r.Context())
	if caller == "" || caller != ownerOfCrewProjectID(project) {
		return false
	}
	b, err := api.crewChatPair(r, project, "")
	return err == nil && b.Mode == "relay"
}

// crewChatRequestSource logs only fixed labels, never remote content or caller IDs.
func crewChatRequestSource(source string) string {
	switch source {
	case "conversation-route", "team-tabs-refresh":
		return source
	default:
		return "unspecified"
	}
}

func refuseCrewChatRead(w http.ResponseWriter, r *http.Request, project, session, code, reason string) {
	log.Printf("[CHAT_ACCESS] event=refused project=%s session=%s viewer=%s reason=%s", project, session, GetUserIDFromContext(r.Context()), reason)
	externalError(w, http.StatusForbidden, code, "You no longer have access to this chat.")
}

// crewChatRelayReason is the short why of a failed Mac call: the error the Mac or the relay gave, or that its reply was
// not the expected JSON.
func crewChatRelayReason(result crewChatResult) string {
	var body struct {
		Error string `json:"error"`
	}
	if result.Status == http.StatusOK {
		return "reply not readable"
	}
	if json.Unmarshal(result.Body, &body) == nil && body.Error != "" {
		if len(body.Error) > 160 {
			return body.Error[:160]
		}
		return body.Error
	}
	return "no error given"
}

// crewMacChatEmptySideData is the empty answer for a Mac chat's side-data reads, in each route's own shape.
func crewMacChatEmptySideData(session, part string) ([]byte, bool) {
	var body any
	switch part {
	case "tool-changes":
		body = vaultAppChangesResponse{Added: []string{}, Removed: []string{}}
	case "linked-helpers":
		body = map[string]any{"session_id": session, "helpers": []any{}}
	case "helper-events":
		body = map[string]any{"session_id": session, "events": []any{}}
	default:
		return nil, false
	}
	out, err := json.Marshal(body)
	return out, err == nil
}
