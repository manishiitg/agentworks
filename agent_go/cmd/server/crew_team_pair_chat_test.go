package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// Protects #4863 / #8197 access rules: typing in an agent's chat admits only the people it is shared with (chosen
// people or the whole Team) with interactive website claims, refuses Only me / non-chosen / owner-only slash commands /
// terminal agents, and enforces own-only queued cancellation.
func TestCrewTeamPairChatAdmissionAndOwnQueueCancel(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"priya","username":"priya","role":"member","products":["work"]},
		{"id":"sam","username":"sam","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]}
	]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "pair-proj", OwnerID: "owner", ProjectID: "pair-proj", Users: []string{"priya", "sam"}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	team := crewTeam{
		ProjectID: "pair-proj",
		OwnerID:   "owner",
		Name:      "Example",
		On:        true,
		People:    []crewTeamPerson{{UserID: "priya"}, {UserID: "sam"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-pair": {
				ID:      "team-agent-pair",
				OwnerID: "owner",
				Tab:     "helper",
				ChatKey: "pair-proj:chat:helper",
				Name:    "Checkout refactor",
				Place:   "server",
				// Chosen people (#8197): shared with priya only.
				People: []string{"priya"},
				Rule:   crewTeamAgentRule{},
			},
			"team-agent-full": {
				ID:      "team-agent-full",
				OwnerID: "owner",
				Tab:     "reader",
				ChatKey: "pair-proj:chat:reader",
				Name:    "Reader",
				Place:   "server",
				InTeam:  true,
				Rule:    crewTeamAgentRule{},
			},
			"team-agent-term": {
				ID:      "team-agent-term",
				OwnerID: "owner",
				Tab:     "term",
				ChatKey: "pair-proj:chat:term",
				Name:    "Terminal",
				Kind:    "terminal",
				Place:   "mac",
				InTeam:  true,
				Rule:    crewTeamAgentRule{},
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	reqAs := func(uid, username string, token bool) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/crew-teams/pair-proj/pair-send", nil)
		claims := &UserClaims{UserID: uid, Username: username, Provider: "web"}
		if token {
			claims.AccessToken = &accesstokens.Token{}
		}
		return r.WithContext(context.WithValue(r.Context(), UserContextKey, claims))
	}

	// Chosen teammate admitted on Chat together.
	admitted, status, code, reason := admitCrewPairChat(reqAs("priya", "priya", false), "pair-proj", "team-agent-pair")
	if status != 0 || admitted.senderID != "priya" || admitted.ownerID != "owner" {
		t.Fatalf("expected chosen teammate admitted, got status=%d code=%s reason=%q admitted=%+v", status, code, reason, admitted)
	}
	// API token refused.
	if _, status, code, _ := admitCrewPairChat(reqAs("priya", "priya", true), "pair-proj", "team-agent-pair"); status != 403 || code != "chat_signin_required" {
		t.Fatalf("expected token refused, got %d %s", status, code)
	}
	// Non-chosen teammate refused (#8197).
	if _, status, code, _ := admitCrewPairChat(reqAs("sam", "sam", false), "pair-proj", "team-agent-pair"); status != 403 || code != "not_shared" {
		t.Fatalf("expected non-chosen refused, got %d %s", status, code)
	}
	// A Whole Team agent takes every teammate's typing (#8197).
	if _, status, code, _ := admitCrewPairChat(reqAs("priya", "priya", false), "pair-proj", "team-agent-full"); status != 0 {
		t.Fatalf("expected a teammate admitted to a Whole Team agent, got %d %s", status, code)
	}
	// Terminal agent refused.
	if _, status, code, _ := admitCrewPairChat(reqAs("priya", "priya", false), "pair-proj", "team-agent-term"); status != 403 || code != "pair_unsupported" {
		t.Fatalf("expected terminal agent refused, got %d %s", status, code)
	}
	// Pair actions (owner, 7 Dec): stopping the turn or answering a card uses the same admission as Pair send, so a
	// teammate on a Team agent and a pairing teammate both reach the chat (not started yet here).
	pairAction := func(uid, body string) *httptest.ResponseRecorder {
		r := reqAs(uid, uid, false)
		r = mux.SetURLVars(httptest.NewRequest(http.MethodPost, "/api/crew-teams/pair-proj/pair-action", strings.NewReader(body)).WithContext(r.Context()), map[string]string{"project": "pair-proj"})
		rec := httptest.NewRecorder()
		(&StreamingAPI{}).handleCrewTeamPairAction(rec, r)
		return rec
	}
	if rec := pairAction("priya", `{"agent_id":"team-agent-full","action":"stop"}`); rec.Code != http.StatusConflict {
		t.Fatalf("expected a teammate on a Team agent admitted to stop, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := pairAction("priya", `{"agent_id":"team-agent-pair","action":"stop"}`); rec.Code != http.StatusConflict {
		t.Fatalf("expected pairing teammate admitted to stop, got %d %s", rec.Code, rec.Body.String())
	}
	// Running sub-agents and background commands (#6280): stopping one and reading the list use the same admission, and
	// the list never offers the teammate the owner's remove (×) or a sub-agent's own conversation.
	if rec := pairAction("priya", `{"agent_id":"team-agent-full","action":"stop_task","task":"claude-task:t1"}`); rec.Code != http.StatusConflict {
		t.Fatalf("expected a teammate on a Team agent admitted to stop a task, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := pairAction("priya", `{"agent_id":"team-agent-pair","action":"stop_task","task":"claude-task:t1"}`); rec.Code != http.StatusConflict {
		t.Fatalf("expected pairing teammate admitted to stop a task, got %d %s", rec.Code, rec.Body.String())
	}
	pairTasks := func(uid, agent string) *httptest.ResponseRecorder {
		r := reqAs(uid, uid, false)
		r = mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/api/crew-teams/pair-proj/pair-tasks?agent_id="+agent, nil).WithContext(r.Context()), map[string]string{"project": "pair-proj"})
		rec := httptest.NewRecorder()
		(&StreamingAPI{}).handleCrewTeamPairTasks(rec, r)
		return rec
	}
	// A Team agent's teammate reads the task list without Pair (#7998), still without remove or open.
	if rec := pairTasks("priya", "team-agent-full"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"can_dismiss":false`) {
		t.Fatalf("expected a teammate on a Team agent to read the task list, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := pairTasks("priya", "team-agent-pair"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) || !strings.Contains(rec.Body.String(), `"can_dismiss":false`) || !strings.Contains(rec.Body.String(), `"can_open_conversation":false`) {
		t.Fatalf("expected pairing teammate to read the task list without remove or open, got %d %s", rec.Code, rec.Body.String())
	}
	// Owner-only slash commands refused.
	if !crewPairChatOwnerOnlySlash("/compact") || !crewPairChatOwnerOnlySlash("/model sonnet") || crewPairChatOwnerOnlySlash("check /api/orders") {
		t.Fatal("owner-only slash command filter mismatch")
	}

	// Own-queue cancel: Priya cancels only her own unstarted queued pair message, never Sam's or started turns.
	ws, _ := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	api := &StreamingAPI{}
	turns := []queuedConversationTurn{
		{
			ID: "q-priya", UserID: "owner", SessionID: "sess-1", CreatedAt: now,
			Request: QueryRequest{Query: "priya msg"},
			Principal: queuedConversationPrincipal{
				DeliveredMessageSession: "sess-1", DeliveredMessageUser: "owner",
				DeliveredMessage: map[string]interface{}{"source": "team_pair", "sender_user_id": "priya", "sender_label": "priya", "display_content": "priya msg"},
			},
		},
		{
			ID: "q-sam", UserID: "owner", SessionID: "sess-1", CreatedAt: now,
			Request: QueryRequest{Query: "sam msg"},
			Principal: queuedConversationPrincipal{
				DeliveredMessageSession: "sess-1", DeliveredMessageUser: "owner",
				DeliveredMessage: map[string]interface{}{"source": "team_pair", "sender_user_id": "sam", "sender_label": "sam", "display_content": "sam msg"},
			},
		},
		{
			ID: "q-started", UserID: "owner", SessionID: "sess-1", CreatedAt: now, StartedAt: &now,
			Request: QueryRequest{Query: "running"},
			Principal: queuedConversationPrincipal{
				DeliveredMessageSession: "sess-1", DeliveredMessageUser: "owner",
				DeliveredMessage: map[string]interface{}{"source": "team_pair", "sender_user_id": "priya", "sender_label": "priya", "display_content": "running"},
			},
		},
	}
	if err := api.writeConversationTurnQueue(t.Context(), "owner", turns); err != nil {
		t.Fatal(err)
	}
	if code, err := api.cancelOwnPairQueuedMessage(t.Context(), "owner", "sess-1", "priya", "q-sam"); code != http.StatusForbidden || err == nil {
		t.Fatalf("priya cancelled sam's queued msg: code=%d err=%v", code, err)
	}
	if code, err := api.cancelOwnPairQueuedMessage(t.Context(), "owner", "sess-1", "priya", "q-started"); code != http.StatusConflict || err == nil {
		t.Fatalf("priya cancelled started msg: code=%d err=%v", code, err)
	}
	if code, err := api.cancelOwnPairQueuedMessage(t.Context(), "owner", "sess-1", "priya", "q-priya"); code != http.StatusOK || err != nil {
		t.Fatalf("priya failed to cancel own queued msg: code=%d err=%v", code, err)
	}
	rows := api.crewPairQueuedMessages(t.Context(), "owner", "sess-1", "sam")
	if len(rows) != 2 || !rows[0].CanCancel || rows[0].ID != "q-sam" {
		t.Fatalf("unexpected remaining pair queue rows: %+v", rows)
	}

	// Live monitor projection (#4952, #4968, #8197): CanPairWrite + Online + WatchKey for the people an agent is shared
	// with; the owner's own shared rows for the hosting pill; never terminals.
	people := []crewTeamAgentsPerson{
		{
			UserID: "owner", Name: "Alex", Owner: true, Active: true,
			Agents: []crewTeamAgent{
				{ID: "team-agent-pair", Name: "Checkout refactor", ChatKey: "pair-proj:chat:helper", Tab: "helper", Place: "server", InTeam: true},
				{ID: "team-agent-full", Name: "Reader", ChatKey: "pair-proj:chat:reader", Tab: "reader", Place: "server", InTeam: true},
				{ID: "team-agent-term", Name: "Terminal", ChatKey: "pair-proj:chat:term", Tab: "term", Place: "mac", InTeam: true},
			},
		},
		{UserID: "priya", Name: "Priya", Active: true},
		{UserID: "sam", Name: "Sam", Active: true},
	}
	reachPriya := []crewTeamReachableAgent{
		{ID: "team-agent-pair", Kind: "agent", Name: "Checkout refactor", Place: "server", Online: true},
		{ID: "team-agent-full", Kind: "agent", Name: "Reader", Place: "server", Online: true},
		{ID: "team-agent-term", Kind: "agent", Name: "Terminal", Place: "mac", Online: true},
	}
	livePriya := crewTeamLiveFrom(t.Context(), team, people, "priya", reachPriya)
	byID := map[string]crewTeamLiveAgent{}
	for _, r := range append(livePriya.Agents, livePriya.Idle...) {
		byID[r.ID] = r
	}
	if !byID["team-agent-pair"].CanPairWrite || !byID["team-agent-pair"].Online || byID["team-agent-pair"].WatchKey != "pair-proj:chat:helper" {
		t.Fatalf("chosen teammate should see joinable pair agent in live monitor, got %+v", byID["team-agent-pair"])
	}
	if !byID["team-agent-full"].CanPairWrite || byID["team-agent-term"].CanPairWrite {
		t.Fatalf("a Team agent takes teammates' messages, a terminal agent never: full=%+v term=%+v", byID["team-agent-full"], byID["team-agent-term"])
	}
	liveOwner := crewTeamLiveFrom(t.Context(), team, people, "owner", nil)
	ownerByID := map[string]crewTeamLiveAgent{}
	for _, r := range append(liveOwner.Agents, liveOwner.Idle...) {
		ownerByID[r.ID] = r
	}
	if !ownerByID["team-agent-pair"].You || !ownerByID["team-agent-pair"].CanPairWrite || !ownerByID["team-agent-pair"].Online || ownerByID["team-agent-pair"].CanFork {
		t.Fatalf("owner should see own live Chat together agent for the hosting pill (without CanFork), got %+v", ownerByID["team-agent-pair"])
	}
	if !ownerByID["team-agent-full"].CanPairWrite || ownerByID["team-agent-term"].CanPairWrite {
		t.Fatalf("owner's shared agent shows as worked in together, a terminal agent never: full=%+v term=%+v", ownerByID["team-agent-full"], ownerByID["team-agent-term"])
	}
	liveSam := crewTeamLiveFrom(t.Context(), team, people, "sam", []crewTeamReachableAgent{
		{ID: "team-agent-full", Kind: "agent", Name: "Reader", Place: "server", Online: true},
	})
	for _, r := range append(liveSam.Agents, liveSam.Idle...) {
		if r.CanPairWrite != (r.ID == "team-agent-full") {
			t.Fatalf("Sam types into the Whole Team agent only, never the agent shared with Priya, got %+v", r)
		}
	}
	// #8510: a stale composer and a held Mac send must both lose write access
	// without losing history or the ability to ask through the sender's own agent.
	const id = "team-agent-pair"
	for _, scope := range []string{crewTeamAudienceChosen, crewTeamAudienceWholeTeam} {
		a := team.Agents[id]
		a.setAudience(scope, []string{"priya", "sam"})
		access, err := pairAccessForSave(team, a, scope, a.People, &crewPairAccess{Default: "view", People: map[string]string{"sam": "type"}})
		if err != nil {
			t.Fatal(err)
		}
		a.PairAccess = access
		team.Agents[id] = a
		if err := writeCrewTeamAgentFixture(team); err != nil {
			t.Fatal(err)
		}
		if !team.chatInvite(id, "priya", now) || !a.canBeAsked("priya") || team.canWrite(id, "priya", now) || !team.canWrite(id, "sam", now) || team.canWrite(id, "outsider", now) {
			t.Fatalf("%s mixed audience mismatch", scope)
		}
		if _, status, code, _ := admitCrewPairChat(reqAs("priya", "priya", false), "pair-proj", id); status != 403 || code != "view_only" {
			t.Fatalf("%s stale send: %d %s", scope, status, code)
		}
		if rec := pairAction("priya", `{"agent_id":"team-agent-pair","action":"stop"}`); rec.Code != 403 || !strings.Contains(rec.Body.String(), "view_only") {
			t.Fatalf("%s stop: %d %s", scope, rec.Code, rec.Body.String())
		}
		if _, status, code, _ := admitCrewPairChat(reqAs("sam", "sam", false), "pair-proj", id); status != 0 {
			t.Fatalf("%s writer refused: %d %s", scope, status, code)
		}
		if allow, permanent := heldPairSendAllowed(team.ProjectID, crewMacWaitingMessage{AgentID: id}, "priya"); allow || !permanent {
			t.Fatalf("%s held write still allowed or retrying", scope)
		}
	}
}

// Protects #4863 live presence: excludes self, sorts owner first, and refcounts multiple connections per user.
func TestCrewChatPresenceHubJoinLeaveAndSorting(t *testing.T) {
	hub := &crewChatPresenceHub{rooms: map[string]*crewChatPresenceRoom{}, leaveGrace: 0}
	chOwner, leaveOwner := hub.join("p1", "a1", crewChatPresencePerson{UserID: "owner", Name: "Alex", Role: "owner"})
	if snap := <-chOwner; len(snap) != 0 {
		t.Fatalf("solo owner should see 0 others, got %+v", snap)
	}
	chPriya, leavePriya1 := hub.join("p1", "a1", crewChatPresencePerson{UserID: "priya", Name: "Priya", Role: "can_message"})
	if snap := <-chOwner; len(snap) != 1 || snap[0].UserID != "priya" {
		t.Fatalf("owner should see Priya, got %+v", snap)
	}
	if snap := <-chPriya; len(snap) != 1 || snap[0].UserID != "owner" {
		t.Fatalf("Priya should see Alex, got %+v", snap)
	}
	_, leavePriya2 := hub.join("p1", "a1", crewChatPresencePerson{UserID: "priya", Name: "Priya", Role: "can_message"})
	leavePriya1()
	if snap := hub.snapshotFor("p1", "a1", "owner"); len(snap) != 1 {
		t.Fatalf("Priya still has second tab open, got %+v", snap)
	}
	leavePriya2()
	if snap := hub.snapshotFor("p1", "a1", "owner"); len(snap) != 0 {
		t.Fatalf("Priya left both tabs, expected empty, got %+v", snap)
	}
	leaveOwner()
}

// Regression for #4863 live test: idle-chat pair_send sets Idempotency-Key, so stampExpectedClientUserMessage writes
// client_message_id before stampExpectedSender runs. crewPairAttribution must include the same client_message_id so
// EventStore stamps source=team_pair, sender_label and clean display_content instead of leaking the raw wrapper prefix.
func TestCrewTeamPairChatAttributionStampsWithClientMessageID(t *testing.T) {
	store := events.NewEventStore(64)
	sessionID := "sess-pair-stamp"
	submissionID := "pair-sub-1"
	wrapped := crewPairPromptWithAttachments("Priya", "looks good", []string{"Crew/demo/uploads/u1-shot.png"}, "")
	store.ExpectClientUserMessage(sessionID, submissionID, wrapped)
	clear := store.ExpectAgentMessageSender(sessionID, wrapped, crewPairAttribution("priya", "Priya", "looks good", submissionID))
	defer clear()

	ev := events.Event{
		Type:      string(unifiedevents.UserMessage),
		SessionID: sessionID,
		Data:      unifiedevents.NewAgentEvent(unifiedevents.NewUserMessageEvent(0, wrapped, "user")),
	}
	store.AddEvent(sessionID, ev)

	got := store.GetEvents(sessionID, events.GetEventsOptions{}).Events
	if len(got) != 1 {
		t.Fatalf("expected 1 event, got %d", len(got))
	}
	msg, ok := got[0].Data.Data.(*unifiedevents.UserMessageEvent)
	if !ok || msg == nil {
		t.Fatalf("expected UserMessageEvent, got %T", got[0].Data.Data)
	}
	if msg.Metadata["source"] != "team_pair" || msg.Metadata["sender_label"] != "Priya" || msg.Metadata["display_content"] != "looks good" {
		t.Fatalf("pair attribution not stamped: %#v", msg.Metadata)
	}
	if err := validateCrewPairAttachments([]crewPairAttachment{{FileName: "shot.png", FileBase64: base64.StdEncoding.EncodeToString([]byte("png"))}}); err != nil {
		t.Fatalf("valid attachment rejected: %v", err)
	}
	if err := validateCrewPairAttachments([]crewPairAttachment{{FileName: "bad.png", FileBase64: "%%%not-base64%%%"}}); err == nil {
		t.Fatal("invalid base64 attachment should fail")
	}

	// Live-steer recording (#4924) preserves team_pair sender attribution instead of overwriting source=coding_agent_live_input.
	steerSession := "sess-pair-steer"
	api := &StreamingAPI{eventStore: store}
	api.recordAttributedCodingAgentUserMessageAt(time.Now(), steerSession, wrapped, "claude-code", "steer-1", "sent_to_cli", "pair-steer-1", crewPairAttribution("priya", "Priya", "looks good", "pair-steer-1"))
	steerEvents := store.GetEvents(steerSession, events.GetEventsOptions{}).Events
	if len(steerEvents) != 1 {
		t.Fatalf("expected 1 steered event, got %d", len(steerEvents))
	}
	steerMsg, ok := steerEvents[0].Data.Data.(*unifiedevents.UserMessageEvent)
	if !ok || steerMsg == nil {
		t.Fatalf("expected steered UserMessageEvent, got %T", steerEvents[0].Data.Data)
	}
	if steerMsg.Metadata["source"] != "team_pair" || steerMsg.Metadata["sender_label"] != "Priya" || steerMsg.Metadata["sender_user_id"] != "priya" || steerMsg.Metadata["display_content"] != "looks good" {
		t.Fatalf("steered pair attribution not preserved: %#v", steerMsg.Metadata)
	}

	// Invalid delivery_mode is rejected before dispatch.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/pair-proj/pair-send", strings.NewReader(`{"agent_id":"team-agent-pair","message":"hi","delivery_mode":"invalid"}`))
	api.handleCrewTeamPairSend(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid delivery_mode, got %d: %s", rec.Code, rec.Body.String())
	}
}

// Regression test (#6042): local Mac "default" owner never emits "unknown" in the Paired Queued bar (emits "Owner"
// locally and the owner's real display name on server relay), and leading owner-only offline read-audit/receipt
// blockquote lines and [AGENTWORKS SESSION] headers are stripped while preserving real message text and teammate/agent rows.
func TestCrewTeamPairQueuedBarOwnerLabelAndReceiptSanitization(t *testing.T) {
	ws, _ := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")

	api := &StreamingAPI{}
	now := time.Now().UTC()
	handbackPrefix := crewOfflineAppReturnsText([]crewOfflineReturnedAnswer{
		{ID: "r1", At: now, Asker: "priya", Name: "Priya", Question: "read turn 1", Answer: "checked"},
	})
	ownerMsgWithReceipt := handbackPrefix + "\n\nship the fix\n\n> keep user quote"
	ownerMsgWithTurnContextReceipt := appendTurnContextNote("ship the fix\n\n> keep user quote", handbackPrefix)
	ownerMsgWithSession := withSessionMode(sessionModeOpen+"\nrestricted mode\n"+sessionModeClose, "check the logs")

	turns := []queuedConversationTurn{
		{
			ID: "q-owner-receipt", UserID: "default", SessionID: "sess-local", CreatedAt: now,
			Request: QueryRequest{Query: ownerMsgWithReceipt},
		},
		{
			ID: "q-owner-turn-context-receipt", UserID: "default", SessionID: "sess-local", CreatedAt: now,
			Request: QueryRequest{Query: ownerMsgWithTurnContextReceipt},
		},
		{
			ID: "q-owner-session", UserID: "default", SessionID: "sess-local", CreatedAt: now,
			Request: QueryRequest{Query: ownerMsgWithSession},
		},
		{
			ID: "q-pair-priya", UserID: "default", SessionID: "sess-local", CreatedAt: now,
			Request: QueryRequest{Query: crewPairPromptWithAttachments("Priya", "looks good", nil, "")},
			Principal: queuedConversationPrincipal{
				DeliveredMessageSession: "sess-local", DeliveredMessageUser: "default",
				DeliveredMessage: map[string]interface{}{
					"source":          "team_pair",
					"sender_user_id":  "priya",
					"sender_label":    "Priya",
					"display_content": "looks good",
				},
			},
		},
		{
			ID: "q-agent-msg", UserID: "default", SessionID: "sess-local", CreatedAt: now,
			Request: QueryRequest{Query: "[Agent message from claude-helper]\ntests passed"},
			Principal: queuedConversationPrincipal{
				DeliveredMessageSession: "sess-local", DeliveredMessageUser: "default",
				DeliveredMessage: map[string]interface{}{
					"source":          "agent_message",
					"sender_label":    "claude-helper",
					"display_content": "tests passed",
				},
			},
		},
	}
	if err := api.writeConversationTurnQueue(t.Context(), "default", turns); err != nil {
		t.Fatal(err)
	}

	localRows := api.crewPairQueuedMessages(t.Context(), "default", "sess-local", "priya")
	if len(localRows) != 5 {
		t.Fatalf("expected 5 queued rows, got %d: %+v", len(localRows), localRows)
	}
	if localRows[0].SenderLabel != "Owner" || localRows[0].Message != "ship the fix\n\n> keep user quote" || localRows[0].CanCancel {
		t.Fatalf("local owner handback row mismatch: %+v", localRows[0])
	}
	if strings.Contains(localRows[0].Message, "Teammates' agents read this chat") || strings.Contains(localRows[0].Message, "AgentWorks offline receipt:") {
		t.Fatalf("owner-only handback/receipt leaked into queued preview: %q", localRows[0].Message)
	}
	if localRows[1].SenderLabel != "Owner" || localRows[1].Message != "ship the fix\n\n> keep user quote" || localRows[1].CanCancel {
		t.Fatalf("local owner turn-context handback row mismatch: %+v", localRows[1])
	}
	if localRows[2].SenderLabel != "Owner" || localRows[2].Message != "check the logs" {
		t.Fatalf("local owner session-wrapped row mismatch: %+v", localRows[2])
	}
	if localRows[3].SenderLabel != "Priya" || localRows[3].Message != "looks good" || !localRows[3].CanCancel {
		t.Fatalf("teammate team_pair row mismatch: %+v", localRows[3])
	}
	if localRows[4].SenderLabel != "claude-helper" || localRows[4].Message != "tests passed" || localRows[4].CanCancel {
		t.Fatalf("agent_message row mismatch: %+v", localRows[4])
	}

	// Server-side Mac relay rewrites placeholder sender labels ("Owner", "unknown", "") to the owner's real display
	// name and sanitizes any unstripped handback preamble from older Mac builds, while keeping teammate/agent labels.
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"priya","username":"priya","role":"member","products":["work"]}
	]}`)

	macRows := append(localRows,
		crewPairQueuedRow{ID: "q-legacy-unknown", SenderLabel: "unknown", Message: ownerMsgWithReceipt},
		crewPairQueuedRow{ID: "q-legacy-empty", SenderLabel: "", Message: "plain follow-up"},
	)
	rawBody, err := json.Marshal(map[string]any{"messages": macRows})
	if err != nil {
		t.Fatal(err)
	}
	relayed := rewriteCrewPairQueueMacResult(
		crewChatResult{Status: http.StatusOK, Body: rawBody},
		crewPairResolvedOwnerLabel(crewPersonShortName("owner"), "owner"),
	)
	var decoded struct {
		Messages []crewPairQueuedRow `json:"messages"`
	}
	if err := json.Unmarshal(relayed.Body, &decoded); err != nil {
		t.Fatalf("failed to decode relayed pair queue body: %v", err)
	}
	if len(decoded.Messages) != 7 {
		t.Fatalf("expected 7 relayed rows, got %d: %+v", len(decoded.Messages), decoded.Messages)
	}
	if decoded.Messages[0].SenderLabel != "alex" || decoded.Messages[0].Message != "ship the fix\n\n> keep user quote" {
		t.Fatalf("expected relayed Owner row rewritten to alex, got %+v", decoded.Messages[0])
	}
	if decoded.Messages[1].SenderLabel != "alex" || decoded.Messages[1].Message != "ship the fix\n\n> keep user quote" {
		t.Fatalf("expected relayed turn-context Owner row rewritten to alex, got %+v", decoded.Messages[1])
	}
	if decoded.Messages[3].SenderLabel != "Priya" || decoded.Messages[3].Message != "looks good" || !decoded.Messages[3].CanCancel {
		t.Fatalf("expected teammate row preserved on relay, got %+v", decoded.Messages[3])
	}
	if decoded.Messages[4].SenderLabel != "claude-helper" || decoded.Messages[4].Message != "tests passed" {
		t.Fatalf("expected agent_message row preserved on relay, got %+v", decoded.Messages[4])
	}
	if decoded.Messages[5].SenderLabel != "alex" || decoded.Messages[5].Message != "ship the fix\n\n> keep user quote" {
		t.Fatalf("expected legacy unknown/unstripped row rewritten and sanitized, got %+v", decoded.Messages[5])
	}
	if decoded.Messages[6].SenderLabel != "alex" || decoded.Messages[6].Message != "plain follow-up" {
		t.Fatalf("expected empty sender label rewritten to alex, got %+v", decoded.Messages[6])
	}
	if fallback := crewPairResolvedOwnerLabel("unknown", "missing-owner"); fallback != "Owner" {
		t.Fatalf("expected unresolved owner fallback to Owner, got %q", fallback)
	}
}

// Owner, 7 Dec / #8197: an online project's chat is shared on the project's own record; a Team that includes the
// project shows it to the chosen person and never to anyone else.
func TestCrewTeamPairOnOnlineProjectChatReachesLinkedTeam(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"priya","username":"priya","role":"member","products":["work"]},
		{"id":"sam","username":"sam","role":"member","products":["work"]}
	]}`)
	now := time.Now().UTC()
	project := crewTeam{
		RegistryVersion: 1, ProjectID: "pair-proj", OwnerID: "owner", Name: "Online project", On: true,
		People: []crewTeamPerson{{UserID: "priya"}, {UserID: "sam"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-lip":   {ID: "team-agent-lip", OwnerID: "owner", Tab: "lip", ChatKey: "pair-proj:chat:lip", Name: "Lip sync", Place: "server", People: []string{"priya"}},
			"team-agent-quiet": {ID: "team-agent-quiet", OwnerID: "owner", Tab: "quiet", ChatKey: "pair-proj:chat:quiet", Name: "Quiet", Place: "server", InTeam: false, Rule: crewTeamAgentRule{}},
		},
		AgentDefaults: map[string]string{"owner": crewTeamAudienceOnlyMe},
	}
	if err := writeCrewTeamAgentFixture(project); err != nil {
		t.Fatal(err)
	}
	linked := crewTeam{
		RegistryVersion: 1, ProjectID: "mac-team", OwnerID: "priya", Name: "Linked Team", On: true,
		People:   []crewTeamPerson{{UserID: "sam"}},
		Projects: []crewTeamProject{{ProjectID: "pair-proj"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-linked": {ID: "team-agent-linked", OwnerID: crewTeamProjectMakerID("pair-proj", "owner"), Tab: "lip", ChatKey: "pair-proj:chat:lip", Name: "Lip sync", Place: "server", InTeam: true},
			// The Team's stale copy says shared; the maker set it to Only me on the project's own record.
			"team-agent-stale": {ID: "team-agent-stale", OwnerID: crewTeamProjectMakerID("pair-proj", "owner"), Tab: "quiet", ChatKey: "pair-proj:chat:quiet", Name: "Quiet", Place: "server", InTeam: true, Rule: crewTeamAgentRule{}},
		},
	}
	if !linked.pairAllows("team-agent-linked", "priya", now) || linked.pairViewForViewer("team-agent-linked", "priya", now) == nil {
		t.Fatal("the linked Team must share the project's agent with its chosen person (#8197)")
	}
	if linked.pairAllows("team-agent-linked", "sam", now) {
		t.Fatal("the project's agent reached someone it is not shared with")
	}
	if err := writeCrewTeamAgentFixture(linked); err != nil {
		t.Fatal(err)
	}
	// #6102: the project's own record decides every online agent row the Team reads. An Only me chat there is not
	// shared through the Team's stale copy, and a shared one stays shared.
	read, err := readCrewTeam("mac-team")
	if err != nil {
		t.Fatal(err)
	}
	if stale := read.Agents["team-agent-stale"]; stale.InTeam {
		t.Fatal("the Team's copy of an Only me online chat was read as shared")
	}
	if got := read.Agents["team-agent-linked"]; got.audience() != crewTeamAudienceChosen || !got.canRead("priya") {
		t.Fatalf("a chat shared with chosen people was read as %s", got.audience())
	}
	// The project's own record decides who works in the online chat, for every Team that uses the project.
	if !crewTeamPairAllowsFor(t.Context(), "pair-proj", "owner", "pair-proj:chat:lip", "priya") {
		t.Fatal("the online chat must open for its chosen person")
	}
	if crewTeamPairAllowsFor(t.Context(), "pair-proj", "owner", "pair-proj:chat:lip", "sam") || crewTeamPairAllowsFor(t.Context(), "pair-proj", "owner", "pair-proj:chat:quiet", "priya") {
		t.Fatal("an online chat opened for someone it is not shared with")
	}
	// One "here" room per chat: the Team's row and the project's row are the same room.
	if crewChatPresenceKey("mac-team", "team-agent-linked") != crewChatPresenceKey("pair-proj", "team-agent-lip") {
		t.Fatal("the online chat has two presence rooms")
	}
}

// Protects #6275 (owner, 8 Dec): a # tag in a Pair send follows the chat owner's reach, since the turn runs as them.
// A project only the owner can open is kept; one only the teammate can open is refused, naming the tag.
func TestCrewTeamPairRefsFollowOwnerReach(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"mate","username":"mate","products":["work"]}]}`)
	ownerOnly := registerTestCrew(t, "owner-private", "owner", false)
	mateOnly := registerTestCrew(t, "mate-private", "mate", false)
	workspace := &mockWorkspaceAPI{files: map[string]string{
		ownerOnly + "/product.json": `{"schema_version":1,"product":"work","id":"crew-owner-private","title":"Owner private"}`,
		mateOnly + "/product.json":  `{"schema_version":1,"product":"work","id":"crew-mate-private","title":"Mate private"}`,
	}}
	host := httptest.NewServer(workspace)
	defer host.Close()
	t.Setenv("WORKSPACE_API_URL", host.URL)

	owner := &UserClaims{UserID: "owner", Username: "owner"}
	refs := []workflowContextRef{{Path: ownerOnly, Label: "Owner private"}, {Path: mateOnly, Label: "Mate private"}}
	kept, _, refused := (&StreamingAPI{}).checkCrewPairRefs(context.Background(), owner, "", refs, nil)
	if len(kept) != 1 || kept[0].Path != ownerOnly {
		t.Fatalf("the project the owner can open must be kept, got %+v", kept)
	}
	if len(refused) != 1 || refused[0].Ref != mateOnly || refused[0].Reason != "owner_no_access" {
		t.Fatalf("a project only the teammate can open must be refused as owner_no_access, got %+v", refused)
	}
	if line := crewPairRefusalLine("Owner", refused); !strings.Contains(line, "#project:Mate private") {
		t.Fatalf("the refusal must name the refused tag, got %q", line)
	}
}

