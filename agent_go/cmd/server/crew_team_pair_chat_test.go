package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

// Protects #4863 access rules: Chat together admits only chosen Team members with interactive website claims, refuses
// Full chat / Agent only / Only me / non-chosen / owner-only slash commands / terminal agents, and enforces own-only
// queued cancellation.
func TestCrewTeamPairChatAdmissionAndOwnQueueCancel(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"creator","products":["work"]},
		{"id":"priya","username":"priya","role":"creator","products":["work"]},
		{"id":"sam","username":"sam","role":"creator","products":["work"]},
		{"id":"outsider","username":"outsider","role":"creator","products":["work"]}
	]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "pair-proj", OwnerID: "owner", ProjectID: "pair-proj"}); err != nil {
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
				// Private (an agent once limited to picked people reads as Private, owner 12 Dec); Pair still
				// admits its chosen people.
				InTeam: false,
				Rule:   crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
			"team-agent-full": {
				ID:      "team-agent-full",
				OwnerID: "owner",
				Tab:     "reader",
				ChatKey: "pair-proj:chat:reader",
				Name:    "Reader",
				Place:   "server",
				InTeam:  true,
				Rule:    crewTeamAgentRule{ChatShare: crewChatShareLive},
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
				Rule:    crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
		Pairs: map[string]crewTeamPairSession{
			"team-agent-pair": {
				AgentID:        "team-agent-pair",
				OwnerID:        "owner",
				Scope:          crewTeamAudienceChosen,
				People:         []string{"priya"},
				StartedAt:      now,
				LastActivityAt: now,
			},
			"team-agent-term": {
				AgentID:        "team-agent-term",
				OwnerID:        "owner",
				Scope:          crewTeamAudienceWholeTeam,
				StartedAt:      now,
				LastActivityAt: now,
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
	// #7216: a view invite to a private chat never grants Pair writes or agent reach.
	if _, err := updateCrewTeam("pair-proj", func(t *crewTeam) (bool, error) {
		return true, t.editChatAccess("team-agent-pair", "owner", "view", "chosen", []string{"sam"}, now)
	}); err != nil {
		t.Fatal(err)
	}
	fresh, err := readCrewTeam("pair-proj")
	if err != nil || !fresh.chatInvite("team-agent-pair", "sam", now) || fresh.Agents["team-agent-pair"].InTeam || !fresh.pairAllows("team-agent-pair", "priya", now) {
		t.Fatal("view must stay separate from agent sharing and existing participants", err)
	}
	// Non-chosen teammate refused.
	if _, status, code, _ := admitCrewPairChat(reqAs("sam", "sam", false), "pair-proj", "team-agent-pair"); status != 403 || code != "pair_ended_private" {
		t.Fatalf("expected non-chosen refused, got %d %s", status, code)
	}
	// Removing a personal grant keeps Team access. Stopping sharing ends both.
	fresh.Agents = maps.Clone(fresh.Agents)
	fresh.Pairs = maps.Clone(fresh.Pairs)
	if err := fresh.editChatAccess("team-agent-pair", "sam", "participate", "chosen", []string{"priya"}, now); err != errCrewPairForbidden {
		t.Fatal("recipient changed access", err)
	}
	for _, step := range []struct {
		action, scope string
		people        []string
		read, write   bool
	}{
		{"view", "whole_team", nil, true, false},
		{"participate", "chosen", []string{"sam"}, true, true},
		{"revoke", "chosen", []string{"sam"}, true, false},
		{"stop_chat", "", nil, false, false},
	} {
		if err := fresh.editChatAccess("team-agent-pair", "owner", step.action, step.scope, step.people, now); err != nil {
			t.Fatal(err)
		}
		if fresh.chatInvite("team-agent-pair", "sam", now) != step.read || fresh.pairAllows("team-agent-pair", "sam", now) != step.write {
			t.Fatal(step.action)
		}
	}
	// Shared agent without active Pair refused for direct write with pair_ended_shared.
	if _, status, code, _ := admitCrewPairChat(reqAs("priya", "priya", false), "pair-proj", "team-agent-full"); status != 403 || code != "pair_ended_shared" {
		t.Fatalf("expected non-paired shared agent refused, got %d %s", status, code)
	}
	// Terminal agent refused.
	if _, status, code, _ := admitCrewPairChat(reqAs("priya", "priya", false), "pair-proj", "team-agent-term"); status != 403 || code != "pair_unsupported" {
		t.Fatalf("expected terminal agent refused, got %d %s", status, code)
	}
	// Pair actions (owner, 7 Dec): stopping the turn or answering a card uses the same admission as Pair send, so a
	// reader of a shared chat without a Pair is refused, and a pairing teammate reaches the chat (not started yet here).
	pairAction := func(uid, body string) *httptest.ResponseRecorder {
		r := reqAs(uid, uid, false)
		r = mux.SetURLVars(httptest.NewRequest(http.MethodPost, "/api/crew-teams/pair-proj/pair-action", strings.NewReader(body)).WithContext(r.Context()), map[string]string{"project": "pair-proj"})
		rec := httptest.NewRecorder()
		(&StreamingAPI{}).handleCrewTeamPairAction(rec, r)
		return rec
	}
	if rec := pairAction("priya", `{"agent_id":"team-agent-full","action":"stop"}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "pair_ended_shared") {
		t.Fatalf("expected reader without Pair refused stop, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := pairAction("priya", `{"agent_id":"team-agent-pair","action":"stop"}`); rec.Code != http.StatusConflict {
		t.Fatalf("expected pairing teammate admitted to stop, got %d %s", rec.Code, rec.Body.String())
	}
	// Running sub-agents and background commands (#6280): stopping one and reading the list use the same admission, and
	// the list never offers the teammate the owner's remove (×) or a sub-agent's own conversation.
	if rec := pairAction("priya", `{"agent_id":"team-agent-full","action":"stop_task","task":"claude-task:t1"}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "pair_ended_shared") {
		t.Fatalf("expected reader without Pair refused task stop, got %d %s", rec.Code, rec.Body.String())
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
	if rec := pairTasks("priya", "team-agent-full"); rec.Code != http.StatusForbidden {
		t.Fatalf("expected reader without Pair refused the task list, got %d %s", rec.Code, rec.Body.String())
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

	// Live monitor projection (#4952, #4968): exposes CanPairWrite + Online + WatchKey to chosen teammates and to the
	// owner's own row (for the owner hosting pill), never Full chat, terminal agents, or non-chosen members.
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
		{ID: "team-agent-pair", Kind: "agent", Name: "Checkout refactor", Place: "server", Online: true, ChatShare: crewChatShareLive},
		{ID: "team-agent-full", Kind: "agent", Name: "Reader", Place: "server", Online: true, ChatShare: crewChatShareLive},
		{ID: "team-agent-term", Kind: "agent", Name: "Terminal", Place: "mac", Online: true, ChatShare: crewChatShareLive},
	}
	livePriya := crewTeamLiveFrom(t.Context(), team, people, "priya", reachPriya)
	byID := map[string]crewTeamLiveAgent{}
	for _, r := range append(livePriya.Agents, livePriya.Idle...) {
		byID[r.ID] = r
	}
	if !byID["team-agent-pair"].CanPairWrite || !byID["team-agent-pair"].Online || byID["team-agent-pair"].WatchKey != "pair-proj:chat:helper" {
		t.Fatalf("chosen teammate should see joinable pair agent in live monitor, got %+v", byID["team-agent-pair"])
	}
	if byID["team-agent-full"].CanPairWrite || byID["team-agent-term"].CanPairWrite {
		t.Fatalf("Full chat and terminal agents must not be joinable: full=%+v term=%+v", byID["team-agent-full"], byID["team-agent-term"])
	}
	liveOwner := crewTeamLiveFrom(t.Context(), team, people, "owner", nil)
	ownerByID := map[string]crewTeamLiveAgent{}
	for _, r := range append(liveOwner.Agents, liveOwner.Idle...) {
		ownerByID[r.ID] = r
	}
	if !ownerByID["team-agent-pair"].You || !ownerByID["team-agent-pair"].CanPairWrite || !ownerByID["team-agent-pair"].Online || ownerByID["team-agent-pair"].CanFork {
		t.Fatalf("owner should see own live Chat together agent for the hosting pill (without CanFork), got %+v", ownerByID["team-agent-pair"])
	}
	if ownerByID["team-agent-full"].CanPairWrite || ownerByID["team-agent-term"].CanPairWrite {
		t.Fatalf("owner's Full chat and terminal agents must not show as Chat together: full=%+v term=%+v", ownerByID["team-agent-full"], ownerByID["team-agent-term"])
	}
	liveSam := crewTeamLiveFrom(t.Context(), team, people, "sam", []crewTeamReachableAgent{
		{ID: "team-agent-full", Kind: "agent", Name: "Reader", Place: "server", Online: true, ChatShare: crewChatShareLive},
	})
	for _, r := range append(liveSam.Agents, liveSam.Idle...) {
		if r.CanPairWrite {
			t.Fatalf("non-chosen teammate must not see CanPairWrite, got %+v", r)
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
	wrapped := crewPairPromptWithAttachments("Priya", "looks good", []string{"Crew/demo/uploads/u1-shot.png"})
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

// Protects #5108 standalone Pair session rules: pairing on an Only-me private chat admits only chosen teammate(s)
// without changing Share, immediately revokes on stop or 2h idle expiry, and handles teammate Ask to pair requests.
func TestCrewTeamPairSessionsPrivateExpiryAndRequests(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"creator","products":["work"]},
		{"id":"priya","username":"priya","role":"creator","products":["work"]},
		{"id":"sam","username":"sam","role":"creator","products":["work"]}
	]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "pair-priv", OwnerID: "owner", ProjectID: "pair-priv"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	team := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "pair-priv",
		OwnerID:         "owner",
		Name:            "Private Pair",
		On:              true,
		People:          []crewTeamPerson{{UserID: "priya"}, {UserID: "sam"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-priv": {
				ID:      "team-agent-priv",
				OwnerID: "owner",
				Tab:     "priv",
				ChatKey: "pair-priv:chat:priv",
				Name:    "Private scratch",
				Place:   "server",
				InTeam:  false,
			},
			"team-agent-shared": {
				ID:      "team-agent-shared",
				OwnerID: "owner",
				Tab:     "shared",
				ChatKey: "pair-priv:chat:shared",
				Name:    "Shared helper",
				Place:   "server",
				InTeam:  true,
				Rule:    crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
		Pairs: map[string]crewTeamPairSession{
			"team-agent-priv": {
				AgentID:        "team-agent-priv",
				OwnerID:        "owner",
				Scope:          crewTeamAudienceChosen,
				People:         []string{"priya"},
				StartedAt:      now,
				LastActivityAt: now,
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	reqAs := func(uid string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/crew-teams/pair-priv/pair-send", nil)
		return r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: uid, Username: uid, Provider: "web"}))
	}

	// Private Only-me chat paired with Priya admits Priya, refuses Sam, and leaves InTeam == false untouched.
	if _, status, code, _ := admitCrewPairChat(reqAs("priya"), "pair-priv", "team-agent-priv"); status != 0 {
		t.Fatalf("expected Priya admitted on paired private chat, got %d %s", status, code)
	}
	if _, status, code, _ := admitCrewPairChat(reqAs("sam"), "pair-priv", "team-agent-priv"); status != 403 || code != "pair_ended_private" {
		t.Fatalf("expected Sam refused on private paired chat, got %d %s", status, code)
	}
	// Live projection includes the paired private chat for Priya (and owner) but never for Sam.
	people := []crewTeamAgentsPerson{
		{
			UserID: "owner", Name: "Alex", Owner: true, Active: true,
			Agents: []crewTeamAgent{
				{ID: "team-agent-priv", Name: "Private scratch", ChatKey: "pair-priv:chat:priv", Tab: "priv", Place: "server", InTeam: false},
				{ID: "team-agent-shared", Name: "Shared helper", ChatKey: "pair-priv:chat:shared", Tab: "shared", Place: "server", InTeam: true},
			},
		},
		{UserID: "priya", Name: "Priya", Active: true},
		{UserID: "sam", Name: "Sam", Active: true},
	}
	livePriya := crewTeamLiveFrom(t.Context(), team, people, "priya", nil)
	foundPriv := false
	for _, r := range append(livePriya.Agents, livePriya.Idle...) {
		if r.ID == "team-agent-priv" && r.CanPairWrite {
			foundPriv = true
		}
	}
	if !foundPriv {
		t.Fatalf("Priya should see paired private chat in live view, got %+v", livePriya)
	}
	liveSam := crewTeamLiveFrom(t.Context(), team, people, "sam", nil)
	for _, r := range append(liveSam.Agents, liveSam.Idle...) {
		if r.ID == "team-agent-priv" {
			t.Fatalf("Sam must never see private paired chat, got %+v", r)
		}
	}
	// The Team tab lists the paired private chat for Priya too (its chat view reads the pair from that row; without it
	// the view showed "stopped pairing" right after joining, #6095), never for Sam.
	if !crewTeamTabListsPaired(team, "priya", "team-agent-priv", now) || crewTeamTabListsPaired(team, "sam", "team-agent-priv", now) {
		t.Fatal("the Team tab must list the paired private chat for Priya only")
	}
	// 2-hour idle expiry immediately revokes access.
	if _, err := updateCrewTeam("pair-priv", func(cur *crewTeam) (bool, error) {
		p := cur.Pairs["team-agent-priv"]
		p.StartedAt = now.Add(-3 * time.Hour)
		p.LastActivityAt = now.Add(-crewTeamPairIdleTimeout - time.Minute)
		cur.Pairs["team-agent-priv"] = p
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, status, code, _ := admitCrewPairChat(reqAs("priya"), "pair-priv", "team-agent-priv"); status != 403 || code != "pair_ended_private" {
		t.Fatalf("expected 2h idle expiry to revoke Priya with pair_ended_private, got %d %s", status, code)
	}

	// Teammate Ask to pair: refused on Only-me private agent, allowed on shared agent, and owner approve starts Pair.
	if _, _, _, err := mutateCrewTeamPairRequest(t.Context(), "pair-priv", "sam", crewPairRequestInput{AgentID: "team-agent-priv", Action: "request"}); err == nil {
		t.Fatal("expected pair request on private Only-me agent to be refused")
	}
	saved, _, reqView, err := mutateCrewTeamPairRequest(t.Context(), "pair-priv", "sam", crewPairRequestInput{AgentID: "team-agent-shared", Action: "request", Note: "debug checkout"})
	if err != nil || reqView == nil || reqView.Status != "pending" || reqView.Note != "debug checkout" {
		t.Fatalf("expected pending pair request, got err=%v view=%+v", err, reqView)
	}
	if pending := saved.pendingPairRequestsForOwner("owner", time.Now().UTC()); len(pending) != 1 || pending[0].RequesterID != "sam" {
		t.Fatalf("owner should see 1 pending request from sam, got %+v", pending)
	}
	saved, pairView, _, err := mutateCrewTeamPairRequest(t.Context(), "pair-priv", "owner", crewPairRequestInput{RequestID: reqView.ID, Action: "approve"})
	if err != nil || pairView == nil || !pairView.Active || pairView.Scope != crewTeamAudienceChosen {
		t.Fatalf("expected owner approve to start Pair with sam, got err=%v pair=%+v", err, pairView)
	}
	if !saved.pairAllows("team-agent-shared", "sam", time.Now().UTC()) || saved.pairAllows("team-agent-shared", "priya", time.Now().UTC()) {
		t.Fatalf("approved Pair should admit only sam, got %+v", saved.Pairs["team-agent-shared"])
	}
	if saved.Agents["team-agent-shared"].Rule.ChatShare != crewChatShareLive {
		t.Fatalf("approving Pair must not alter Share rule, got %+v", saved.Agents["team-agent-shared"].Rule)
	}
}

// Regression test (#6031): KeepOpen disables the 2-hour idle auto-stop and omits expires_at,
// while JoinedBy persists per-teammate acceptance on the server and resets on stop/restart.
func TestCrewTeamPairKeepOpenAndJoinedState(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"creator","products":["work"]},
		{"id":"priya","username":"priya","role":"creator","products":["work"]},
		{"id":"sam","username":"sam","role":"creator","products":["work"]}
	]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "pair-keep", OwnerID: "owner", ProjectID: "pair-keep"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	team := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "pair-keep",
		OwnerID:         "owner",
		Name:            "Keep Open Pair",
		On:              true,
		People:          []crewTeamPerson{{UserID: "priya"}, {UserID: "sam"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-1": {
				ID:      "team-agent-1",
				OwnerID: "owner",
				Tab:     "dev",
				ChatKey: "pair-keep:chat:dev",
				Name:    "Dev agent",
				Place:   "server",
				InTeam:  true,
				Rule:    crewTeamAgentRule{ChatShare: crewChatShareLive},
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	keepTrue := true
	saved, _, view, err := setCrewTeamPairSession(t.Context(), "pair-keep", "owner", "team-agent-1", "start", crewTeamAudienceChosen, []string{"priya"}, &keepTrue)
	if err != nil || view == nil || !view.KeepOpen || view.ExpiresAt != "" {
		t.Fatalf("expected KeepOpen pair with empty expires_at, got err=%v view=%+v", err, view)
	}
	// Session stays active well past the 2-hour idle timeout when KeepOpen is true.
	future := now.Add(crewTeamPairIdleTimeout + 24*time.Hour)
	if !saved.pairAllows("team-agent-1", "priya", future) {
		t.Fatalf("expected KeepOpen pair to remain active past 2h idle timeout")
	}
	if v := saved.pairViewForViewer("team-agent-1", "priya", future); v == nil || !v.KeepOpen || v.ExpiresAt != "" || v.Joined {
		t.Fatalf("expected unjoined KeepOpen view for priya, got %+v", v)
	}

	// Non-paired teammate cannot mark joined; paired teammate Priya can.
	if _, _, _, err := joinCrewTeamPairSession(t.Context(), "pair-keep", "sam", "team-agent-1"); !errors.Is(err, errCrewPairNotVisible) {
		t.Fatalf("expected unpaired sam join refused, got %v", err)
	}
	saved, _, joinedView, err := joinCrewTeamPairSession(t.Context(), "pair-keep", "priya", "team-agent-1")
	if err != nil || joinedView == nil || !joinedView.Joined {
		t.Fatalf("expected priya join recorded, got err=%v view=%+v", err, joinedView)
	}
	// Owner updating scope/keep_open preserves Priya's joined state while Sam stays unjoined.
	keepFalse := false
	saved, _, updatedView, err := setCrewTeamPairSession(t.Context(), "pair-keep", "owner", "team-agent-1", "start", crewTeamAudienceWholeTeam, nil, &keepFalse)
	if err != nil || updatedView == nil || updatedView.KeepOpen || updatedView.ExpiresAt == "" {
		t.Fatalf("expected switching KeepOpen off to restore expires_at, got err=%v view=%+v", err, updatedView)
	}
	if v := saved.pairViewForViewer("team-agent-1", "priya", now); v == nil || !v.Joined {
		t.Fatalf("expected priya to remain joined after owner update, got %+v", v)
	}
	if v := saved.pairViewForViewer("team-agent-1", "sam", now); v == nil || v.Joined {
		t.Fatalf("expected newly added sam to start unjoined, got %+v", v)
	}

	// Stopping and starting a new Pair session clears JoinedBy so teammates get a fresh invite.
	if _, _, _, err := setCrewTeamPairSession(t.Context(), "pair-keep", "owner", "team-agent-1", "stop", "", nil, nil); err != nil {
		t.Fatalf("stop failed: %v", err)
	}
	saved, _, _, err = setCrewTeamPairSession(t.Context(), "pair-keep", "owner", "team-agent-1", "start", crewTeamAudienceWholeTeam, nil, nil)
	if err != nil {
		t.Fatalf("restart failed: %v", err)
	}
	if v := saved.pairViewForViewer("team-agent-1", "priya", now); v == nil || v.Joined {
		t.Fatalf("expected fresh Pair session to clear prior joined state, got %+v", v)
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
			Request: QueryRequest{Query: crewPairPromptWithAttachments("Priya", "looks good", nil)},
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
		{"id":"owner","username":"alex","role":"creator","products":["work"]},
		{"id":"priya","username":"priya","role":"creator","products":["work"]}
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

// Owner, 7 Dec: a Pair started on an online project's chat is saved on the project's record; a Team that includes the
// project shows it to the picked person (row, Join) and never to anyone else.
func TestCrewTeamPairOnOnlineProjectChatReachesLinkedTeam(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"creator","products":["work"]},
		{"id":"priya","username":"priya","role":"creator","products":["work"]},
		{"id":"sam","username":"sam","role":"creator","products":["work"]}
	]}`)
	now := time.Now().UTC()
	project := crewTeam{
		RegistryVersion: 1, ProjectID: "pair-proj", OwnerID: "owner", Name: "Online project", On: true,
		People: []crewTeamPerson{{UserID: "priya"}, {UserID: "sam"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"team-agent-lip":   {ID: "team-agent-lip", OwnerID: "owner", Tab: "lip", ChatKey: "pair-proj:chat:lip", Name: "Lip sync", Place: "server", InTeam: true},
			"team-agent-quiet": {ID: "team-agent-quiet", OwnerID: "owner", Tab: "quiet", ChatKey: "pair-proj:chat:quiet", Name: "Quiet", Place: "server", InTeam: false, Rule: crewTeamAgentRule{ChatShare: crewChatShareSummaries}},
		},
		AgentDefaults: map[string]string{"owner": crewShareOnlyMe},
		Pairs: map[string]crewTeamPairSession{
			"team-agent-lip": {AgentID: "team-agent-lip", OwnerID: "owner", Scope: crewTeamAudienceChosen, People: []string{"priya"}, KeepOpen: true, StartedAt: now, LastActivityAt: now},
		},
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
			"team-agent-stale": {ID: "team-agent-stale", OwnerID: crewTeamProjectMakerID("pair-proj", "owner"), Tab: "quiet", ChatKey: "pair-proj:chat:quiet", Name: "Quiet", Place: "server", InTeam: true, Rule: crewTeamAgentRule{ChatShare: crewChatShareLive}},
		},
	}
	if !linked.pairAllows("team-agent-linked", "priya", now) || linked.pairViewForViewer("team-agent-linked", "priya", now) == nil {
		t.Fatal("the linked Team must show the project's Pair to the picked person")
	}
	if linked.pairAllows("team-agent-linked", "sam", now) {
		t.Fatal("the project's Pair reached someone it was not started with")
	}
	if err := writeCrewTeamAgentFixture(linked); err != nil {
		t.Fatal(err)
	}
	if _, _, view, err := joinCrewTeamPairSession(t.Context(), "mac-team", "priya", "team-agent-linked"); err != nil || view == nil || !view.Joined {
		t.Fatalf("joining from the linked Team must record the join on the project's Pair, got view=%+v err=%v", view, err)
	}
	if _, _, _, err := joinCrewTeamPairSession(t.Context(), "mac-team", "sam", "team-agent-linked"); err == nil {
		t.Fatal("someone outside the Pair joined it from the linked Team")
	}
	// #6102: the project's own record decides every online agent row the Team reads. An Only me chat there is not
	// shared through the Team's stale copy, a shared one stays shared, and the maker's Only me default for new agents
	// is read from the project too.
	read, err := readCrewTeam("mac-team")
	if err != nil {
		t.Fatal(err)
	}
	if stale := read.Agents["team-agent-stale"]; stale.InTeam || stale.Rule.ChatShare != crewChatShareSummaries {
		t.Fatalf("the Team's copy of an Only me online chat was read as shared: in_team=%t chat_share=%q", stale.InTeam, stale.Rule.ChatShare)
	}
	if !read.Agents["team-agent-linked"].InTeam {
		t.Fatal("a shared online chat was read as Only me")
	}
	if got := crewTeamNewAgentDefault(read, crewTeamProjectMakerID("pair-proj", "owner")); got != crewShareOnlyMe {
		t.Fatalf("the maker's new-agent default read from the Team is %q, want the project's Only me", got)
	}
	// #6799: a Pair started from the Team (the owner's Mac app) is on the Team's record; it opens the Only me chat on
	// the project for the picked person, and for nobody else.
	if _, err := updateCrewTeam("mac-team", func(t *crewTeam) (bool, error) {
		t.Pairs = map[string]crewTeamPairSession{
			"team-agent-stale": {AgentID: "team-agent-stale", OwnerID: crewTeamProjectMakerID("pair-proj", "owner"), Scope: crewTeamAudienceChosen, People: []string{"sam"}, KeepOpen: true, StartedAt: now, LastActivityAt: now},
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if !crewTeamPairAllowsFor(t.Context(), "pair-proj", "owner", "pair-proj:chat:quiet", "sam") {
		t.Fatal("a Pair started from the Team must open the online chat for the picked person")
	}
	if crewTeamPairAllowsFor(t.Context(), "pair-proj", "owner", "pair-proj:chat:quiet", "priya") || crewTeamPairAllowsFor(t.Context(), "pair-proj", "owner", "pair-proj:chat:lip", "sam") {
		t.Fatal("a Pair started from the Team opened an online chat it was not started for")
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
