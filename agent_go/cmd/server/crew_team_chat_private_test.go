package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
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
	crewMacTeamTabsCache.Store("team\x00owner", crewMacTeamTabsRead{at: time.Now(), tabs: []crewMacTeamTab{{Person: "owner", Tab: macDefaultTab, ConversationID: conversation}}})
	t.Cleanup(func() { crewMacTeamTabsCache.Delete("team\x00owner") })
	crewRelayStreams.append("owner", "team", conversation, crewRelayBatch{Kind: "event", Seq: 1, Body: json.RawMessage(`{"events":[{"content":"owner-chat-text"}]}`)})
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
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project}); err != nil {
		t.Fatal(err)
	}
	const (
		idChosen     = "team-agent-aaaa1111-1111-4111-8111-111111111111"
		idSharedOnly = "team-agent-bbbb2222-2222-4222-8222-222222222222"
		idInviteOnly = "team-agent-cccc3333-3333-4333-8333-333333333333"
	)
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
				ChatKey: "sess-term-1", Place: "mac", InTeam: false, Shared: true,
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
	writeSynced(idChosen, crewOfflineBinding{Provider: "agentworks", Session: "sess-chosen", Attachment: "conv-chosen"}, "chosen-marker")
	writeSynced(idSharedOnly, crewOfflineBinding{Provider: "claude", Session: "sess-term-1", Attachment: "att-1"}, "term-marker")
	writeSynced(idInviteOnly, crewOfflineBinding{Provider: "agentworks", Session: "sess-invite", Attachment: "conv-invite"}, "invite-marker")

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

	// Explicit pair invite without Share (invitedChatHistory) works for chosen, refuses unchosen, and stops once revoked.
	inviteAddr := crewTeamAgentAddress(project, idInviteOnly)
	if res, err := crewTeamReadChat(priyaCtx, "u-priya", inviteAddr, map[string]any{"query": "invite-marker"}); err != nil || res["agent"] != "InvitedOnly" {
		t.Fatalf("explicit invite read failed: res=%#v err=%v", res, err)
	}
	if _, err := crewTeamReadChat(charlieCtx, "u-charlie", inviteAddr, map[string]any{"query": "invite-marker"}); err == nil {
		t.Fatal("unchosen teammate read invite-only chat; expected refusal")
	}
	revoked := team
	ag := revoked.Agents[idInviteOnly]
	ag.People = nil
	ag.Shared = true // revoked pair while still shared
	revoked.Agents[idInviteOnly] = ag
	if err := writeCrewTeamAgentFixture(revoked); err != nil {
		t.Fatal(err)
	}
	if _, err := crewTeamReadChat(priyaCtx, "u-priya", inviteAddr, map[string]any{"query": "invite-marker"}); err == nil {
		t.Fatal("revoked teammate still read chat history after pair removal; expected refusal")
	}
}