// Regression for #6275 (8 Dec): a Team agent tagged in a Pair send on a Mac chat arrives with the server's address
// "agent:<person>/<name>", but the Mac's agent list holds that agent under its network address, so admission left it
// out as out of reach. The Mac relay routes it through the Crew's connection so the Mac's own list matches it.
func TestCrewPairMacAgentRefsMatchMacDirectory(t *testing.T) {
	macDirectory := map[string]interface{}{"agents": []map[string]interface{}{
		{"kind": "team_agent", "id": "network:conn-1:agent:ada@example.com/helper", "target": "network:conn-1:agent:ada@example.com/helper", "agent_id": "helper"},
	}}
	index := indexReachableAgentDirectoryRows(macDirectory)
	refs := crewPairMacAgentRefs([]agentContextRef{{Target: "agent:ada@example.com/helper", Label: "Helper"}, {Target: "network:conn-2:agent:bo@example.com/x"}}, "conn-1")
	if _, ok := index[strings.ToLower(refs[0].Target)]; !ok {
		t.Fatalf("the server's Team agent address must match the Mac's list after routing, got %q", refs[0].Target)
	}
	if refs[1].Target != "network:conn-2:agent:bo@example.com/x" {
		t.Fatalf("an already-routed target must pass through unchanged, got %q", refs[1].Target)
	}
}

