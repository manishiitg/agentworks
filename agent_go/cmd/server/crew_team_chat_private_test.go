package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	storeevents "github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/accesstokens"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
)

// PLAT-856-509, #7509 access rule: Team or Private is the agent's own person's choice. Private: the server refuses every
// read of the chat by anyone else, on the relay and with the Mac off, and for a chat kept on the server, and the agent is
// not listed for them. Team is listed and readable, and nobody else can change it.
func TestCrewTeamChatPrivateRefusesTeammatesNotItsPerson(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	f, _ := newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	const defaultKey = "team:chat:root-owner"
	f.write(t, externalCommandCrewSettings+"/product.json", `{"schema_version":1,"product":"work","id":"team","title":"Test Team","session_id":"sess-team","default_agent_key":"`+defaultKey+`"}`)
	if err := defaultProductConversationRegistryStore().writeDocument(t.Context(), productConversationRegistryPath("owner"), productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{productConversationRegistryEntryKey(crewProfileID, defaultKey): {ProfileID: crewProfileID, ConversationKey: defaultKey, WorkspacePath: externalCommandCrewRoot, SessionID: "owner-main"}}}); err != nil {
		t.Fatal(err)
	}
	agents := crewTeamAgentFixtures("team", map[string]map[string]bool{"owner": {macDefaultTab: true}, "other": {"agent1": true}})
	for id, a := range agents {
		if a.OwnerID == "owner" {
			a.ChatKey = defaultKey
			agents[id] = a
		}
	}
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "owner-pair", PeerProjectID: "mac-crew"}); err != nil {
		t.Fatal(err)
	}
	// The current registry is the permission source; native tab names alone
	// no longer create identities (registry consolidation dbcc51395c).
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other"}}, Agents: agents}); err != nil {
		t.Fatal(err)
	}
	if err := writeMacSharedAgents("team", []macSharedAgent{{Tab: macDefaultTab, Audience: "team"}}); err != nil {
		t.Fatal(err)
	}
	const conversation, serverKey, serverSession = "private-check", "team:chat:agent1", "other-session"
	// #8444: "scratch" is an ordinary Mac chat the Team record has not saved yet (unregistered), so it is Only me.
	const unregistered = "unregistered-check"
	crewMacTeamTabsCache.Store("team\x00owner", crewMacTeamTabsRead{at: time.Now(), tabs: []crewMacTeamTab{{Person: "owner", Tab: macDefaultTab, ConversationID: conversation}, {Person: "owner", Tab: "scratch", ConversationID: unregistered}}})
	t.Cleanup(func() { crewMacTeamTabsCache.Delete("team\x00owner") })
	crewRelayStreams.append("owner", "team", conversation, crewRelayBatch{Kind: "event", Seq: 1, Body: json.RawMessage(`{"events":[{"content":"owner-chat-text"}]}`)})
	crewRelayStreams.append("owner", "team", unregistered, crewRelayBatch{Kind: "event", Seq: 1, Body: json.RawMessage(`{"events":[{"content":"unregistered-chat-text"}]}`)})
	crewRelayStreams.append("owner", "team", conversation, crewRelayBatch{Kind: "event", Seq: 4, Body: json.RawMessage(`{"events":[{"type":"user_message","sequence":2,"id":"mac-done-question"},{"type":"unified_completion","sequence":3,"id":"mac-done-answer"},{"type":"user_message","sequence":4,"id":"mac-running-question"},{"type":"streaming_chunk","id":"mac-running-partial"}]}`)})
	doc := productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{productConversationRegistryEntryKey(crewProfileID, serverKey): {ProfileID: crewProfileID, ConversationKey: serverKey, SessionID: serverSession}}}
	if err := defaultProductConversationRegistryStore().writeDocument(t.Context(), productConversationRegistryPath("other"), doc); err != nil {
		t.Fatal(err)
	}
	f.api.activeSessions = map[string]*ActiveSessionInfo{serverSession: {UserID: "other", Status: "running", Query: "running-query"}}
	handler := f.api.crewChatRelayMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("server-chat-text"))
	}))
	get := func(who, session, suffix string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/sessions/"+session+"/"+suffix, nil)
		r = mux.SetURLVars(r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: who, Username: who})), map[string]string{"session_id": session})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	macSession := crewChatSessionID("team", conversation)
	refused := func(w *httptest.ResponseRecorder, secret string) bool {
		return w.Code == 403 && strings.Contains(w.Body.String(), "chat_private") && strings.Contains(w.Body.String(), "keeps this chat private") && !strings.Contains(w.Body.String(), secret)
	}

	// Unset is visible: the member reads the owner's Mac agent (Mac off: the relay's copy), the owner the member's server chat.
	if w := get("other", macSession, "events"); w.Code != 200 || !strings.Contains(w.Body.String(), "owner-chat-text") {
		t.Fatalf("unset must stay visible on the Mac-off read: %d %s", w.Code, w.Body.String())
	}
	if w := get("owner", serverSession, "events"); w.Code != 200 {
		t.Fatalf("unset must stay visible on a server chat: %d %s", w.Code, w.Body.String())
	}
	// An open watch from before the change (crewMacTeamWatchAllowed is asked again on each event of a stream).
	open := httptest.NewRequest("GET", "/api/sessions/"+macSession+"/events/stream", nil)
	open = open.WithContext(context.WithValue(open.Context(), UserContextKey, &UserClaims{UserID: "other", Username: "other"}))
	watch, ok := f.api.crewMacTeamWatchContext(open, "team", conversation)
	if !ok || !crewMacTeamWatchAllowed(watch, "team") {
		t.Fatal("the member's watch was not admitted while the chat is visible")
	}
	// An unregistered Mac chat: no watch starts (agentInTeam's join default never decides it) and nothing is relayed.
	if _, ok := f.api.crewMacTeamWatchContext(open, "team", unregistered); ok {
		t.Fatal("a teammate's watch started on an unregistered Mac chat")
	}
	if w := get("other", crewChatSessionID("team", unregistered), "events"); strings.Contains(w.Body.String(), "unregistered-chat-text") {
		t.Fatalf("an unregistered Mac chat reached a teammate: %d", w.Code)
	}

	// #7509 (owner, 12 Dec): one switch, Team or Private (share only_me); only the agent's own person changes it.
	choose := func(who, key, share string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/crew-teams/team/agent-rule", strings.NewReader(`{"agent_key":"`+key+`",`+share+`}`))
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: who, Username: who}))
		w := httptest.NewRecorder()
		handleCrewTeamAgentRule(w, r, "team", who)
		return w
	}
	if w := choose("owner", macDefaultTab, `"pair":"everything"`); w.Code != 400 {
		t.Fatalf("an unknown share choice was accepted: %d", w.Code)
	}
	if w := choose("other", crewMacTabRow("team", crewMacTeamTab{Person: "owner", Tab: macDefaultTab}).ConversationKey, `"pair":"only_me"`); w.Code != 403 {
		t.Fatalf("a member changed the owner's agent: %d %s", w.Code, w.Body.String())
	}
	if w := choose("owner", serverKey, `"pair":"only_me"`); w.Code != 403 {
		t.Fatalf("the Crew's owner changed a member's agent: %d %s", w.Code, w.Body.String())
	}
	if w := get("other", macSession, "events"); w.Code != 200 {
		t.Fatalf("a refused change still took effect: %d", w.Code)
	}
	if w := choose("owner", macDefaultTab, `"pair":"only_me"`); w.Code != 200 || !strings.Contains(w.Body.String(), `"pair":"only_me"`) {
		t.Fatalf("the owner could not make their agent Private: %d %s", w.Code, w.Body.String())
	}
	if w := choose("other", serverKey, `"pair":"only_me"`); w.Code != 200 {
		t.Fatalf("other could not make their own chat Private: %d %s", w.Code, w.Body.String())
	}
	// Saving sharing drops the Mac's tab list cache; the Mac would send it again, the fixture seeds it again.
	crewMacTeamTabsCache.Store("team\x00owner", crewMacTeamTabsRead{at: time.Now(), tabs: []crewMacTeamTab{{Person: "owner", Tab: macDefaultTab, ConversationID: conversation}}})

	// Private: every relay read, including the Mac-off read, is refused to the teammate; the open watch ends.
	for _, suffix := range []string{"events", "status", "events/stream", "queued-messages"} {
		if w := get("other", macSession, suffix); !refused(w, "owner-chat-text") {
			t.Fatalf("%s reached the teammate: %d %s", suffix, w.Code, w.Body.String())
		}
	}
	if crewMacTeamWatchAllowed(watch, "team") {
		t.Fatal("an open watch went on after the chat turned private")
	}
	// A chat kept on the server: every session route and the saved history, for anyone but its person.
	if w := get("owner", serverSession, "events"); !refused(w, "server-chat-text") {
		t.Fatalf("a member's private server chat reached the owner: %d %s", w.Code, w.Body.String())
	}
	if w := get("other", serverSession, "events"); w.Code != 200 {
		t.Fatalf("its person lost their own chat: %d %s", w.Code, w.Body.String())
	}
	view := func(who string) *http.Request {
		r := httptest.NewRequest("GET", "/api/chat-history/sessions/"+serverSession, nil)
		return mux.SetURLVars(r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: who, Username: who})), map[string]string{"session_id": serverSession})
	}
	if f.api.crewSessionTabView(view("owner"), serverSession) {
		t.Fatal("a private chat still counts as a readable tab")
	}
	history := httptest.NewRecorder()
	// Through the /api middleware, as the server mounts it.
	f.api.crewChatRelayMiddleware(getChatHistoryConversationHandler(f.api)).ServeHTTP(history, view("owner"))
	if !refused(history, "server-chat-text") {
		t.Fatalf("saved history of a private chat: %d %s", history.Code, history.Body.String())
	}

	// Editing the card never opens a private chat, and only the agent's owner can edit it.
	if w := choose("owner", serverKey, `"features":"Billing"`); w.Code != 403 {
		t.Fatalf("another person's card: %d", w.Code)
	}
	if w := choose("owner", macDefaultTab, `"features":"Billing","responsibilities":"Answer billing questions"`); w.Code != 200 {
		t.Fatalf("own card: %d", w.Code)
	}
	// A Private agent is not listed for a teammate.
	saved, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range crewTeamTabFor(t.Context(), saved, "other").Agents {
		if row.OwnerID == "owner" && row.Tab == macDefaultTab {
			t.Fatal("a Private agent was listed for a teammate")
		}
	}

	// Team again: listed and readable, the card kept.
	if w := choose("owner", macDefaultTab, `"pair":"whole_team"`); w.Code != 200 || !strings.Contains(w.Body.String(), `"pair":"whole_team"`) {
		t.Fatalf("back to Team: %d %s", w.Code, w.Body.String())
	}
	saved, _ = readCrewTeam("team")
	if rule := saved.agentRule("owner", macDefaultTab); rule.WhenOthersAsk != "" || rule.Features != "Billing" || rule.Responsibilities != "Answer billing questions" {
		t.Fatal("sharing again must preserve the card")
	}
	crewMacTeamTabsCache.Store("team\x00owner", crewMacTeamTabsRead{at: time.Now(), tabs: []crewMacTeamTab{{Person: "owner", Tab: macDefaultTab, ConversationID: conversation}}})
	if w := get("other", macSession, "events"); w.Code != 200 || !strings.Contains(w.Body.String(), "owner-chat-text") {
		t.Fatalf("Team again must be readable: %d %s", w.Code, w.Body.String())
	}
}

