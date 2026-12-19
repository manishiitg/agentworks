package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/costobserver"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Real workspace HTTP and persisted registry/history, with only the paid model
// turn replaced. Pin the shared-tab decision across native chat and MCP.
func TestCrewSharedAgentsKeepExistingConversationAndAuthority(t *testing.T) {
	setAskThreadsForTest(t, false)
	testSharedAgentAuthority(t, false)
}

func TestIsolatedAskReplyAndRevocation(t *testing.T) {
	setAskThreadsForTest(t, false)
	testSharedAgentAuthority(t, true)
}

func testSharedAgentAuthority(t *testing.T, isolated bool) {
	// PLAT-746-820: real workspace preparation exceeded five seconds on the
	// build host, letting cleanup remove the model stub before delivery reached it.
	const deliveryTimeout = 30 * time.Second
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["work"]},{"id":"other","username":"other","role":"member","products":["work"]}]}`)
	f.api.projectActions = NewProjectActionDispatcher(f.api, f.api.agentProfiles)
	const callerRoot = "Crew/calling-team"
	if err := os.MkdirAll(filepath.Join(f.docs, callerRoot), 0700); err != nil {
		t.Fatal(err)
	}
	// A Crew's records live in its .agentworks/settings (PLAT-746-924).
	const callerState = callerRoot + "/.agentworks/settings"
	f.write(t, callerState+"/product.json", `{"schema_version":1,"product":"work","id":"calling","title":"Calling Team","session_id":"session-calling"}`)
	f.write(t, callerState+"/workflow.json", `{"id":"calling","label":"Calling Team","created_by":"other"}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "calling-team", ProjectID: "calling", OwnerID: "other", Shared: true, Private: true}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AUTH_SECRET", "shared-agent-fixture-signing-key")
	ctx := internalBotRequestContext(t.Context(), "owner")
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	create := func(person, key, name, purpose string) ProductConversationRecord {
		t.Helper()
		personCtx := internalBotRequestContext(t.Context(), person)
		binding, _, err := resolveConversationBindingForUser(personCtx, person, profile, key)
		if err != nil {
			t.Fatal(err)
		}
		record, err := defaultProductConversationRegistryStore().resolveOrCreate(personCtx, person, profile, binding, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = defaultProductConversationRegistryStore().setAgentIdentity(personCtx, person, "work", key, &name, &purpose, person); err != nil {
			t.Fatal(err)
		}
		return record
	}
	coach := create("owner", "team:chat:coach", "Coach", "Review a situation and suggest practical next steps.")
	private := create("owner", "team:chat:private", "Private planning", "Owner planning only.")
	if isolated {
		// Exercise the current linked Team route independently of the legacy
		// workspace/chats picker. Its own test below keeps every assertion.
		activateTestAccounts(t, "owner", "other")
		otherCtx := internalBotRequestContext(t.Context(), "other")
		caller, err := crewTriggerLinkCaller(callerRoot)(otherCtx)
		if err != nil {
			t.Fatal(err)
		}
		callerTab := create("other", "calling:chat:builder", "Private caller", "Prepare our own work.")
		caller.Chat = &codeChat{OwnerID: "other", Key: callerTab.ConversationKey, ID: callerTab.ConversationKey, SessionID: callerTab.SessionID}
		testLinkedAskReply(t, f, ctx, otherCtx, caller, callerTab, coach, private, true)
		return
	}
	reg := &recordingRegistrar{}
	owner := &UserClaims{UserID: "owner", Username: "Owner"}
	if err := f.api.registerDashboardTools(reg, "owner", externalCommandCrewRoot, owner); err != nil {
		t.Fatal(err)
	}
	projectRecordedCatalog(t, reg)
	// The colleague works in the project as a User (bots are removed, #8197); the selection keeps the history boundary
	// of the shared tab.
	coachBot := func(on bool) {
		t.Helper()
		if on {
			shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
		} else {
			stopCrewUsersForTest(t, externalCommandCrewRoot)
		}
	}
	activateTestAccounts(t, "other")
	coachBot(true)
	if err := defaultProjectOwners().SetAudience("work", "test-team", true, []string{"other"}, []string{coach.ConversationKey}); err != nil {
		t.Fatal(err)
	}
	if got := crewSharedAgentKeys(externalCommandCrewRoot); len(got) != 1 || got[0] != coach.ConversationKey {
		t.Fatalf("native selection: %v", got)
	}
	reader := &UserClaims{UserID: "other", Username: "Colleague", AccessToken: &accesstokens.Token{Scopes: []string{"crews:read", "crews:run", "dashboards:read"}, CrewIDs: []string{"team"}}}
	call := func(action string, extra map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		args := map[string]any{"action": action, "workspace_id": "work:team"}
		for k, v := range extra {
			args[k] = v
		}
		w := httptest.NewRecorder()
		body, _ := json.Marshal(map[string]any{"name": "workspace", "arguments": args})
		req := httptest.NewRequest(http.MethodPost, "/api/external/v1/call", strings.NewReader(string(body)))
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, reader))
		f.api.handleExternalCall(w, req)
		return w
	}
	{
		w := call("chats", nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Coach") || !strings.Contains(w.Body.String(), "practical next steps") || strings.Contains(w.Body.String(), "Private planning") || strings.Contains(w.Body.String(), "provider_connections") {
			t.Fatalf("filtered list: %d %s", w.Code, w.Body.String())
		}
	}
	// The agent retains old context; shared readers see only the current sharing period.
	since := crewSharedAgentSince(externalCommandCrewRoot, coach.ConversationKey)
	if since.IsZero() {
		t.Fatal("sharing did not establish a history boundary")
	}
	if err := defaultProjectOwners().SetAudience("work", "test-team", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := crewSharedAgentSince(externalCommandCrewRoot, coach.ConversationKey); !got.Equal(since) {
		t.Fatal("audience edit reset the continuously shared history")
	}
	// PLAT-856-509: a sender reads only their own exchange with the shared agent: not the owner's words in that tab,
	// not another sender's message.
	transcript := fmt.Sprintf(`{"ui_events":[{"sequence":1,"timestamp":%q,"type":"user_message","data":{"data":{"content":"Private earlier context"}}},{"sequence":2,"timestamp":%q,"type":"user_message","data":{"data":{"content":"Shared owner context"}}},{"sequence":3,"timestamp":%q,"type":"user_message","data":{"data":{"content":"internal envelope","metadata":{"turn_id":"t-other","source":"agent_message","sender_label":"Colleague","sender_user_id":"other","display_content":"Please review this"}}}},{"sequence":4,"timestamp":%q,"type":"unified_completion","data":{"data":{"final_result":"Reviewed for you","metadata":{"turn_id":"t-other"}}}},{"sequence":5,"timestamp":%q,"type":"user_message","data":{"data":{"content":"third envelope","metadata":{"turn_id":"t-third","source":"agent_message","sender_label":"Third","sender_user_id":"third","display_content":"Third person's note"}}}}]}`, since.Add(-time.Hour).Format(time.RFC3339Nano), since.Format(time.RFC3339Nano), since.Format(time.RFC3339Nano), since.Format(time.RFC3339Nano), since.Format(time.RFC3339Nano))
	f.write(t, externalCommandCrewState+"/builder/conversation/2026-10-24/session-"+coach.SessionID+"-conversation.json", transcript)
	{
		w := call("read_chat", map[string]any{"chat_id": coach.ConversationKey})
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, "Private earlier context") || strings.Contains(body, "Shared owner context") || strings.Contains(body, "Third person's note") || strings.Contains(body, `"role":"you"`) || !strings.Contains(body, `"sender":"Colleague"`) || !strings.Contains(body, "Please review this") || !strings.Contains(body, "Reviewed for you") || strings.Contains(body, "internal envelope") {
			t.Fatalf("shared transcript: %d %s", w.Code, w.Body.String())
		}
		w = call("read_chat", map[string]any{"chat_id": private.ConversationKey})
		if w.Code < 400 {
			t.Fatalf("unselected history: %s", w.Body.String())
		}
	}
	if w := call("read_chat", map[string]any{"session_id": coach.SessionID}); w.Code != 200 || strings.Contains(w.Body.String(), "Shared owner context") || !strings.Contains(w.Body.String(), "Please review this") {
		t.Fatalf("session read must use the same shared transcript: %d %s", w.Code, w.Body.String())
	}
	otherCtx := internalBotRequestContext(t.Context(), "other")
	address := "workspace:work:team/agent/" + coach.ConversationKey
	peer, err := resolveTriggerTarget(otherCtx, GetUserFromContext(otherCtx), address)
	if err != nil || peer.Chat == nil || peer.Chat.SessionID != coach.SessionID {
		t.Fatalf("Builder agent address did not resolve the same existing tab: %+v %v", peer.Chat, err)
	}
	directory, err := listAgentDirectory(otherCtx, GetUserFromContext(otherCtx))
	if err != nil {
		t.Fatal(err)
	}
	directoryJSON, _ := json.Marshal(directory)
	if !strings.Contains(string(directoryJSON), address) || strings.Contains(string(directoryJSON), "Private planning") {
		t.Fatalf("Builder agent directory: %s", directoryJSON)
	}
	// The list says how each Crew relates to the person: shared with them, and "this Crew" when asked from inside it (owner, 7 Nov).
	relationOf := func(c context.Context) string {
		d, err := listAgentDirectory(c, GetUserFromContext(c))
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range d["agents"].([]map[string]interface{}) {
			if row["kind"] == "crew" && row["crew_id"] == "team" {
				relation, _ := row["relation"].(string)
				return relation
			}
		}
		return ""
	}
	if got, here := relationOf(otherCtx), relationOf(withDirectoryThisCrew(otherCtx, externalCommandCrewRoot)); got != "shared" || here != "this_crew" {
		t.Fatalf("directory relation: shared=%q this=%q", got, here)
	}
	privatePeer := agentMessageEndpoint{UserID: "owner", Kind: triggerCallerCrew, ID: "team", Profile: "work", Path: externalCommandCrewRoot, ChatKey: private.ConversationKey, Session: private.SessionID}
	for _, send := range []bool{false, true} {
		if err := f.api.externalAuthorizeMessagePeer(context.WithValue(otherCtx, UserContextKey, reader), reader, privatePeer, send); err == nil {
			t.Fatalf("unselected owner tab admitted send=%t", send)
		}
	}
	for _, action := range []string{"stop", "close_chat", "rename_chat"} {
		w := call(action, map[string]any{"chat_id": coach.ConversationKey, "name": "Takeover"})
		if w.Code < 400 {
			t.Fatalf("shared recipient acquired %s: %s", action, w.Body.String())
		}
	}
	modelArgs := map[string]any{"workspace_id": "work:team", "action": "set", "scope": "tab", "chat_id": coach.ConversationKey, "engine": ""}
	if response := codeReviewCall(f.api, reader, "models", modelArgs); response.Code != http.StatusForbidden {
		t.Fatalf("shared recipient changed a model: %d %s", response.Code, response.Body)
	}
	// Read/run consent can use agents but cannot edit even the caller's own project.
	reader.UserID = "owner"
	for _, action := range []string{"open_chat", "rename_chat", "stop", "chat_tool", "update"} {
		w := call(action, map[string]any{"chat_id": "coach", "name": "New name", "tool_name": "perform_ui_action", "changes": map[string]any{"purpose": "Changed"}})
		if w.Code < 400 {
			t.Fatalf("run-only connection acquired owner action %s: %s", action, w.Body.String())
		}
	}
	body, _ := json.Marshal(map[string]any{"workspace": externalCommandCrewRoot, "action": "create", "description": testPageDescription, "icon": testPageIcon, "image": testPageImage, "dashboard_id": "unauthorized", "title": "Unauthorized", "files": map[string]string{"index.tsx": "export default function Page(){return null}"}})
	dashboardRequest := httptest.NewRequest(http.MethodPost, "/api/dashboards", strings.NewReader(string(body)))
	dashboardRequest = dashboardRequest.WithContext(context.WithValue(dashboardRequest.Context(), UserContextKey, reader))
	dashboardResponse := httptest.NewRecorder()
	f.api.handleDashboards(dashboardResponse, dashboardRequest)
	if dashboardResponse.Code != 403 {
		t.Fatalf("run-only connection acquired dashboard authoring: %d %s", dashboardResponse.Code, dashboardResponse.Body.String())
	}
	reader.UserID = "other"
	delivered := make(chan string, 2)
	publishedSession := ""
	old := agentMessageTurn
	// A product Ask is Run mode; a subsequent addressed Bridge message
	// keeps its separate agent admission. Do not confuse those entry points.
	expectProductAsk := true
	agentMessageTurn = func(_ *StreamingAPI, ctx context.Context, req map[string]interface{}, session, user string) (internalSessionTurnResult, error) {
		// One agent, one chat (#3469): another person's ask runs in the agent's own chat.
		if session != coach.SessionID || user != "owner" {
			return internalSessionTurnResult{}, fmt.Errorf("ask ran outside the agent's own chat: %s %s", session, user)
		}
		publishedSession = session
		if restricted, _ := req["crew_ask_read_only"].(bool); restricted != expectProductAsk {
			return internalSessionTurnResult{}, fmt.Errorf("wrong product-Ask/Bridge mode: restricted=%t product_ask=%t", restricted, expectProductAsk)
		}
		actor := costobserver.AttributionFromContext(ctx).ActorID
		if actor != "other" {
			return internalSessionTurnResult{}, fmt.Errorf("wrong caller cost attribution %q", actor)
		}
		delivered <- session
		return internalSessionTurnResult{}, nil
	}
	t.Cleanup(func() { agentMessageTurn = old })
	var receipt map[string]any
	for n := range 2 {
		w := call("ask", map[string]any{"chat_id": coach.ConversationKey, "message": "Please help with this feedback.", "submission_id": fmt.Sprintf("shared-agent-message-%d", n)})
		if w.Code != 200 {
			t.Fatalf("send %d: %d %s", n, w.Code, w.Body.String())
		}
		select {
		case <-delivered:
		case <-time.After(deliveryTimeout):
			t.Fatal("message did not reach the agent's own chat")
		}
		_ = json.Unmarshal(w.Body.Bytes(), &receipt)
	}
	expectProductAsk = false
	// A different hosted Crew reaches the same agent through the native path.
	caller, err := crewTriggerLinkCaller(callerRoot)(otherCtx)
	if err != nil {
		t.Fatal(err)
	}
	callerTab := create("other", "calling:chat:builder", "Private caller", "Prepare our own work.")
	caller.Chat = &codeChat{OwnerID: "other", Key: callerTab.ConversationKey, ID: callerTab.ConversationKey, SessionID: callerTab.SessionID}
	contactPair := agentConversation{Endpoints: [2]agentMessageEndpoint{callerMessageEndpoint("other", caller), targetMessageEndpoint("other", peer)}}
	if err := f.api.recheckAgentMessageAdmission(ctx, contactPair, agentMessage{From: 1}); err != nil {
		t.Fatalf("shared agent could not reply to its private caller: %v", err)
	}
	if _, err := f.api.sendAgentMessage(otherCtx, "other", caller, peer, "Please review our feedback.", "", "hosted-crew-shared-agent"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-delivered:
	case <-time.After(deliveryTimeout):
		t.Fatal("hosted Crew did not reach the same existing tab")
	}
	var contact agentConversation
	deadline := time.Now().Add(deliveryTimeout)
	for time.Now().Before(deadline) {
		agentMessageMu.Lock()
		store, err := readAgentMessageStore(ctx)
		agentMessageMu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range store.Conversations {
			if c.ID == receipt["inbox_id"] {
				contact = c
			}
		}
		if len(contact.Messages) > 0 && contact.Messages[0].Delivery == "delivered" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(contact.Messages) == 0 || contact.Endpoints[0].UserID != "other" || contact.Endpoints[1].Session != publishedSession {
		t.Fatalf("wrong attributed contact: %+v", contact)
	}
	// Removing the selected agent invalidates old reply addresses and pending delivery.
	if err := defaultProjectOwners().SetAudience("work", "test-team", true, []string{"other"}, nil); err != nil {
		t.Fatal(err)
	}
	coachBot(false)
	if err := f.api.recheckAgentMessageAdmission(ctx, contactPair, agentMessage{From: 1}); err == nil {
		t.Fatal("shared agent retained reply access after unsharing")
	}
	if err := f.api.recheckAgentMessageAdmission(ctx, contact, contact.Messages[0]); err == nil {
		t.Fatal("queued work retained revoked agent grant")
	}
	for _, action := range []string{"ask", "read_chat"} {
		if w := call(action, map[string]any{"chat_id": coach.ConversationKey, "message": "old contact"}); w.Code < 400 {
			t.Fatalf("revoked %s: %s", action, w.Body.String())
		}
	}
	if _, err := f.api.sendAgentMessage(internalBotRequestContext(ctx, "other"), "other", externalCrewCaller(&UserClaims{UserID: "other", Username: "Colleague"}), triggerTarget{}, "old inbox", contact.ID, "revoked-reply"); err == nil {
		t.Fatal("old inbox retained selected-tab authority")
	}
	coachBot(true)
	if err := defaultProjectOwners().SetAudience("work", "test-team", true, []string{"other"}, []string{coach.ConversationKey}); err != nil {
		t.Fatal(err)
	}
	if got := crewSharedAgentSince(externalCommandCrewRoot, coach.ConversationKey); !got.After(since) {
		t.Fatal("re-sharing did not start a fresh history boundary")
	}
	if w := call("read_chat", map[string]any{"chat_id": coach.ConversationKey}); w.Code != 200 || strings.Contains(w.Body.String(), "Shared owner context") {
		t.Fatalf("re-shared history: %d %s", w.Code, w.Body.String())
	}
	if got := f.read(t, externalCommandCrewState+"/builder/conversation/2026-10-24/session-"+coach.SessionID+"-conversation.json"); !strings.Contains(got, "Private earlier context") {
		t.Fatal("sharing changed the original agent context")
	}

	testLinkedAskReply(t, f, ctx, otherCtx, caller, callerTab, coach, private, false)
}

