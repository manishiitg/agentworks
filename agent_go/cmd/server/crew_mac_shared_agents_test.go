package server

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentprofiles"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	pkgevents "github.com/manishiitg/mcpagent/events"
)

// PLAT-856: a shared Mac agent refused attached chats because they carry messaging permissions,
// not Crew tool permissions. Both sending and reading a reply must use the current shared-agent audience.
func TestMacSharedAgentMessagingConnectionUsesCurrentAudience(t *testing.T) {
	owners := withProjectOwnerRegistry(t)
	if err := owners.Register(projectOwnerRecord{Product: "work", Folder: "crew", ProjectID: "p", OwnerID: "owner"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_PRODUCTS_AVAILABLE_TO_ALL", "")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","products":["work"]},{"id":"member","products":["work"]},{"id":"outsider","products":["work"]},{"id":"disabled","disabled":true,"products":["work"]},{"id":"no-crew","products":["brain"]}]}`)
	if err := crewroot.WriteSync("p", crewroot.SyncBinding{Side: "server", Editing: "local", Mode: "relay", PairID: "pair-test", PeerProjectID: "local-project"}); err != nil {
		t.Fatal(err)
	}
	if !crewRelayTwin("p") {
		t.Fatal("fixture must be a valid Mac Crew twin")
	}
	if err := writeCrewTeam(crewTeam{ProjectID: "p", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "member"}, {UserID: "disabled"}, {UserID: "no-crew"}}}); err != nil {
		t.Fatal(err)
	}
	agents := []macSharedAgent{{Tab: "main", Audience: "team"}, {Tab: "team01", Address: "team-agent", Audience: "team"}}
	if err := writeMacSharedAgents("p", agents); err != nil {
		t.Fatal(err)
	}
	// PLAT-856-563: directory discovery succeeded but owner-prefixed sends failed before Mac address lookup. Other
	// people reach a Mac agent only through its Team (Discovery removed, PLAT-746-1116); the owner uses its own chat.
	for _, tc := range []struct {
		subject, address string
		allowed          bool
	}{{"member", "team-agent", true}, {"outsider", "team-agent", false}, {"owner", "team-agent", false}, {"member", "missing-agent", false}} {
		target, err := resolveSharedMessageAgent(t.Context(), tc.subject, "attached-agent", "owner/"+tc.address)
		if (err == nil) != tc.allowed || tc.allowed && (target.CrewID != "p" || target.Chat.Key != macSharedAgentChatKey("p", "team01")) {
			t.Fatalf("%s to Mac address %q: target=%+v error=%v", tc.subject, tc.address, target, err)
		}
	}
	api := &StreamingAPI{}
	for _, tc := range []struct {
		name, user, tab      string
		scopes               []string
		bound, send, allowed bool
	}{
		// PLAT-856: same-owner Mac relay messages used the hosted-Crew route and were held forever.
		{"own Mac tab goes through its own chat", "owner", "team01", []string{"messages:send"}, true, true, false},
		{"own private Mac tab", "owner", "private01", []string{"messages:read"}, true, false, false},
		{"team send", "member", "team01", []string{"messages:send"}, true, true, true},
		{"team reply read", "member", "main", []string{"messages:read"}, true, false, true},
		{"outside team", "outsider", "team01", []string{"messages:send"}, true, true, false},
		{"private tab", "member", "private01", []string{"messages:read"}, true, false, false},
		{"read permission cannot send", "member", "main", []string{"messages:read"}, true, true, false},
		{"disabled caller", "disabled", "main", []string{"messages:send"}, true, true, false},
		{"no Crew product", "no-crew", "main", []string{"messages:send"}, true, true, false},
		{"unbound Crew permission", "member", "main", []string{"crews:run"}, false, true, true},
		{"unbound messaging alone", "member", "main", []string{"messages:send"}, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := &accesstokens.Token{Scopes: tc.scopes}
			if tc.bound {
				token.BoundAgentID = "attached-agent"
			}
			peer := agentMessageEndpoint{Kind: triggerCallerCrew, ID: "p", UserID: "owner", ChatKey: macSharedAgentChatKey("p", tc.tab)}
			err := api.externalAuthorizeMessagePeer(t.Context(), &UserClaims{UserID: tc.user, AccessToken: token}, peer, tc.send)
			if (err == nil) != tc.allowed {
				t.Fatalf("allowed=%t, error=%v", tc.allowed, err)
			}
		})
	}
	// Quick answer refused the owner's ask to their own In team Mac agent (reason=owner): the person themself is admitted
	// by the Team; their attached agent still is not.
	team := crewTeam{ProjectID: "p", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "member"}}}
	team.Agents = crewTeamAgentFixtures("p", map[string]map[string]bool{"owner": {"team01": true}})
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	var ownTeamAgent string
	for id := range team.Agents {
		ownTeamAgent = id
	}
	own := agentMessageEndpoint{Kind: triggerCallerCrew, ID: "p", UserID: "owner", TeamAgentID: ownTeamAgent, ChatKey: macSharedAgentChatKey("p", "team01")}
	if err := api.externalAuthorizeMessagePeer(t.Context(), &UserClaims{UserID: "owner"}, own, true); err != nil {
		t.Fatalf("the owner's own ask to their In team Mac agent was refused: %v", err)
	}
	if err := api.externalAuthorizeMessagePeer(t.Context(), &UserClaims{UserID: "owner", AccessToken: &accesstokens.Token{BoundAgentID: "attached-agent", Scopes: []string{"messages:send"}}}, own, true); err == nil {
		t.Fatal("the owner's attached agent reached their Mac agent through the server")
	}
	// Private pair-based network replies were removed in PLAT-746-890. Only
	// the login-owned named-agent inbox may carry this private conversation.
	private := agentMessageEndpoint{Kind: triggerCallerCrew, ID: "p", UserID: "owner", ChatKey: macSharedAgentChatKey("p", "private01")}
	attached := &UserClaims{UserID: "owner", AccessToken: &accesstokens.Token{BoundAgentID: "attached-agent", Scopes: []string{"messages:read"}}}
	if err := api.externalAuthorizeMessagePeer(t.Context(), attached, private, false); err == nil {
		t.Fatal("removed private pair-message route still admitted a read")
	}
	forgedOwner := agentMessageEndpoint{Kind: triggerCallerCrew, ID: "p", UserID: "outsider", ChatKey: macSharedAgentChatKey("p", "team01")}
	if err := api.externalAuthorizeMessagePeer(t.Context(), &UserClaims{UserID: "member", AccessToken: &accesstokens.Token{BoundAgentID: "attached-agent", Scopes: []string{"messages:read"}}}, forgedOwner, false); err == nil {
		t.Fatal("a Mac peer with the wrong registered owner was admitted")
	}
	// Owner, 5 Nov: a Mac agent reaches people only through Team. With the Team off, Main's old "everyone" grants a
	// person and their agent nothing (no ask, no Shared with me row, no agent message).
	if err := writeCrewTeam(crewTeam{ProjectID: "p", OwnerID: "owner", People: []crewTeamPerson{{UserID: "member"}}}); err != nil {
		t.Fatal(err)
	}
	if err := writeMacSharedAgents("p", []macSharedAgent{{Tab: "main", Audience: "everyone"}}); err != nil {
		t.Fatal(err)
	}
	if _, reason := macSharedAgentFor("p", "main", "outsider", "owner"); reason == "" {
		t.Fatal("Team off: an everyone audience admitted a person's ask")
	}
	for _, row := range macSharedAgentRows("outsider") {
		t.Fatalf("Team off: listed %v for a person", row["chat_id"])
	}
	main := agentMessageEndpoint{Kind: triggerCallerCrew, ID: "p", UserID: "owner", ChatKey: macSharedAgentChatKey("p", "main")}
	if err := api.externalAuthorizeMessagePeer(t.Context(), &UserClaims{UserID: "outsider", AccessToken: &accesstokens.Token{BoundAgentID: "attached-agent", Scopes: []string{"messages:send"}}}, main, true); err == nil {
		t.Fatal("Team off: an agent outside the Team messaged Main")
	}
	if err := writeCrewTeam(crewTeam{ProjectID: "p", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "member"}, {UserID: "disabled"}, {UserID: "no-crew"}}}); err != nil {
		t.Fatal(err)
	}
	// Team on: an old "everyone" still reaches no one outside the Team.
	if _, reason := macSharedAgentFor("p", "main", "outsider", "owner"); reason == "" {
		t.Fatal("Team on: an everyone audience admitted a person outside the Team")
	}
	if err := writeMacSharedAgents("p", agents); err != nil {
		t.Fatal(err)
	}
	// PLAT-856-536: the Mac answered, but native delivery/validation held its reply
	// because this shared Crew endpoint has no named-agent ShareID.
	store := agentMessageStore{}
	now := time.Now().UTC()
	reply := func(user, tab string) agentConversation {
		return agentConversation{Endpoints: [2]agentMessageEndpoint{
			{UserID: user, Kind: triggerCallerUser, External: true, NamedAgentID: "attached-agent"},
			{UserID: "owner", Kind: triggerCallerCrew, ID: "p", ChatKey: macSharedAgentChatKey("p", tab)},
		}}
	}
	for _, tc := range []struct {
		user, tab string
		allowed   bool
	}{
		{"member", "main", true}, {"member", "team01", true}, {"member", "chosen01", false}, {"outsider", "main", false},
		{"outsider", "team01", false}, {"outsider", "chosen01", false}, {"member", "private01", false},
		{"disabled", "main", false}, {"no-crew", "main", false},
	} {
		t.Run("reply/"+tc.user+"/"+tc.tab, func(t *testing.T) {
			if got := store.shareSenderAllowed(reply(tc.user, tc.tab), 1, tc.user, now); got != tc.allowed {
				t.Fatalf("reply allowed=%t, want %t", got, tc.allowed)
			}
		})
	}
	public := reply("member", "main")
	if store.shareSenderAllowed(public, 1, "outsider", now) {
		t.Fatal("a team audience let someone outside the team read this inbox's reply")
	}
	for _, change := range []struct {
		name string
		edit func(*agentMessageEndpoint)
	}{
		{"wrong owner", func(e *agentMessageEndpoint) { e.UserID = "outsider" }},
		{"external impersonation", func(e *agentMessageEndpoint) { e.External = true }},
		{"guest impersonation", func(e *agentMessageEndpoint) { e.Guest = "outsider" }},
		{"no chat", func(e *agentMessageEndpoint) { e.ChatKey = "" }},
		{"mailbox is not an agent tab", func(e *agentMessageEndpoint) { e.ChatKey = "messages:main" }},
	} {
		t.Run("reply/"+change.name, func(t *testing.T) {
			forged := public
			change.edit(&forged.Endpoints[1])
			if store.shareSenderAllowed(forged, 1, "member", now) {
				t.Fatal("invalid shared-agent endpoint admitted")
			}
		})
	}
	// An already-open inbox does not retain access after its agent is unshared.
	if err := writeMacSharedAgents("p", nil); err != nil {
		t.Fatal(err)
	}
	if store.shareSenderAllowed(public, 1, "member", now) {
		t.Fatal("a queued reply retained its revoked audience")
	}
	for _, send := range []bool{true, false} {
		claims := &UserClaims{UserID: "member", AccessToken: &accesstokens.Token{BoundAgentID: "attached-agent", Scopes: []string{"messages:send", "messages:read"}}}
		if err := api.externalAuthorizeMessagePeer(t.Context(), claims, agentMessageEndpoint{Kind: triggerCallerCrew, ID: "p", UserID: "owner", ChatKey: "p"}, send); err == nil {
			t.Fatalf("revoked audience still admitted send=%t", send)
		}
	}
}

// PLAT-856-509: an agent shared from a Mac Crew. The server decides who is in its audience; the Mac refuses a tab it
// does not share; a sender reads only their own exchange, never another sender's turns or the owner's own.
func TestMacSharedAgentAudienceAndPrivateExchange(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	agents, err := cleanMacSharedAgents([]macSharedAgent{
		{Tab: "writer01", Name: "Writer", Purpose: "Drafts posts", Audience: "team"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = writeMacSharedAgents("p", agents); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, tab, caller, reason string
	}{
		{"In team reaches a member", "writer01", "a", ""},
		{"In team does not reach outside the Team", "writer01", "b", "not_in_audience"},
		{"owner uses their own chat", "writer01", "owner", "owner"},
		{"Main or an unshared tab", "p", "a", "not_shared"},
	} {
		if _, reason := macSharedAudience(readMacSharedAgents("p"), tc.tab, tc.caller, "owner", []string{"a", "c"}); reason != tc.reason {
			t.Fatalf("%s: reason %q, want %q", tc.name, reason, tc.reason)
		}
	}
	if _, err = cleanMacSharedAgents([]macSharedAgent{{Tab: "../x", Name: "x", Purpose: "x", Audience: "team"}}, nil); err == nil {
		t.Fatal("a tab id with path characters was saved")
	}
	// Owner, 5 Nov: sharing needs nothing; a purpose is optional and an agent has no icon.
	if _, err = cleanMacSharedAgents([]macSharedAgent{{Tab: "helper01", Name: "Helper", Audience: "team"}}, nil); err != nil {
		t.Fatalf("an agent without a purpose was refused: %v", err)
	}
	// Owner, 5 Nov: In team or Only me only.
	if _, err = cleanMacSharedAgents([]macSharedAgent{{Tab: "helper01", Name: "Helper", Purpose: "Answers questions", Audience: "everyone"}}, nil); err == nil {
		t.Fatal("an old everyone audience was saved")
	}

	// The Mac refuses before any turn when the tab is not one it shares, or the request is malformed.
	api := &StreamingAPI{}
	args, _ := json.Marshal(map[string]any{"sender_id": "a"})
	for _, tab := range []string{"other01", "../x"} {
		got := api.desktopMacSharedAgent(t.Context(), &UserClaims{UserID: "owner"}, agentprofiles.Profile{}, "p", crewChatCall{Operation: "agent_ask", Tab: tab, Message: "hi", Args: args})
		if got.Status != 403 {
			t.Fatalf("tab %q: the Mac took a message for a tab it does not share: %d", tab, got.Status)
		}
	}

	// a and c both message Writer, and the owner types in that tab too: a reads only a's turn and its answer.
	items := []codeTurnItem{
		{Seq: 1, Turn: "t1", Role: "you", SenderID: "a", Text: "from a"},
		{Seq: 2, Turn: "t1", Role: "assistant", Text: "answer to a"},
		{Seq: 3, Turn: "t2", Role: "you", SenderID: "c", Text: "from c"},
		{Seq: 4, Turn: "t2", Role: "assistant", Text: "answer to c"},
		{Seq: 5, Turn: "t3", Role: "you", Text: "owner's own words"},
		{Seq: 6, Turn: "t3", Role: "assistant", Text: "answer to the owner"},
		// c's message added into a's running turn (asks are queued, so this is only a backstop): neither reads it.
		{Seq: 7, Turn: "t4", Role: "you", SenderID: "a", Text: "a again"},
		{Seq: 8, Turn: "t4", Role: "you", SenderID: "c", Text: "c steered in"},
		{Seq: 9, Turn: "t4", Role: "assistant", Text: "mixed answer"},
	}
	got := senderOwnTurns(items, "a")
	if len(got) != 2 || got[0].Text != "from a" || got[1].Text != "answer to a" {
		t.Fatalf("a read more than its own exchange: %+v", got)
	}
	if got := senderOwnTurns(items, "c"); len(got) != 2 || got[0].Text != "from c" {
		t.Fatalf("c read a mixed turn or someone else's: %+v", got)
	}
	// Two messages from a, close together: each answer is read by its own message, never the other's.
	twice := []codeTurnItem{
		{Seq: 1, Turn: "q1", Role: "you", SenderID: "a", Submission: "msg-1", Text: "first"},
		{Seq: 2, Turn: "q2", Role: "you", SenderID: "a", Submission: "msg-2", Text: "second"},
		{Seq: 3, Turn: "q2", Role: "assistant", Text: "answer to second"},
		{Seq: 4, Turn: "q1", Role: "assistant", Text: "answer to first"},
	}
	if got := submissionTurn(senderOwnTurns(twice, "a"), "msg-1"); len(got) != 2 || got[1].Text != "answer to first" {
		t.Fatalf("msg-1 read another message's answer: %+v", got)
	}
	if len(senderOwnTurns(items, "")) != 0 {
		t.Fatal("an unnamed sender read the tab")
	}
}

// PLAT-856-509: a shared agent's address for other people's agents is unique for its owner, survives a rename, and
// stays reserved while it is off, so turning it back on gives the same address.
func TestMacSharedAgentAddressKeptAndReserved(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	if got := macAgentSlug("  Sales & Leads!! "); got != "sales-leads" {
		t.Fatalf("slug %q", got)
	}
	first := assignMacAgentAddresses(t.Context(), "owner", "p", []macSharedAgent{{Tab: "a1", Name: "Writer"}, {Tab: "a2", Name: "Writer"}}, nil)
	if first[0].Address != "writer" || first[1].Address != "writer-2" {
		t.Fatalf("addresses not unique: %+v", first)
	}
	renamed := assignMacAgentAddresses(t.Context(), "owner", "p", []macSharedAgent{{Tab: "a1", Name: "Editor"}}, first)
	if renamed[0].Address != "writer" {
		t.Fatalf("a rename changed the address: %+v", renamed)
	}
	if len(renamed) != 2 || !renamed[1].Off || renamed[1].Address != "writer-2" {
		t.Fatalf("a turned-off agent lost its reserved address: %+v", renamed)
	}
	again := assignMacAgentAddresses(t.Context(), "owner", "p", []macSharedAgent{{Tab: "a1", Name: "Editor"}, {Tab: "a2", Name: "Writer"}}, renamed)
	if again[1].Address != "writer-2" || again[1].Off {
		t.Fatalf("turning it back on did not reuse its address: %+v", again)
	}
}

// Regression (#6078): in local mode shareOwnerLabel("default") is "unknown", so an agent's own
// directory address is agent:unknown/<name>. resolveSharedMessageAgent must resolve the local
// caller's own agent without refusing with owner_unknown, while still refusing other prefixes.
func TestResolveSharedMessageAgentLocalOwnAddress(t *testing.T) {
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "local")
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("WORKSPACE_DOCS_DIR", t.TempDir())
	t.Setenv("MCP_DATA_DIR", t.TempDir())
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	agentMessageMu.Lock()
	err := saveAgentMessageStore(t.Context(), agentMessageStore{
		Agents: []namedMessageAgent{{ID: "agent-local-1", UserID: "default", Name: "local-helper"}},
	})
	agentMessageMu.Unlock()
	if err != nil {
		t.Fatalf("seed agent store: %v", err)
	}
	target, err := resolveSharedMessageAgent(t.Context(), "default", "sender", "unknown/local-helper")
	if err != nil || target.NamedAgentID != "agent-local-1" {
		t.Fatalf("local own address failed: target=%+v err=%v", target, err)
	}
	if _, err := resolveSharedMessageAgent(t.Context(), "default", "sender", "other/local-helper"); err == nil {
		t.Fatal("expected refusal for non-matching owner prefix")
	}
	if _, err := resolveSharedMessageAgent(t.Context(), "default", "sender", "unknown/missing"); err == nil {
		t.Fatal("expected refusal for missing local agent")
	}
}

// Regression (#8541): Mac/SSH shared-agent asks must stamp canonical message_id alongside
// shared_message_id so EventStore.stampAgentReply attributes completion replies consistently
// across Online, Mac and SSH while keeping existing shared_message_id consumers working.
func TestMacSharedAgentAttributionLinksCanonicalMessageIDAndReply(t *testing.T) {
	store := openClientIdentityTestStore(t, "mac-ask-attr")
	session := "mac-ask-session"
	attr, idempotency := macSharedAgentAttribution("p:chat:mac-main", "ben · Agent", "ben's Agent", "AgentBridge", agentMessageOriginTeamAgent, "ben", "hello", "msg-ask-42", false)
	if attr["message_id"] != "msg-ask-42" || attr["shared_message_id"] != "msg-ask-42" || idempotency == "" {
		t.Fatalf("unexpected attribution=%+v idempotency=%q", attr, idempotency)
	}
	// #9103: the card named the channel ("AgentBridge · Agent") instead of the sending agent.
	if attr["sender_label"] != "ben · Agent" || attr["sender_origin"] != agentMessageOriginTeamAgent {
		t.Fatalf("unexpected attribution=%+v idempotency=%q", attr, idempotency)
	}
	clear := store.ExpectAgentMessageSender(session, "wrapped ask", attr)
	defer clear()
	input := testUserMessage("u1", "wrapped ask")
	input.Data.TurnID = "turn-mac-ask"
	input.Data.Data.(*pkgevents.UserMessageEvent).Metadata = map[string]interface{}{"client_message_id": idempotency}
	store.AddEvent(session, input)
	reply := storeevents.Event{
		ID:   "c1",
		Type: "unified_completion",
		Data: pkgevents.NewAgentEvent(storeevents.NewGenericEventData("unified_completion", map[string]interface{}{"final_result": "answer", "status": "completed"})),
	}
	reply.Data.TurnID = "turn-mac-ask"
	store.AddEvent(session, reply)
	rows := store.LastEventsRaw(session, 10)
	if len(rows) != 2 {
		t.Fatalf("expected 2 events, got %d", len(rows))
	}
	um, _ := rows[0].Data.Data.(*pkgevents.UserMessageEvent)
	if um == nil || um.Metadata["source"] != "agent_message" || um.Metadata["message_id"] != "msg-ask-42" || um.Metadata["shared_message_id"] != "msg-ask-42" {
		t.Fatalf("user_message missing canonical/shared IDs: %#v", um)
	}
	if rows[1].ReplyToAgentMessageID != "msg-ask-42" {
		t.Fatalf("completion ReplyToAgentMessageID=%q, want msg-ask-42", rows[1].ReplyToAgentMessageID)
	}
}