// #8444: Share ("Let the Team ask it") grants messaging only, never transcript history.
// History reads and crewTeamChatReadable must allow owner and paired teammates (chosen or whole team),
// while refusing unchosen teammates on Chosen+Share agents and teammates on Share-only (OnlyMe) agents,
// including after revocation.
func TestCrewTeamReadChatAndChatReadableRespectPairOverShare(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	_, _ = newExternalCrewCommandFixture(t)
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"u-priya","username":"priya","role":"member","products":["work"]},
		{"id":"u-charlie","username":"charlie","role":"member","products":["work"]}
	]}`)

	const project = "proj-read-pair-vs-share"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project, Users: []string{"u-priya", "u-charlie"}}); err != nil {
		t.Fatal(err)
	}
	const (
		idChosen     = "team-agent-aaaa1111-1111-4111-8111-111111111111"
		idSharedOnly = "team-agent-bbbb2222-2222-4222-8222-222222222222"
		idInviteOnly = "team-agent-cccc3333-3333-4333-8333-333333333333"
	)
	const termSessionID = "11111111-1111-4111-8111-111111111111"
	team := crewTeam{
		RegistryVersion: 1,
		On:              true,
		ProjectID:       project,
		Name:            "Audit Team",
		OwnerID:         "owner",
		People:          []crewTeamPerson{{UserID: "u-priya"}, {UserID: "u-charlie"}},
		Agents: map[string]crewTeamRegisteredAgent{
			idChosen: {
				ID: idChosen, OwnerID: "owner", Name: "ChosenAgent", Tab: "tab-chosen",
				ChatKey: project + codeChatSideMarker + "tab-chosen", Place: "online",
				InTeam: false, People: []string{"u-priya"}, Shared: true,
			},
			idSharedOnly: {
				ID: idSharedOnly, OwnerID: "owner", Name: "AskOnlyTerm", Kind: "terminal",
				ChatKey: termSessionID, Place: "mac", InTeam: false, Shared: true,
				Terminal: &crewTeamTerminal{NamedAgentID: "named-term-1", Provider: "claude", AttachmentID: "att-1"},
			},
			idInviteOnly: {
				ID: idInviteOnly, OwnerID: "owner", Name: "InvitedOnly", Tab: "tab-invite",
				ChatKey: project + codeChatSideMarker + "tab-invite", Place: "online",
				InTeam: false, People: []string{"u-priya"}, Shared: false,
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	writeSynced := func(agentID string, b crewOfflineBinding, marker string) {
		dir, err := crewOfflineWritableDirectory(project, agentID)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, marker))
		raw = append(raw, '\n')
		h, err := readCrewOfflineHistory(dir, b)
		if err != nil {
			t.Fatal(err)
		}
		delta, err := chunkReader(bytes.NewReader(raw), int64(len(raw)), false, func(id string, data []byte) error {
			return putChunk(filepath.Join(dir, "chunks"), id, data)
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := commitCrewOfflineDelta(project, agentID, dir, h, crewOfflineDelta{crewOfflineBinding: b, Offset: 0, PreviousTailHash: h.TailHash, Delta: delta, SourceSize: int64(len(raw))}); err != nil {
			t.Fatal(err)
		}
	}
	writeSynced(idChosen, crewOfflineBinding{Provider: "agentworks", Session: "product-chosen", Attachment: "conversation-chosen"}, "chosen-marker")
	writeSynced(idSharedOnly, crewOfflineBinding{Provider: "claude", Session: termSessionID, Attachment: "att-1"}, "term-marker")
	writeSynced(idInviteOnly, crewOfflineBinding{Provider: "agentworks", Session: "product-invite", Attachment: "conversation-invite"}, "invite-marker")

	// crewTeamChatReadable must gate on viewer's read permission (pair or owner), never Share-only.
	if !crewTeamChatReadable(team, team.Agents[idChosen], "owner") {
		t.Fatal("owner must see own chat as readable")
	}
	if !crewTeamChatReadable(team, team.Agents[idChosen], "u-priya") {
		t.Fatal("chosen teammate must see paired chat as readable")
	}
	if crewTeamChatReadable(team, team.Agents[idChosen], "u-charlie") {
		t.Fatal("unchosen teammate must not see Chosen+Share chat as readable")
	}
	if crewTeamChatReadable(team, team.Agents[idSharedOnly], "u-priya") {
		t.Fatal("teammate must not see Share-only terminal chat as readable")
	}

	priyaCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "u-priya"})
	charlieCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "u-charlie"})
	ownerCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})

	chosenAddr := crewTeamAgentAddress(project, idChosen)
	if res, err := crewTeamReadChat(priyaCtx, "u-priya", chosenAddr, map[string]any{"query": "chosen-marker"}); err != nil || res["agent"] != "ChosenAgent" {
		t.Fatalf("chosen teammate read failed: res=%#v err=%v", res, err)
	}
	if res, err := crewTeamReadChat(ownerCtx, "owner", chosenAddr, map[string]any{"query": "chosen-marker"}); err != nil || res["agent"] != "ChosenAgent" {
		t.Fatalf("owner read failed: res=%#v err=%v", res, err)
	}
	if _, err := crewTeamReadChat(charlieCtx, "u-charlie", chosenAddr, map[string]any{"query": "chosen-marker"}); err == nil {
		t.Fatal("unchosen teammate read Chosen+Share chat history; expected refusal")
	}

	// Explicit pair invite without Share (invitedChatHistory) works for chosen (including View only, #8510),
	// refuses unchosen, and stops once revoked.
	inviteAddr := crewTeamAgentAddress(project, idInviteOnly)
	if res, err := crewTeamReadChat(priyaCtx, "u-priya", inviteAddr, map[string]any{"query": "invite-marker"}); err != nil || res["agent"] != "InvitedOnly" {
		t.Fatalf("explicit invite read failed: res=%#v err=%v", res, err)
	}
	if _, err := crewTeamReadChat(charlieCtx, "u-charlie", inviteAddr, map[string]any{"query": "invite-marker"}); err == nil {
		t.Fatal("unchosen teammate read invite-only chat; expected refusal")
	}
	viewOnly := team
	viewAg := viewOnly.Agents[idInviteOnly]
	viewAg.PairAccess = &crewPairAccess{Default: "view"}
	viewOnly.Agents[idInviteOnly] = viewAg
	if err := writeCrewTeamAgentFixture(viewOnly); err != nil {
		t.Fatal(err)
	}
	if !crewTeamChatReadable(viewOnly, viewOnly.Agents[idInviteOnly], "u-priya") {
		t.Fatal("view-only teammate must still see paired chat as readable")
	}
	if res, err := crewTeamReadChat(priyaCtx, "u-priya", inviteAddr, map[string]any{"query": "invite-marker"}); err != nil || res["agent"] != "InvitedOnly" {
		t.Fatalf("view-only teammate read failed: res=%#v err=%v", res, err)
	}
	revoked := viewOnly
	ag := revoked.Agents[idInviteOnly]
	ag.People = nil
	ag.PairAccess = nil
	ag.Shared = true // revoked pair while still shared
	revoked.Agents[idInviteOnly] = ag
	if err := writeCrewTeamAgentFixture(revoked); err != nil {
		t.Fatal(err)
	}
	if _, err := crewTeamReadChat(priyaCtx, "u-priya", inviteAddr, map[string]any{"query": "invite-marker"}); err == nil {
		t.Fatal("revoked teammate still read chat history after pair removal; expected refusal")
	}
}

// #8444, #8491: online co-owners see one another's chats without a Pair,
// but their agent access and Mac Team reads still follow Pair.
func TestCrewSessionAndSideTabReadsEnforcePairedAndUnregistered(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true},{"id":"chosen","username":"chosen","can_create":true},{"id":"uninvited","username":"uninvited","can_create":true},{"id":"member","username":"member","can_create":true}]}`)
	root := crewOwnerTabsFixture(t, env, "chosen", "uninvited")
	// The server tab fixture overrides the registry. The relay also resolves the
	// physical project via crewroot.Lookup, so point it at the very same record.
	t.Setenv("AGENTWORKS_STATE_ROOT", filepath.Dir(defaultProjectOwners().dir))
	if err := os.MkdirAll(filepath.Join(os.Getenv("WORKSPACE_DOCS_PATH"), root), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := defaultProjectOwners().AddUser("work", "owner-tabs", "member"); err != nil {
		t.Fatal(err)
	}

	const (
		wholeKey   = "beta:chat:whole-tab"
		chosenKey  = "beta:chat:chosen-tab"
		unregKey   = "beta:chat:unreg-tab"
		wholeSess  = "sess-whole"
		chosenSess = "sess-chosen"
		unregSess  = "sess-unreg"
	)
	store := defaultProductConversationRegistryStore()
	ownerDoc := productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{
			productConversationRegistryEntryKey(crewProfileID, wholeKey):  {ProfileID: crewProfileID, ConversationKey: wholeKey, WorkspacePath: root, SessionID: wholeSess},
			productConversationRegistryEntryKey(crewProfileID, chosenKey): {ProfileID: crewProfileID, ConversationKey: chosenKey, WorkspacePath: root, SessionID: chosenSess},
			productConversationRegistryEntryKey(crewProfileID, unregKey):  {ProfileID: crewProfileID, ConversationKey: unregKey, WorkspacePath: root, SessionID: unregSess},
		},
		Agents: map[string]ProductAgentIdentity{
			productConversationRegistryEntryKey(crewProfileID, wholeKey):  {Name: "Whole Tab"},
			productConversationRegistryEntryKey(crewProfileID, chosenKey): {Name: "Chosen Tab"},
			productConversationRegistryEntryKey(crewProfileID, unregKey):  {Name: "Unreg Tab"},
		},
	}
	if err := store.writeDocument(t.Context(), productConversationRegistryPath("owner"), ownerDoc); err != nil {
		t.Fatal(err)
	}
	env.api.activeSessions = map[string]*ActiveSessionInfo{
		wholeSess:  {UserID: "owner", Status: "idle", WorkspacePath: root},
		chosenSess: {UserID: "owner", Status: "idle", WorkspacePath: root},
		unregSess:  {UserID: "owner", Status: "idle", WorkspacePath: root},
	}
	// Seed team.json with wholeKey paired Whole Team and chosenKey paired only with chosen;
	// unregKey is intentionally absent from team.json.
	agents := crewTeamAgentFixtures("beta", map[string]map[string]bool{"owner": {"whole-tab": true, "chosen-tab": false}})
	for id, a := range agents {
		switch a.Tab {
		case "whole-tab":
			a.ChatKey = wholeKey
		case "chosen-tab":
			a.ChatKey = chosenKey
			a.People = []string{"chosen"}
		}
		agents[id] = a
	}
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "beta", OwnerID: "owner", On: true, SharingModel: crewTeamSharingModel, Agents: agents}); err != nil {
		t.Fatal(err)
	}

	reqFor := func(user, session string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/sessions/"+session+"/events", nil)
		return mux.SetURLVars(r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user, Username: user})), map[string]string{"session_id": session})
	}
	relay := env.api.crewChatRelayMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	relayCode := func(user, session string) int {
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, reqFor(user, session))
		return w.Code
	}
	sideRows := func(user string) map[string]AgentProfileSideChat {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/agent-profiles/work/side-chats?project_id=beta", nil)
		r = mux.SetURLVars(r.WithContext(internalBotRequestContext(r.Context(), user)), map[string]string{"id": "work"})
		w := httptest.NewRecorder()
		env.api.handleListAgentProfileSideChats(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("side-chats for %s: %d %s", user, w.Code, w.Body.String())
		}
		var rows []AgentProfileSideChat
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		got := map[string]AgentProfileSideChat{}
		for _, row := range rows {
			if _, dup := got[row.ConversationKey]; dup || row.CanWrite != (row.TabOwnerID == user) {
				t.Fatalf("duplicate or wrong control on %q for %s", row.ConversationKey, user)
			}
			got[row.ConversationKey] = row
		}
		return got
	}
	sideKeys := func(user string) map[string]bool {
		t.Helper()
		got := map[string]bool{}
		for k := range sideRows(user) {
			got[k] = true
		}
		return got
	}
	for _, user := range []string{"chosen", "uninvited", "owner"} {
		rows := sideRows(user)
		for _, k := range []string{wholeKey, chosenKey, unregKey} {
			row, ok := rows[k]
			if !ok {
				t.Fatalf("project chat %s missing for %s", k, user)
			}
			wantCoOwner := user != "owner"
			if row.CoOwnerRead != wantCoOwner {
				t.Fatalf("side-chats %s for %s: CoOwnerRead=%t, want %t", k, user, row.CoOwnerRead, wantCoOwner)
			}
		}
	}
	if sideKeys("member")[unregKey] {
		t.Fatal("a Member gained the co-owner view")
	}
	// Team-on tab reply also emits explicit CoOwnerReadIDs for builders and omits them for Members (#8491).
	betaTeam, err := readCrewTeam("beta")
	if err != nil {
		t.Fatal(err)
	}
	if got := crewTeamTabFor(t.Context(), betaTeam, "uninvited").CoOwnerReadIDs; !slices.Contains(got, "owner") || !slices.Contains(got, "chosen") || slices.Contains(got, "uninvited") || slices.Contains(got, "member") {
		t.Fatalf("Team-on CoOwnerReadIDs for uninvited = %v, want owner+chosen only", got)
	}
	if got := crewTeamTabFor(t.Context(), betaTeam, "member").CoOwnerReadIDs; len(got) != 0 {
		t.Fatalf("Team-on CoOwnerReadIDs for member = %v, want empty", got)
	}
	// Reading a tab must not grant a sender access to its agent.
	for _, user := range []string{"chosen", "uninvited"} {
		tabs, err := crewOwnerChatRecords(t.Context(), user, crewProfileID, "beta", root)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, tab := range tabs {
			got[tab.Record.ConversationKey] = true
		}
		if !got[wholeKey] || got[chosenKey] != (user == "chosen") || got[unregKey] {
			t.Fatalf("agent access changed for %s: %v", user, got)
		}
	}
	if _, found, err := crewTabForKey(t.Context(), "chosen", crewProfileID, unregKey, root); err != nil || found {
		t.Fatalf("unpaired action lookup: found=%t err=%v", found, err)
	}
	if crewTabWriteError(t.Context(), "chosen", crewProfileID, unregKey, root) == nil || env.api.canUseSessionIDForQuery(reqFor("chosen", unregSess), unregSess) || env.api.canAccessTerminalSession(reqFor("chosen", unregSess), unregSess) {
		t.Fatal("co-owner view granted chat control or terminal access")
	}

	// Session read checks (crewSessionTabView + crewSessionChatLimit via middleware).
	cases := []struct {
		name     string
		user     string
		session  string
		wantView bool
		wantCode int
	}{
		{"chosen reads whole-team", "chosen", wholeSess, true, http.StatusOK},
		{"uninvited reads whole-team", "uninvited", wholeSess, true, http.StatusOK},
		{"chosen reads chosen-paired", "chosen", chosenSess, true, http.StatusOK},
		{"co-owner outside Pair can still read", "uninvited", chosenSess, true, http.StatusOK},
		{"co-owner reads unregistered", "chosen", unregSess, true, http.StatusOK},
		{"member refused unregistered", "member", unregSess, false, http.StatusForbidden},
		{"owner reads own unregistered", "owner", unregSess, false, http.StatusOK},
	}
	for _, tc := range cases {
		if got := env.api.crewSessionTabView(reqFor(tc.user, tc.session), tc.session); got != tc.wantView {
			t.Errorf("%s: crewSessionTabView=%t, want %t", tc.name, got, tc.wantView)
		}
		if got := relayCode(tc.user, tc.session); got != tc.wantCode {
			t.Errorf("%s: relay status=%d, want %d", tc.name, got, tc.wantCode)
		}
	}

	// Chats opened later by another builder are visible in both directions.
	// A Member working in that same project does not expose their own thread.
	for _, maker := range []string{"chosen", "member"} {
		key, session := "beta:chat:new-"+maker, "new-"+maker
		doc := productConversationRegistryDocument{Entries: map[string]ProductConversationRecord{
			productConversationRegistryEntryKey(crewProfileID, key): {ProfileID: crewProfileID, ConversationKey: key, WorkspacePath: root, SessionID: session},
		}}
		if err := store.writeDocument(t.Context(), productConversationRegistryPath(maker), doc); err != nil {
			t.Fatal(err)
		}
		env.api.activeSessions[session] = &ActiveSessionInfo{UserID: maker, Status: "idle", WorkspacePath: root}
		for _, viewer := range []string{"owner", "uninvited"} {
			want := maker == "chosen"
			if sideKeys(viewer)[key] != want || env.api.crewSessionTabView(reqFor(viewer, session), session) != want {
				t.Fatalf("wrong access to %s chat by %s", maker, viewer)
			}
		}
	}
	// When team.json has ONLY Whole-Team registered agents (previously skipped by anyChatLimit),
	// a Member must not see unregistered chats on the server or Mac relay.
	onlyWhole := crewTeamAgentFixtures("beta", map[string]map[string]bool{"owner": {"whole-tab": true}})
	for id, a := range onlyWhole {
		a.ChatKey = wholeKey
		onlyWhole[id] = a
	}
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "beta", OwnerID: "owner", On: true, SharingModel: crewTeamSharingModel, People: []crewTeamPerson{{UserID: "chosen"}}, Agents: onlyWhole}); err != nil {
		t.Fatal(err)
	}
	if got := relayCode("member", unregSess); got != http.StatusForbidden {
		t.Fatalf("unregistered server session with all-InTeam team.json: %d, want 403", got)
	}

	// Mac relay: unregistered tab is refused even when another tab is Whole Team; Team off refuses Whole Team tab too.
	if err := crewroot.WriteSync("beta", crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "owner-pair", PeerProjectID: "mac-beta"}); err != nil {
		t.Fatal(err)
	}
	const macWholeConv, macUnregConv = "conv-whole", "conv-unreg"
	crewMacTeamTabsCache.Store("beta\x00owner", crewMacTeamTabsRead{at: time.Now(), tabs: []crewMacTeamTab{
		{Person: "owner", Tab: "whole-tab", ConversationID: macWholeConv},
		{Person: "owner", Tab: "unreg-tab", ConversationID: macUnregConv},
	}})
	t.Cleanup(func() { crewMacTeamTabsCache.Delete("beta\x00owner") })
	crewRelayStreams.append("owner", "beta", macWholeConv, crewRelayBatch{Kind: "event", Seq: 1, Body: json.RawMessage(`{"events":[{"content":"shared-mac"}]}`)})
	crewRelayStreams.append("owner", "beta", macUnregConv, crewRelayBatch{Kind: "event", Seq: 1, Body: json.RawMessage(`{"events":[{"content":"private-mac"}]}`)})
	if got := relayCode("chosen", crewChatSessionID("beta", macWholeConv)); got != http.StatusOK {
		t.Fatalf("paired Mac tab: %d, want 200", got)
	}
	if got := relayCode("chosen", crewChatSessionID("beta", macUnregConv)); got != http.StatusForbidden {
		t.Fatalf("unregistered Mac tab with all-InTeam team.json: %d, want 403", got)
	}
	if limit := env.api.crewMacChatLimit(reqFor("owner", crewChatSessionID("beta", macUnregConv)), "beta", macUnregConv); limit != nil {
		t.Fatalf("owner refused own unregistered Mac tab: %+v", limit)
	}
	// Team turned off: Whole-Team tab is refused directly by crewMacChatLimit as well as the relay gate.
	if err := writeCrewTeamAgentFixture(crewTeam{ProjectID: "beta", OwnerID: "owner", On: false, SharingModel: crewTeamSharingModel, People: []crewTeamPerson{{UserID: "chosen"}}, Agents: onlyWhole}); err != nil {
		t.Fatal(err)
	}
	if limit := env.api.crewMacChatLimit(reqFor("owner", crewChatSessionID("beta", macWholeConv)), "beta", macWholeConv); limit != nil {
		t.Fatal("owner lost access to own Mac chat while Team is off")
	}
	if limit := env.api.crewMacChatLimit(reqFor("chosen", crewChatSessionID("beta", macWholeConv)), "beta", macWholeConv); limit == nil {
		t.Fatal("crewMacChatLimit admitted Whole-Team Mac tab while Team is off")
	}
	if got := relayCode("chosen", crewChatSessionID("beta", macWholeConv)); got != http.StatusForbidden {
		t.Fatalf("Mac tab with Team off: %d, want 403", got)
	}
	if got := crewCoOwnerReadPeerIDs("beta", "chosen"); len(got) != 0 {
		t.Fatalf("Mac relay CoOwnerReadIDs = %v, want empty", got)
	}

	// Existing chats without team.json follow role changes without rewriting the chat.
	const noTeamKey, noTeamSess = "delta:chat:solo-tab", "sess-no-team"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: "delta", ProjectID: "delta", OwnerID: "owner", CoOwners: []string{"chosen"}, Shared: true, Private: true}); err != nil {
		t.Fatal(err)
	}
	env.mock.mu.Lock()
	env.mock.files["Crew/delta/product.json"] = `{"schema_version":1,"product":"work","id":"delta","title":"Delta"}`
	env.mock.mu.Unlock()
	ownerDoc.Entries[productConversationRegistryEntryKey(crewProfileID, noTeamKey)] = ProductConversationRecord{ProfileID: crewProfileID, ConversationKey: noTeamKey, WorkspacePath: "Crew/delta", SessionID: noTeamSess}
	if err := store.writeDocument(t.Context(), productConversationRegistryPath("owner"), ownerDoc); err != nil {
		t.Fatal(err)
	}
	env.api.activeSessions[noTeamSess] = &ActiveSessionInfo{UserID: "owner", Status: "idle", WorkspacePath: "Crew/delta"}
	if !env.api.crewSessionTabView(reqFor("chosen", noTeamSess), noTeamSess) || relayCode("chosen", noTeamSess) != http.StatusOK {
		t.Fatal("co-owner lost an existing chat without team.json")
	}
	if got := crewTeamTabFor(t.Context(), crewTeam{ProjectID: "delta", OwnerID: "owner", On: false}, "chosen").CoOwnerReadIDs; !slices.Contains(got, "owner") {
		t.Fatalf("Team-off CoOwnerReadIDs for chosen = %v, want owner", got)
	}
	if _, err := defaultProjectOwners().AddUser("work", "delta", "chosen"); err != nil {
		t.Fatal(err)
	}
	if env.api.crewSessionTabView(reqFor("chosen", noTeamSess), noTeamSess) || relayCode("chosen", noTeamSess) != http.StatusForbidden {
		t.Fatal("a former co-owner kept their co-owner view as a Member")
	}
	if got := crewTeamTabFor(t.Context(), crewTeam{ProjectID: "delta", OwnerID: "owner", On: false}, "chosen").CoOwnerReadIDs; len(got) != 0 {
		t.Fatalf("revoked co-owner CoOwnerReadIDs = %v, want empty", got)
	}
	if got := relayCode("owner", noTeamSess); got != http.StatusOK {
		t.Fatalf("owner lost own session when team.json absent: %d, want 200", got)
	}
}