// Online Agents v1 (#9057): a company member outside the Team whom the owner chose on one agent's Pairing list is
// admitted to that chat only, at their own level; never to the Team's other agents (Review Focus 1); refused again as
// soon as they are taken off the list, including a message that waited (Review Focus 2); unchanged with the flag off.
func TestPairingAdmitsChosenCompanyMemberOutsideTeam(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"priya","username":"priya","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]},
		{"id":"stranger","username":"stranger","role":"member","products":["work"]},
		{"id":"gone","username":"gone","role":"member","products":["work"],"disabled":true}
	]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "pair-out", OwnerID: "owner", ProjectID: "pair-out", Users: []string{"priya"}}); err != nil {
		t.Fatal(err)
	}
	team := crewTeam{
		ProjectID: "pair-out", OwnerID: "owner", Name: "Example", On: true,
		People: []crewTeamPerson{{UserID: "priya"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"agent-a": {ID: "agent-a", OwnerID: "owner", Tab: "a", ChatKey: "pair-out:chat:a", Name: "Release helper", Place: "server",
				People: []string{"priya", "outsider", "gone"}, PairAccess: &crewPairAccess{Default: "type", People: map[string]string{"outsider": "view"}}},
			"agent-b": {ID: "agent-b", OwnerID: "owner", Tab: "b", ChatKey: "pair-out:chat:b", Name: "Team only", Place: "server", InTeam: true},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	reqAs := func(uid string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/crew-teams/pair-out/pair-send", nil)
		return r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: uid, Username: uid, Provider: "web"}))
	}
	admit := func(uid, agent string) (int, string) {
		_, status, code, _ := admitCrewPairChat(reqAs(uid), "pair-out", agent)
		return status, code
	}
	now := crewPairNow()

	if status, code := admit("outsider", "agent-a"); status != 403 || code != "view_only" {
		t.Fatalf("chosen outsider at View only: got %d %s, want 403 view_only", status, code)
	}
	if !team.pairAllows("agent-a", "outsider", now) || team.canWrite("agent-a", "outsider", now) {
		t.Fatal("chosen outsider at View only must read, not type")
	}
	if status, code := admit("outsider", "agent-b"); status != 403 || code != "team_forbidden" {
		t.Fatalf("outsider on a Team-only agent: got %d %s, want 403 team_forbidden", status, code)
	}
	if team.pairAllows("agent-b", "outsider", now) {
		t.Fatal("outsider must never read a Whole Team agent they were not chosen for")
	}
	if status, code := admit("stranger", "agent-a"); status != 403 || code != "team_forbidden" {
		t.Fatalf("not chosen: got %d %s, want 403 team_forbidden", status, code)
	}
	if status, code := admit("gone", "agent-a"); status != 403 || code != "account_inactive" {
		t.Fatalf("deactivated: got %d %s, want 403 account_inactive", status, code)
	}

	a := team.Agents["agent-a"]
	a.PairAccess.People["outsider"] = "type"
	team.Agents["agent-a"] = a
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if status, code := admit("outsider", "agent-a"); status != 0 {
		t.Fatalf("chosen outsider with Read and reply: got %d %s, want admitted", status, code)
	}
	if ok, why := projectAgentTypeAccess(team, "pair-out", "agent-a", "outsider"); !ok {
		t.Fatalf("type access for chosen outsider: %s", why)
	}
	// Review Focus 1 (final review): the outsider sees only this agent. Tagging another project or agent is refused
	// before the owner's reach is checked; a Team member is not marked outside.
	out, _, _, _ := admitCrewPairChat(reqAs("outsider"), "pair-out", "agent-a")
	rec := httptest.NewRecorder()
	if _, _, ok := (&StreamingAPI{}).crewPairRefsFromRequest(rec, reqAs("outsider"), "pair-out", out, nil, []agentContextRef{{Target: "agent:owner/other"}}, ""); ok || rec.Code != 403 || !strings.Contains(rec.Body.String(), "not_in_scope") {
		t.Fatalf("outsider tagging another agent: ok=%t status=%d body=%s, want 403 not_in_scope", ok, rec.Code, rec.Body.String())
	}
	if mate, status, _, _ := admitCrewPairChat(reqAs("priya"), "pair-out", "agent-a"); status != 0 || mate.outsider {
		t.Fatalf("Team member admitted as outsider=%t status=%d", mate.outsider, status)
	}

	// Taken off the list while a message waited: the start-time check refuses it.
	a.People = []string{"priya"}
	delete(a.PairAccess.People, "outsider")
	team.Agents["agent-a"] = a
	if ok, why := projectAgentTypeAccess(team, "pair-out", "agent-a", "outsider"); ok || why != "not_shared" {
		t.Fatalf("removed outsider: ok=%t reason=%s, want not_shared", ok, why)
	}

	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	a.People = []string{"priya", "outsider"}
	a.PairAccess.People["outsider"] = "type"
	team.Agents["agent-a"] = a
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if status, code := admit("outsider", "agent-a"); status != 403 || code != "team_forbidden" {
		t.Fatalf("flag off: got %d %s, want 403 team_forbidden", status, code)
	}
}

