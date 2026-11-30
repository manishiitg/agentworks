package server

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
				InTeam:  true,
				Rule:    crewTeamAgentRule{ChatShare: crewChatShareWrite, Audience: crewTeamAudienceChosen, People: []string{"priya"}},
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
				Rule:    crewTeamAgentRule{ChatShare: crewChatShareWrite},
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
	// Non-chosen teammate refused.
	if _, status, code, _ := admitCrewPairChat(reqAs("sam", "sam", false), "pair-proj", "team-agent-pair"); status != 403 || code != "chat_not_shared" {
		t.Fatalf("expected non-chosen refused, got %d %s", status, code)
	}
	// Team, readable (not Chat together), refused for direct write.
	if _, status, code, _ := admitCrewPairChat(reqAs("priya", "priya", false), "pair-proj", "team-agent-full"); status != 403 || code != "chat_not_writable" {
		t.Fatalf("expected readable (not Chat together) write refused, got %d %s", status, code)
	}
	// Terminal agent refused.
	if _, status, code, _ := admitCrewPairChat(reqAs("priya", "priya", false), "pair-proj", "team-agent-term"); status != 403 || code != "pair_unsupported" {
		t.Fatalf("expected terminal agent refused, got %d %s", status, code)
	}
	// Owner-only slash commands refused.
	if !crewPairChatOwnerOnlySlash("/compact") || !crewPairChatOwnerOnlySlash("/model sonnet") || crewPairChatOwnerOnlySlash("check /api/orders") {
		t.Fatal("owner-only slash command filter mismatch")
	}

	// Own-queue cancel: Priya cancels only her own unstarted queued pair message, never Sam's or started turns.
	ws, _ := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	api := &StreamingAPI{}
	now := time.Now().UTC()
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
		{ID: "team-agent-pair", Kind: "agent", Name: "Checkout refactor", Place: "server", Online: true, ChatShare: crewChatShareWrite},
		{ID: "team-agent-full", Kind: "agent", Name: "Reader", Place: "server", Online: true, ChatShare: crewChatShareLive},
		{ID: "team-agent-term", Kind: "agent", Name: "Terminal", Place: "mac", Online: true, ChatShare: crewChatShareWrite},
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