// #8602: an online project co-owner reads inactive durable peer chats (including forks)
// and unstarted peer tabs without Pair, while Members, outsiders, scoped tokens and
// revoked co-owners stay denied and co-owners never gain write/control authority.
func TestCoOwnerDurableReadPopulatedForkAndUnstartedChat(t *testing.T) {
	env := newTriggerLinkEnv(t)
	env.api.agentProfiles = env.svc.registry
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("WORKSPACE_DOCS_PATH", t.TempDir())
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true},{"id":"coowner","username":"coowner","can_create":true},{"id":"member","username":"member","can_create":true},{"id":"outsider","username":"outsider","can_create":true}]}`)

	root := crewOwnerTabsFixture(t, env, "coowner")
	if _, err := defaultProjectOwners().AddUser("work", "owner-tabs", "member"); err != nil {
		t.Fatal(err)
	}

	journal, err := storeevents.OpenSQLiteEventJournal(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	eventStore := storeevents.NewEventStore(10)
	t.Cleanup(eventStore.Stop)
	eventStore.SetDurableJournal(journal)
	env.api.eventStore = eventStore
	env.api.runtimeCoordinator = NewRuntimeCoordinator()
	env.api.activeSessions = map[string]*ActiveSessionInfo{} // strictly inactive SQLite-backed reads

	const (
		forkKey     = "beta:chat:fork-1"
		emptyKey    = "beta:chat:empty-1"
		forkSess    = "product-fork-1"
		emptySess   = "product-empty-1"
		missingSess = "product-missing-1"
	)
	eventStore.SetSessionOwner(forkSess, "owner")
	if err := eventStore.SetSessionPersistenceClass(forkSess, storeevents.SessionPersistenceInteractiveChat); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	eventStore.AddEvent(forkSess, storeevents.Event{ID: "u1", Type: "user_message", SessionID: forkSess, Timestamp: now})
	eventStore.AddEvent(forkSess, storeevents.Event{ID: "a1", Type: "unified_completion", SessionID: forkSess, Timestamp: now.Add(time.Second)})

	regStore := defaultProductConversationRegistryStore()
	ownerDoc := productConversationRegistryDocument{
		Entries: map[string]ProductConversationRecord{
			productConversationRegistryEntryKey(crewProfileID, forkKey):  {ProfileID: crewProfileID, ConversationKey: forkKey, ResourceID: "beta", WorkspacePath: root, SessionID: forkSess},
			productConversationRegistryEntryKey(crewProfileID, emptyKey): {ProfileID: crewProfileID, ConversationKey: emptyKey, ResourceID: "beta", WorkspacePath: root, SessionID: emptySess},
		},
		Agents: map[string]ProductAgentIdentity{
			productConversationRegistryEntryKey(crewProfileID, forkKey):  {Name: "Forked Peer"},
			productConversationRegistryEntryKey(crewProfileID, emptyKey): {Name: "Unstarted Peer"},
		},
	}
	if err := regStore.writeDocument(t.Context(), productConversationRegistryPath("owner"), ownerDoc); err != nil {
		t.Fatal(err)
	}

	getDurable := func(claims *UserClaims, session, extraQuery string) (int, GetEventsResponse) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+session+"/events?durable_chat=1&limit=40&view=messages&working_set=session"+extraQuery, nil)
		req = mux.SetURLVars(req.WithContext(context.WithValue(req.Context(), UserContextKey, claims)), map[string]string{"session_id": session})
		w := httptest.NewRecorder()
		env.api.handleGetSessionEvents(w, req)
		var out GetEventsResponse
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode events response for %s/%s: %v", claims.UserID, session, err)
			}
		}
		return w.Code, out
	}
	claimsFor := func(user string) *UserClaims { return &UserClaims{UserID: user, Username: user} }
	reqFor := func(claims *UserClaims, session string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+session+"/events", nil)
		return mux.SetURLVars(req.WithContext(context.WithValue(req.Context(), UserContextKey, claims)), map[string]string{"session_id": session})
	}

	// 1. Populated inactive fork: co-owner reads non-empty history without Pair, with no control/write authority.
	if code, resp := getDurable(claimsFor("coowner"), forkSess, "&workspace_path="+root); code != http.StatusOK || len(resp.Events) != 2 {
		t.Fatalf("co-owner populated fork read: code=%d events=%d, want 200 with 2 events", code, len(resp.Events))
	}
	if env.api.crewSessionCanControl(reqFor(claimsFor("coowner"), forkSess), forkSess) {
		t.Fatal("co-owner gained control of peer fork without Pair")
	}
	if err := crewTabWriteError(t.Context(), "coowner", crewProfileID, forkKey, root); err == nil {
		t.Fatal("co-owner bypassed write restriction on peer fork")
	}
	for _, denied := range []string{"member", "outsider"} {
		if code, _ := getDurable(claimsFor(denied), forkSess, "&workspace_path="+root); code != http.StatusNotFound {
			t.Fatalf("%s read populated fork: code=%d, want 404", denied, code)
		}
	}

	// 2. Unstarted peer chat (no SQLite rows): co-owner gets empty 200 both with and without workspace_path; others get 404.
	if code, resp := getDurable(claimsFor("coowner"), emptySess, "&workspace_path="+root); code != http.StatusOK || len(resp.Events) != 0 {
		t.Fatalf("co-owner unstarted peer read with workspace: code=%d events=%d, want 200 with 0 events", code, len(resp.Events))
	}
	if code, resp := getDurable(claimsFor("coowner"), emptySess, ""); code != http.StatusOK || len(resp.Events) != 0 {
		t.Fatalf("co-owner unstarted peer read without workspace: code=%d events=%d, want 200 with 0 events", code, len(resp.Events))
	}
	for _, denied := range []string{"member", "outsider"} {
		if code, _ := getDurable(claimsFor(denied), emptySess, "&workspace_path="+root); code != http.StatusNotFound {
			t.Fatalf("%s read unstarted peer chat with workspace: code=%d, want 404", denied, code)
		}
		if code, _ := getDurable(claimsFor(denied), emptySess, ""); code != http.StatusNotFound {
			t.Fatalf("%s read unstarted peer chat without workspace: code=%d, want 404", denied, code)
		}
	}
	if code, _ := getDurable(claimsFor("coowner"), missingSess, "&workspace_path="+root); code != http.StatusNotFound {
		t.Fatalf("co-owner read unknown session: code=%d, want 404", code)
	}
	otherCrewToken := &UserClaims{
		UserID:      "coowner",
		Username:    "coowner",
		AccessToken: &accesstokens.Token{Scopes: []string{"crews:read"}, CrewIDs: []string{"other-project"}},
	}
	if code, _ := getDurable(otherCrewToken, emptySess, "&workspace_path="+root); code != http.StatusNotFound {
		t.Fatalf("wrong-crew token read unstarted peer chat: code=%d, want 404", code)
	}

	// 3. Revoking co-owner (moving to Member/Users) immediately denies both populated and unstarted peer reads.
	if _, err := defaultProjectOwners().AddUser("work", "owner-tabs", "coowner"); err != nil {
		t.Fatal(err)
	}
	if code, _ := getDurable(claimsFor("coowner"), forkSess, "&workspace_path="+root); code != http.StatusNotFound {
		t.Fatalf("revoked co-owner still read populated fork: code=%d, want 404", code)
	}
	if code, _ := getDurable(claimsFor("coowner"), emptySess, "&workspace_path="+root); code != http.StatusNotFound {
		t.Fatalf("revoked co-owner still read unstarted peer chat: code=%d, want 404", code)
	}
}