func testLinkedAskReply(t *testing.T, f *externalToolsFixture, ctx, otherCtx context.Context, caller triggerLinkCaller, callerTab, coach, private ProductConversationRecord, isolated bool) {
	const deliveryTimeout = 30 * time.Second
	const callerRoot = "Crew/calling-team"
	const callerState = callerRoot + "/.agentworks/settings"
	old := agentMessageTurn
	t.Cleanup(func() { agentMessageTurn = old })
	// PLAT-746-820: network-visible Team agents are reachable from a linked
	// private Crew chat, with replies bound to that exact originating chat.
	// Keep the fixture's state root: it holds both registered Crew owners.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	// From inside a Crew, another Team's agents are reachable only when that Team's Crew is linked (owner, 19 Nov).
	f.write(t, callerState+"/workflow.json", `{"id":"calling","label":"Calling Team","created_by":"other","linked_projects":["`+externalCommandCrewRoot+`"]}`)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}}
	team.Agents = crewTeamAgentFixtures("team", map[string]map[string]bool{"owner": {coach.ConversationKey: true, private.ConversationKey: false}})
	for id, row := range team.Agents {
		if row.ChatKey == coach.ConversationKey {
			row.Shared = true
			row.Name = "Coach"
			row.Place = "server"
			team.Agents[id] = row
		}
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	team = mustReadCrewTeam(t, "team")
	shared, _ := team.registeredAgent("owner", coach.ConversationKey)
	privateAgent, _ := team.registeredAgent("owner", private.ConversationKey)
	directoryHas := func(id string) bool {
		t.Helper()
		out, err := listAgentDirectory(withDirectoryThisCrew(otherCtx, callerRoot), GetUserFromContext(otherCtx))
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range out["agents"].([]map[string]interface{}) {
			if row["agent_id"] == id {
				return true
			}
		}
		return false
	}
	if !directoryHas(shared.ID) || directoryHas(privateAgent.ID) {
		t.Fatal("directory visibility differs from Team privacy")
	}
	// PLAT-746-1034: the exact agent: address offered in discovery must also
	// resolve through the CLI/MCP messages target parser, not a UI-only alias.
	teamAddress := crewTeamAgentAddress("team", shared.ID)
	target, err := f.api.externalMessageTarget(otherCtx, &UserClaims{UserID: "other", AccessToken: &accesstokens.Token{Scopes: []string{"messages:read", "messages:send"}}}, map[string]any{"target": teamAddress})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.resolveTeamAgentTarget(otherCtx, target, privateAgent.ID); err == nil {
		t.Fatal("private Team agent was admitted")
	}
	if isolated {
		setAskThreadsForTest(t, true)
	}
	turns := make(chan string, 4)
	agentMessageTurn = func(_ *StreamingAPI, _ context.Context, _ map[string]interface{}, session, _ string) (internalSessionTurnResult, error) {
		turns <- session
		return internalSessionTurnResult{}, nil
	}
	// Addressed peer threads use the current named source registration;
	// the earlier product Ask entry point above deliberately does not.
	productCaller := caller
	sourceAgent, err := f.api.registerHostedBridgeChat(otherCtx, "other", hostedBridgeBinding{Profile: crewProfileID, Project: "calling", Chat: callerTab.ConversationKey})
	if err != nil {
		t.Fatal(err)
	}
	origin := f.api.agentMessageCallerRole(callerMessageEndpoint("other", caller))
	caller.BridgeOrigin, caller.BridgeHosted, caller.NamedAgentID = &origin, sourceAgent.Hosted, sourceAgent.ID
	caller.Stamp, caller.OwnerAuthority = triggerCaller{Type: triggerCallerUser, ID: "other"}, true
	result, err := f.api.sendAgentMessage(agentTaskSendContext(otherCtx, "", true), "other", caller, target, "Ask across the network", "", "team-cross-crew")
	if err != nil {
		t.Fatal(err)
	}
	thread := ""
	select {
	case session := <-turns:
		thread = session
		if session == "" || (session == coach.SessionID) == isolated {
			t.Fatalf("unexpected Ask session (isolated=%t)", isolated)
		}
	case <-time.After(deliveryTimeout):
		t.Fatal("Team delivery did not reach target")
	}
	inbox := result["inbox_id"].(string)
	replyKey := coach.ConversationKey
	if isolated {
		saved, _, ok, err := callerAgentMailboxConversation(otherCtx, inbox, "other", caller)
		if err != nil || !ok || !boundAskThread(saved.Endpoints[1]) {
			t.Fatalf("missing isolated binding: %v", err)
		}
		replyKey = saved.Endpoints[1].ChatKey
		// Verify the approval continuation addresses this real published
		// inbox and no other session, before replying through its binding.
		call := &crewFunctionCall{CallerInboxID: inbox, CallerSessionID: thread, RequestedBy: "other", CallerAskReadOnly: true}
		session, owner, resume, reason := f.api.buildFunctionApprovalResumeRequest(otherCtx, call, "Approved")
		if reason != "" || session != thread || owner != "owner" || resume.AgentMessageInbox != inbox || !resume.CrewAskReadOnly || resume.AskedBy != "other" {
			t.Fatal("approval lost isolated reply binding")
		}
		call.CallerSessionID = coach.SessionID
		if _, _, _, reason := f.api.buildFunctionApprovalResumeRequest(otherCtx, call, "Approved"); reason == "" {
			t.Fatal("approval woke Main")
		}
		if askThreadParent(replyKey, thread) != coach.ConversationKey {
			t.Fatal("lost agent identity")
		}
		if messageEndpointMatches(saved.Endpoints[1], "owner", triggerLinkCaller{Chat: &codeChat{Key: coach.ConversationKey, SessionID: coach.SessionID}}) {
			t.Fatal("main claimed reply")
		}
	}
	receiver := triggerLinkCaller{Stamp: triggerCaller{Type: triggerCallerCrew, ProfileID: crewProfileID, ID: "team"}, Path: externalCommandCrewRoot, Chat: &codeChat{OwnerID: "owner", Key: replyKey, SessionID: thread}}
	// #2881: a turn answering another person's ask replies only in its admitted inbox and never borrows the owner's
	// reach, even in the owner's own chat (#3469).
	replyTools := &recordingRegistrar{}
	resolveReply := func(context.Context) (triggerLinkCaller, error) { return receiver, nil }
	if err := f.api.registerAgentMessagingTools(replyTools, "owner", thread, QueryRequest{AgentMessageInbox: inbox, AgentMessageFromOtherPerson: true}, resolveReply, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := replyTools.tools["send_message"].exec(ctx, map[string]any{"inbox_id": inbox, "message": "Reply to the private caller", "submission_id": "team-reply"}); err != nil {
		t.Fatal(err)
	}
	if _, err := replyTools.tools["send_message"].exec(ctx, map[string]any{"target": bridgeChatAddress("owner", "work", "team", private.ConversationKey), "message": "Must not borrow owner reach"}); err == nil || !strings.Contains(err.Error(), "admitted AgentBridge thread") {
		t.Fatalf("isolated reply borrowed the owner's other private agent: %v", err)
	}
	// Hidden side sessions resolve bare names against public rows only.
	// The private label must be indistinguishable from a name that does not
	// exist. Exact private addresses are rejected by the inbox gate above.
	_, privateErr := replyTools.tools["send_message"].exec(ctx, map[string]any{"target": "Private planning", "message": "Must not reveal private labels"})
	if isolated {
		_, missingErr := replyTools.tools["send_message"].exec(ctx, map[string]any{"target": "No such agent", "message": "Must not reveal private labels"})
		if privateErr == nil || missingErr == nil || !strings.Contains(privateErr.Error(), "No reachable agent") || privateErr.Error() != missingErr.Error() {
			t.Fatal("private name distinguishable from missing target")
		}
	} else if privateErr == nil || !strings.Contains(privateErr.Error(), "admitted AgentBridge thread") {
		t.Fatalf("main reply searched the owner's private names: %v", privateErr)
	}

	// The reply stays in the admitted inbox and arrives as a new message in
	// the asker's own original chat, without granting the publisher Crew access.
	got, err := f.api.readAgentMessages(otherCtx, "other", caller, inbox, 0, 30, 0)
	if err != nil || !strings.Contains(fmt.Sprint(got), "Reply to the private caller") {
		t.Fatalf("published reply missing from admitted inbox: %v %v", got, err)
	}
	select {
	case session := <-turns:
		if session != callerTab.SessionID {
			t.Fatalf("reply did not reach original asker chat: %s", session)
		}
	case <-time.After(deliveryTimeout):
		t.Fatal("reply did not arrive in the asker's original chat")
	}
	contact, _, found, err := callerAgentMailboxConversation(otherCtx, inbox, "other", caller)
	if err != nil || !found {
		t.Fatalf("admitted published inbox missing: %v", err)
	}
	forged := contact
	forged.Endpoints[1].ReplyInbox = "another-inbox"
	if recheckAgentConversationContact(ctx, forged) == nil {
		t.Fatal("published reply escaped its admitted inbox")
	}
	forged = contact
	forged.Endpoints[1].PublishedAsker = "another-person"
	if recheckAgentConversationContact(ctx, forged) == nil {
		t.Fatal("published reply changed its asker")
	}
	// A member's own chat in the owner's Crew is reachable, so the Crew owner
	// no longer pins the identity; the chat's real owner must still match.
	forged = contact
	forged.Endpoints[1].UserID = "other"
	if recheckAgentConversationContact(ctx, forged) == nil {
		t.Fatal("published thread claimed someone else's chat")
	}
	forged = contact
	forged.Endpoints[0].Guest = "another-person"
	if recheckAgentConversationContact(ctx, forged) == nil {
		t.Fatal("a runtime owner substituted for the admitted human asker")
	}
	wrong := productCaller
	wrong.Chat = &codeChat{Key: "calling:chat:someone-else", SessionID: "another-session"}
	if _, err := f.api.readAgentMessages(otherCtx, "other", wrong, inbox, 0, 30, 0); err == nil {
		t.Fatal("another chat read the private reply inbox")
	}
	// Hiding an agent invalidates both existing replies and queued delivery,
	// even though the caller remains a member of the Team.
	pair := agentConversation{Endpoints: [2]agentMessageEndpoint{callerMessageEndpoint("other", caller), targetMessageEndpoint("other", target)}}
	if err := f.api.recheckAgentMessageAdmission(otherCtx, pair, agentMessage{From: 0}); err != nil {
		t.Fatalf("allowed queued Team message: %v", err)
	}
	if err := updateCrewTeamRegisteredAgent("team", "owner", shared.ID, func(a *crewTeamRegisteredAgent) { a.InTeam = false; a.Shared = false }); err != nil {
		t.Fatal(err)
	}
	if directoryHas(shared.ID) {
		t.Fatal("hidden Team agent remained listed")
	}
	if err := requireLinkedOwnCrew(otherCtx, "other", caller, target); err == nil {
		t.Fatal("stale target bypassed visibility at link admission")
	}
	if err := f.api.recheckAgentMessageAdmission(otherCtx, pair, agentMessage{From: 0}); err == nil {
		t.Fatal("queued send bypassed agent privacy")
	}
	if _, err := f.api.sendAgentMessage(ctx, "owner", receiver, triggerTarget{}, "Hidden reply", inbox, "team-hidden"); err == nil {
		t.Fatal("existing reply bypassed agent privacy")
	}
	if err := updateCrewTeamRegisteredAgent("team", "owner", shared.ID, func(a *crewTeamRegisteredAgent) { a.InTeam = true; a.Shared = true }); err != nil {
		t.Fatal(err)
	}
	// Membership loss removes discovery and invalidates existing reply contacts.
	stopCrewUsersForTest(t, externalCommandCrewRoot)
	team.People = nil
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	if directoryHas(shared.ID) {
		t.Fatal("non-member directory retained Team agent")
	}
	if _, err := f.api.resolveTeamAgentTarget(otherCtx, target, shared.ID); err == nil {
		t.Fatal("removed member could send")
	}
	if _, err := f.api.readAgentMessages(otherCtx, "other", caller, inbox, 0, 30, 0); err == nil {
		t.Fatal("a leaver read the published reply inbox")
	}
	if _, err := f.api.sendAgentMessage(ctx, "owner", receiver, triggerTarget{}, "Late reply", inbox, "team-revoked"); err == nil {
		t.Fatal("reply bypassed membership revocation")
	}

	// An offline source is never rerouted.
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	team.Name = "Example"
	team.People = []crewTeamPerson{{UserID: "other"}}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "offline-source-pair", PeerProjectID: "source-mac"}); err != nil {
		t.Fatal(err)
	}
	probe := agentConversation{ID: "no-home-probe", Endpoints: [2]agentMessageEndpoint{callerMessageEndpoint("other", caller), targetMessageEndpoint("other", target)}}
	if _, changed, err := f.api.routePublishedAgentMessage(otherCtx, probe, agentMessage{From: 0}, probe.Endpoints[0], probe.Endpoints[1], "owner_mac"); err != nil || changed {
		t.Fatalf("an offline ask was rerouted: changed=%t err=%v", changed, err)
	}
	// #3194: an agent offline under the grace is only Away; the ask waits for it and is never rerouted.
	started := crewServerStartedAt
	t.Cleanup(func() { crewServerStartedAt = started })
	crewServerStartedAt = time.Now()
	if away, err := crewTeamAskTarget(otherCtx, "other", target, ""); err != nil || away.CrewID != target.CrewID || away.TeamAgentID != target.TeamAgentID {
		t.Fatalf("an Away source was rerouted: %+v err=%v", away, err)
	}
	// Past the grace nothing is sent until the caller chooses wait; nothing answers for the agent instead.
	crewServerStartedAt = time.Now().Add(-time.Hour)
	var choice crewTeamOfflineChoiceNeeded
	if _, err := crewTeamAskTarget(otherCtx, "other", target, ""); !errors.As(err, &choice) || choice.Readable {
		t.Fatalf("a long-offline ask was sent without the caller's choice, or offered an unsynced chat: %v", err)
	}
	if kept, err := crewTeamAskTarget(otherCtx, "other", target, "wait"); err != nil || kept.CrewID != target.CrewID || kept.TeamAgentID != target.TeamAgentID {
		t.Fatalf("wait did not keep the real agent: %+v err=%v", kept, err)
	}
	if _, err := crewTeamAskTarget(otherCtx, "other", target, "copy"); err == nil {
		t.Fatal("the removed copy choice was accepted")
	}
}