// Online Agents v1 (#9057, owner 18 Dec 19:19): in live pairing only the person's own "When <person> asks" line is
// added to their message, and only when the owner set one; the general When others ask rule stays out (29 Nov, #4863).
// A message that waited for the Mac uses the line as it is when it is delivered.
func TestPairSendCarriesSenderAndPerPersonLine(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	// Flag off (customer servers): pairing still carries no limits at all (29 Nov, #4863).
	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	if got := crewPairOwnLine(crewTeamRegisteredAgent{Rule: crewTeamAgentRule{WhenAsks: map[string]string{"sam": "x"}}}, "sam"); got != "" {
		t.Fatalf("flag off: own line = %q, want none", got)
	}
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	a := crewTeamRegisteredAgent{ID: "agent-a", OwnerID: "owner", Tab: "a", Rule: crewTeamAgentRule{
		WhenOthersAsk: "Never share prices.",
		WhenAsks:      map[string]string{"sam": "Only release questions"},
	}}
	if got := crewPairOwnLine(a, "sam"); got != "Only release questions" {
		t.Fatalf("own line for sam = %q", got)
	}
	if got := crewPairOwnLine(a, "priya"); got != "" {
		t.Fatalf("a teammate without a line gets no limits in pairing, got %q", got)
	}
	with := crewPairPromptWithAttachments("Sam", "Ship it?", nil, "Only release questions")
	if !strings.Contains(with, "When Sam asks: Only release questions") || strings.Contains(with, "Never share prices") {
		t.Fatalf("prompt with line = %q", with)
	}
	if !strings.HasPrefix(with, crewPairChatPrompt("Sam", "")+"\n\n") {
		t.Fatalf("the pair header must still lead the prompt: %q", with)
	}
	if without := crewPairPromptWithAttachments("Priya", "Ship it?", nil, ""); strings.Contains(without, " asks: ") {
		t.Fatalf("prompt without line = %q", without)
	}

	team := crewTeam{ProjectID: "held-proj", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "sam"}},
		Agents: map[string]crewTeamRegisteredAgent{"agent-a": a}}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	a.Rule.WhenAsks = map[string]string{"sam": "Only questions about the March release"}
	team.Agents["agent-a"] = a
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if got := crewPairCurrentLine("held-proj", "owner", "a", "sam"); got != "Only questions about the March release" {
		t.Fatalf("held message must use the line as it is now, got %q", got)
	}
}