// PLAT-746-1024: an ask to a long-offline agent must not fall through to the maker's native chat.
func TestTeamOfflineAskWaitsForTheCallersChoice(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}, Agents: crewTeamAgentFixtures("team", map[string]map[string]bool{"owner": {"helper": true}})}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "offline-owner-pair", PeerProjectID: "owner-local-team"}); err != nil {
		t.Fatal(err)
	}
	var id string
	for key, a := range team.Agents {
		if a.InTeam {
			id = key
			break
		}
	}
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "other"})
	target, err := crewTeamBridgeTarget(ctx, "other", crewTeamAgentAddress("team", id))
	if err != nil {
		t.Fatal(err)
	}
	started := crewServerStartedAt
	t.Cleanup(func() { crewServerStartedAt = started })
	crewServerStartedAt = time.Now().Add(-time.Hour) // offline past the Away grace (#3194)
	if _, err = crewTeamAskTarget(ctx, "other", target, ""); err == nil {
		t.Fatalf("a long-offline ASK was sent without the caller's choice: twin=%v target=%+v rows=%+v", crewRelayTwin("team"), target, crewTeamReachableIn(ctx, team, "other"))
	}
	// Ordinary direct mail is never redirected.
	endpoint := targetMessageEndpoint("other", target)
	if _, changed, err := f.api.routePublishedAgentMessage(ctx, agentConversation{}, agentMessage{}, agentMessageEndpoint{UserID: "other"}, endpoint, "owner_mac"); err != nil || changed {
		t.Fatal("direct mail redirected", err)
	}
}

// #8197 (owner, 15 Dec 10:03, "Pair vs Share"): two separate choices per agent. Pair (Whole Team or chosen people)
// reads and types in its chat (pairAllows) and may message it; "Let the Team ask it" (Shared) lets every teammate find
// and message it (crewTeamReachRow, crewTeamMessageAdmits) without reading the chat. Anyone else is refused with
// reason=not_shared. Its own person always reaches it. The one-off move: Shared stays Share on, a live Pair session
// becomes the Pair, everything else private.
func TestAgentAudienceGatesAndMove(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","role":"member","products":["work"]},{"id":"chosen","username":"chosen","role":"member","products":["work"]},{"id":"other","username":"other","role":"member","products":["work"]}]}`)
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "chosen"}, {UserID: "other"}}, Agents: map[string]crewTeamRegisteredAgent{}}
	agent := func(id string, set func(*crewTeamRegisteredAgent)) crewTeamRegisteredAgent {
		a := crewTeamRegisteredAgent{ID: id, OwnerID: "owner", Name: "Helper " + id, Tab: id, ChatKey: "team:chat:" + id}
		set(&a)
		team.Agents[id] = a
		return a
	}
	onlyMe := agent("only-me", func(a *crewTeamRegisteredAgent) { a.setAudience(crewTeamAudienceOnlyMe, nil) })
	chosen := agent("chosen-people", func(a *crewTeamRegisteredAgent) { a.setAudience(crewTeamAudienceChosen, []string{"chosen"}) })
	whole := agent("whole-team", func(a *crewTeamRegisteredAgent) { a.setAudience(crewTeamAudienceWholeTeam, nil) })
	askOnly := agent("team-can-ask", func(a *crewTeamRegisteredAgent) { a.Shared = true })
	if !crewTeamReachOpen(team, "chosen") || !crewTeamReachOpen(team, "other") {
		t.Fatal("fixture must admit both teammates to the Team")
	}
	now := time.Now().UTC()
	for _, c := range []struct {
		name      string
		a         crewTeamRegisteredAgent
		viewer    string
		readType  bool
		askable   bool
		logReason string
	}{
		{"chosen person works in it", chosen, "chosen", true, true, ""},
		{"a teammate not chosen is refused", chosen, "other", false, false, "reason=not_shared"},
		{"whole team pair admits any current member", whole, "other", true, true, ""},
		{"only me refuses others", onlyMe, "chosen", false, false, "reason=not_shared"},
		{"team can ask it: asks, never reads", askOnly, "other", false, true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := team.pairAllows(c.a.ID, c.viewer, now); got != c.readType {
				t.Fatalf("read/type (pairAllows) = %t, want %t", got, c.readType)
			}
			if got := crewTeamReachRow(team, c.viewer, c.a); got != c.askable {
				t.Fatalf("find (crewTeamReachRow) = %t, want %t", got, c.askable)
			}
			t.Setenv(featureflags.RingEnv, featureflags.RingTest)
			var logs strings.Builder
			prev := log.Writer()
			log.SetOutput(&logs)
			err := crewTeamMessageAdmits(team, c.a, c.viewer, "test")
			log.SetOutput(prev)
			if (err == nil) != c.askable || c.logReason != "" && !strings.Contains(logs.String(), c.logReason) {
				t.Fatalf("message (crewTeamMessageAdmits) err=%v, want allowed=%t with %q in %q", err, c.askable, c.logReason, logs.String())
			}
			if err := crewTeamMessageAdmits(team, c.a, "owner", "test"); err != nil {
				t.Fatalf("its own person was refused: %v", err)
			}
		})
	}

	// The one-off move (company_teams on): Shared stays Share on (and stops being a Whole Team pair), In team alone
	// becomes private, a live Pair session becomes the Pair.
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	raw := []byte(`{"agents":{},"pairs":{"was-paired":{"scope":"chosen","people":["chosen"]},"was-paired-all":{"scope":"whole_team"}}}`)
	old := crewTeam{ProjectID: "mac-only", OwnerID: "owner", On: true, Agents: map[string]crewTeamRegisteredAgent{
		"was-shared":     {ID: "was-shared", OwnerID: "owner", Place: "mac", InTeam: true, Shared: true},
		"was-team":       {ID: "was-team", OwnerID: "owner", Place: "mac", InTeam: true},
		"was-paired":     {ID: "was-paired", OwnerID: "owner", Place: "mac", InTeam: true},
		"was-paired-all": {ID: "was-paired-all", OwnerID: "owner", Place: "mac"},
	}}
	moved := old.withSharingModel(crewTeamSavedPairs(raw, old))
	if moved.SharingModel != crewTeamSharingModel {
		t.Fatalf("the moved record was not marked: %d", moved.SharingModel)
	}
	for id, want := range map[string]struct {
		pair   string
		shared bool
	}{
		"was-shared":     {crewTeamAudienceOnlyMe, true},
		"was-team":       {crewTeamAudienceOnlyMe, false},
		"was-paired":     {crewTeamAudienceChosen, false},
		"was-paired-all": {crewTeamAudienceWholeTeam, false},
	} {
		if got := moved.Agents[id]; got.audience() != want.pair || got.Shared != want.shared {
			t.Fatalf("%s moved to pair=%s shared=%t, want %+v", id, got.audience(), got.Shared, want)
		}
	}
	if again := moved.withSharingModel(nil); again.Agents["was-paired-all"].audience() != crewTeamAudienceWholeTeam {
		t.Fatal("a moved record was moved again")
	}
}
