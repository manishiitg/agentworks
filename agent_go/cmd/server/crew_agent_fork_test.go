package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// PLAT-746-971: a fork is not general Team access to somebody's private
// conversation; only the named recipient may download it, while still joined.
func TestCrewAgentForkOnlyNamedCurrentRecipient(t *testing.T) {
	now := time.Now()
	agent := crewTeamRegisteredAgent{ID: "agent", OwnerID: "maker", Tab: "tab", ChatKey: "room:chat:tab"}
	team := crewTeam{RegistryVersion: 1, ProjectID: "room", OwnerID: "maker", On: true,
		People: []crewTeamPerson{{UserID: "recipient"}, {UserID: "other"}}, Agents: map[string]crewTeamRegisteredAgent{agent.ID: agent}}
	offer, err := newCrewAgentFork(team, "maker", "recipient", agent.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := offer.admit(team, "recipient", true, now); err == nil {
		t.Fatal("incomplete uploads must not be downloadable")
	}
	if offer.CopyAgentID == "" || offer.CopyAgentID == agent.ID {
		t.Fatal("a fork must allocate a new identity, never transfer the maker's")
	}
	offer.Ready = true
	if err := offer.admit(team, "recipient", true, now); err != nil {
		t.Fatal(err)
	}
	for _, person := range []string{"maker", "other", ""} {
		if err := offer.admit(team, person, true, now); err == nil {
			t.Fatalf("private bundle admitted %q", person)
		}
	}
	if _, err := newCrewAgentFork(team, "other", "recipient", agent.ID, now); err == nil {
		t.Fatal("foreign chat fork admitted")
	}
	if err := offer.admit(team, "recipient", true, offer.Expires); err == nil {
		t.Fatal("expired offer admitted")
	}
	team.People[0].Invited = true
	if err := offer.admit(team, "recipient", true, now); err == nil {
		t.Fatal("removed recipient admitted")
	}
	team.People[0].Invited = false
	changed := agent
	changed.OwnerID = "other"
	team.Agents[agent.ID] = changed
	if err := offer.admit(team, "recipient", true, now); err == nil {
		t.Fatal("stale owner admitted")
	}
}

// A completed upload is private to its intended recipient, and cancel/expiry
// remove the entire fork namespace including native chunks and history.
func TestCrewAgentForkPrivateStageAndCleanup(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	now := time.Now()
	agent := crewTeamRegisteredAgent{ID: "agent", OwnerID: "maker", Tab: "tab", ChatKey: "room:chat:tab"}
	team := crewTeam{RegistryVersion: 1, ProjectID: "room", OwnerID: "maker", On: true, People: []crewTeamPerson{{UserID: "recipient"}, {UserID: "other"}}, Agents: map[string]crewTeamRegisteredAgent{agent.ID: agent}}
	offer, err := newCrewAgentFork(team, "maker", "recipient", agent.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = saveCrewAgentFork(offer); err != nil {
		t.Fatal(err)
	}
	payload := crewAgentForkPayload{Conversation: &crewHandoffConversation{ConversationID: "conversation-selected"}}
	if err = stageCrewAgentFork(team, offer, "other", payload, now); err == nil {
		t.Fatal("foreign upload accepted")
	}
	if err = stageCrewAgentFork(team, offer, "maker", payload, now); err != nil {
		t.Fatal(err)
	}
	offer, err = readCrewAgentFork(team.ProjectID, offer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !offer.Ready {
		t.Fatal("validated history was not made ready")
	}
	if _, err = downloadCrewAgentFork(team, offer, "other", now); err == nil {
		t.Fatal("third-party download accepted")
	}
	got, err := downloadCrewAgentFork(team, offer, "recipient", now)
	if err != nil || got.Conversation.ConversationID != payload.Conversation.ConversationID {
		t.Fatalf("recipient history: %v", err)
	}
	store, err := crewAgentForkChunkStore(offer)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(store, "private-bytes"), []byte("selected-session"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = cancelCrewAgentFork(team, offer, "other", now); err == nil {
		t.Fatal("third-party cancel accepted")
	}
	if err = cancelCrewAgentFork(team, offer, "recipient", now); err != nil {
		t.Fatal(err)
	}
	dir, _ := crewAgentForkDirectory(team.ProjectID, offer.ID)
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("declined fork retained private data")
	}
	if err = saveCrewAgentFork(offer); err != nil {
		t.Fatal(err)
	}
	if err = expireCrewAgentForks(context.Background(), team.ProjectID, offer.Expires); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("expired fork retained private data")
	}
	if err = saveCrewAgentFork(offer); err != nil {
		t.Fatal(err)
	}
	if err = completeCrewAgentFork(team, offer, "recipient", now); err == nil {
		t.Fatal("accept removed the payload before an imported copy existed")
	}
	if _, err = prepareCrewAgentForkCopy(team, offer, "other", "server", now); err == nil {
		t.Fatal("third party prepared a private copy")
	}
	copy, err := prepareCrewAgentForkCopy(team, offer, "recipient", "server", now)
	if err != nil {
		t.Fatal(err)
	}
	savedTeam, err := readCrewTeam(team.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if saved := savedTeam.Agents[copy.ID]; saved.InTeam || saved.Place != "server" || saved.OwnerID != "recipient" || saved.ChatKey != crewAgentForkChatKey(offer) {
		t.Fatal("copy was not saved as recipient-owned Only me before discovery")
	}
	team.Agents[copy.ID] = copy
	if err = completeCrewAgentFork(team, offer, "maker", now); err == nil {
		t.Fatal("maker accepted the recipient's fork")
	}
	copy.InTeam = true
	team.Agents[copy.ID] = copy
	if err = completeCrewAgentFork(team, offer, "recipient", now); err == nil {
		t.Fatal("fork accepted without the required Only-me boundary")
	}
	copy.InTeam = false
	team.Agents[copy.ID] = copy
	if err = completeCrewAgentFork(team, offer, "recipient", now); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("accepted fork retained staged private data")
	}
	if source := team.Agents[agent.ID]; source.OwnerID != agent.OwnerID || source.ChatKey != agent.ChatKey || source.InTeam != agent.InTeam {
		t.Fatal("accept changed the maker's agent")
	}
}

// PLAT-746-971: the real download/list routes must never turn Team membership
// into authority to another person's full private conversation.
func TestCrewAgentForkHTTPNamedRecipientBoundary(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "recipient"}, {UserID: "other"}}, Agents: crewTeamAgentFixtures("team", map[string]map[string]bool{"owner": {"private": false}})}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	var source crewTeamRegisteredAgent
	for _, agent := range team.Agents {
		source = agent
	}
	now := time.Now()
	offer, err := newCrewAgentFork(team, "owner", "recipient", source.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = saveCrewAgentFork(offer); err != nil {
		t.Fatal(err)
	}
	payload := crewAgentForkPayload{Conversation: &crewHandoffConversation{ConversationID: "conversation-private-copy"}}
	if err = stageCrewAgentFork(team, offer, "owner", payload, now); err != nil {
		t.Fatal(err)
	}
	request := func(person, method, op string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/crew-teams/team/agent-forks", nil)
		req = req.WithContext(context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: person, Username: person}))
		vars := map[string]string{"project": "team"}
		if op != "" {
			vars["fork"], vars["op"] = offer.ID, op
		}
		w := httptest.NewRecorder()
		f.api.handleCrewAgentFork(w, mux.SetURLVars(req, vars))
		return w
	}
	if w := request("recipient", http.MethodPost, "download"); w.Code != 200 {
		t.Fatalf("named recipient: %d %s", w.Code, w.Body.String())
	}
	for _, person := range []string{"owner", "other"} {
		if w := request(person, http.MethodPost, "download"); w.Code != 403 {
			t.Fatalf("%s downloaded a private copy: %d", person, w.Code)
		}
	}
	if w := request("other", http.MethodGet, ""); w.Code != 200 || strings.Contains(w.Body.String(), offer.ID) {
		t.Fatalf("third-party list exposed private offer: %d", w.Code)
	}
	team.People[0].Invited = true
	if err = writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if w := request("recipient", http.MethodPost, "download"); w.Code != 403 {
		t.Fatalf("removed member downloaded: %d", w.Code)
	}
}

// #2975: a visible Team row is not export authority. Only a currently Live,
// audience-admitted source may be copied, including when its Mac is offline.
func TestCrewAgentSelfForkSourceAndHiddenBoundary(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "other")
	team := crewTeam{ProjectID: "team", OwnerID: "owner", On: true, People: []crewTeamPerson{{UserID: "other", Where: "mac", MacPair: "recipient-pair"}}, Agents: crewTeamAgentFixtures("team", map[string]map[string]bool{"owner": {"source": true}})}
	var source crewTeamRegisteredAgent
	for _, a := range team.Agents {
		source = a
	}
	source.Place = "mac"
	source.Name = "Source agent"
	team.Agents[source.ID] = source
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	saved, err := readCrewTeam(team.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	teamDir, err := crewTeamDir(team.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	b := crewOfflineBinding{Provider: "agentworks", Session: "product-source", Attachment: "conversation-source"}
	dir, err := crewOfflineWritableDirectory(team.ProjectID, source.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The source has its own private uploaded history, not a responder transcript.
	raw, _ := json.Marshal(llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "source-only marker"))
	raw = append(raw, '\n')
	h, err := readCrewOfflineHistory(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	delta, err := chunkReader(bytes.NewReader(raw), int64(len(raw)), false, func(id string, data []byte) error { return putChunk(filepath.Join(dir, "chunks"), id, data) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err = commitCrewOfflineDelta(team.ProjectID, source.ID, dir, h, crewOfflineDelta{crewOfflineBinding: b, Offset: 0, PreviousTailHash: h.TailHash, Delta: delta, SourceSize: int64(len(raw))}); err != nil {
		t.Fatal(err)
	}
	req := mux.SetURLVars(sharedSecretsRequest(http.MethodPost, "/api/crew-teams/team/agent-forks?pair=recipient-pair", "other", map[string]any{"operation": "self", "agent_id": source.ID}), map[string]string{"project": "team"})
	response := httptest.NewRecorder()
	f.api.handleCrewAgentFork(response, req)
	if response.Code != 200 {
		t.Fatalf("self fork HTTP: %d %s", response.Code, response.Body.String())
	}
	var offer crewAgentFork
	if err = json.Unmarshal(response.Body.Bytes(), &offer); err != nil {
		t.Fatal(err)
	}
	if offer.SourceBinding != nil {
		t.Fatal("receipt exposed private source binding")
	}
	offerBytes, _ := json.Marshal(offer)
	if bytes.Contains(offerBytes, []byte("private-audience-marker")) {
		t.Fatal("copy leaked maker audience")
	}
	offer, err = readCrewAgentFork(team.ProjectID, offer.ID)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := downloadCrewAgentFork(team, offer, "other", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	exported, _ := json.Marshal(payload)
	if !offer.SelfFork || !offer.Ready || offer.SnapshotAt.IsZero() || !bytes.Contains(exported, []byte("source-only marker")) {
		t.Fatalf("wrong source copy: %s", exported)
	}
	// #4890: /download streams conversation.json with gzip when the client accepts it.
	dlReq := mux.SetURLVars(sharedSecretsRequest(http.MethodPost, "/api/crew-teams/team/agent-forks/"+offer.ID+"/download?pair=recipient-pair", "other", nil), map[string]string{"project": "team", "fork": offer.ID, "op": "download"})
	dlReq.Header.Set("Accept-Encoding", "gzip")
	dlResp := httptest.NewRecorder()
	f.api.handleCrewAgentFork(dlResp, dlReq)
	if dlResp.Code != 200 || dlResp.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzipped fork download failed: %d encoding=%q", dlResp.Code, dlResp.Header().Get("Content-Encoding"))
	}
	gzr, err := gzip.NewReader(bytes.NewReader(dlResp.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	rawDownloaded, err := io.ReadAll(gzr)
	_ = gzr.Close()
	if err != nil || !bytes.Contains(rawDownloaded, []byte("source-only marker")) {
		t.Fatalf("gzipped fork download did not decode to staged payload: %v", err)
	}
	// #3194: the teammate's agent reads this same synced Live chat whether the maker's agent is online or not (owner,
	// 23 Nov), and the maker is told who read it; a Hidden chat is refused.
	if err := crewroot.WriteSync(team.ProjectID, crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "maker-pair", PeerProjectID: "maker-mac"}); err != nil {
		t.Fatal(err)
	}
	otherCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "other"})
	address := crewTeamAgentAddress(team.ProjectID, source.ID)
	read, err := crewTeamReadChat(otherCtx, "other", address, map[string]any{"query": "source-only"})
	if found, _ := read["result"].(crewTeamChatSearchResult); err != nil || len(found.Matches) != 1 {
		t.Fatalf("a Live chat was not readable: %v %v", read, err)
	}
	// The maker is told about the fork above too, like a read (owner, 1 Dec).
	if notes, err := readCrewOfflineReturns(dir, b); err != nil || len(notes.Pending) != 2 || notes.Pending[0].Question != "forked its chat" || notes.Pending[1].Asker != "other" {
		t.Fatal("the maker is not told who forked and read the chat", err)
	}
	// #4839: numbering a large active chat took longer than a read may wait, and every new sync started it again. A read
	// after a newer sync answers at once from the last copy, saying the newest messages may be missing, and a later
	// read finds the newer messages.
	more, _ := json.Marshal(llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "newer marker"))
	more = append(more, '\n')
	if h, err = readCrewOfflineHistory(dir, b); err != nil {
		t.Fatal(err)
	}
	if delta, err = chunkReader(bytes.NewReader(more), int64(len(more)), false, func(id string, data []byte) error { return putChunk(filepath.Join(dir, "chunks"), id, data) }); err != nil {
		t.Fatal(err)
	}
	if _, err = commitCrewOfflineDelta(team.ProjectID, source.ID, dir, h, crewOfflineDelta{crewOfflineBinding: b, BaseRevision: h.Revision, Offset: int64(len(raw)), PreviousTailHash: h.TailHash, Delta: delta, SourceSize: int64(len(raw) + len(more))}); err != nil {
		t.Fatal(err)
	}
	if read, err = crewTeamReadChat(otherCtx, "other", address, map[string]any{"query": "newer marker"}); err != nil || read["notice"] == nil {
		t.Fatalf("a read after a newer sync did not answer from the last copy: %v %v", read, err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		read, err = crewTeamReadChat(otherCtx, "other", address, map[string]any{"query": "newer marker"})
		if found, _ := read["result"].(crewTeamChatSearchResult); err == nil && len(found.Matches) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the newer messages never became readable: %v %v", read, err)
		}
	}
	// #7707: purpose is not an admission check.
	noPurpose := saved
	noPurpose.Agents = maps.Clone(saved.Agents)
	noPurposeAgent := noPurpose.Agents[source.ID]
	noPurposeAgent.Purpose = ""
	noPurpose.Agents[source.ID] = noPurposeAgent
	if err := writeCrewTeamAgentFixture(noPurpose); err != nil {
		t.Fatal(err)
	}
	askTarget, err := crewTeamBridgeTarget(otherCtx, "other", address)
	if err != nil {
		t.Fatalf("a purpose-less Team agent must still be reachable to read: %v", err)
	}
	if _, err := crewTeamAskTarget(otherCtx, "other", askTarget, "wait"); err != nil {
		t.Fatalf("ask without purpose: %v", err)
	}
	if _, _, _, err := admitTeammateBtw(otherCtx, "other", address); err != nil {
		t.Fatalf("btw without purpose: %v", err)
	}
	// A Private chat (#7509: the one other choice) is neither listed nor readable for a teammate.
	hidden := saved
	hidden.Agents = maps.Clone(saved.Agents)
	hiddenAgent := hidden.Agents[source.ID]
	hiddenAgent.InTeam = false
	hidden.Agents[source.ID] = hiddenAgent
	if err = fsutil.WriteJSONAtomic(filepath.Join(teamDir, "team.json"), hidden, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := crewTeamReadChat(otherCtx, "other", address, map[string]any{"query": "source-only"}); err == nil {
		t.Fatal("a Private chat was read")
	}
	for _, row := range crewTeamReachableAgents(otherCtx, "other") {
		if row.ID == source.ID {
			t.Fatal("a Private chat was listed for a teammate")
		}
	}
	if err = fsutil.WriteJSONAtomic(filepath.Join(teamDir, "team.json"), saved, 0600); err != nil {
		t.Fatal(err)
	}
	if state, err := crewroot.StateRoot(); err != nil || os.Remove(filepath.Join(state, "crew-sync", team.ProjectID+".json")) != nil {
		t.Fatal("could not put the maker back online", err)
	}
	// #4884: Mac fork transfers must not hit desktopHTTPClient's 20 s timeout mid-body while keeping no-redirect.
	client := crewTeamHTTPClient(context.WithValue(t.Context(), crewTeamTimeoutKey{}, crewForkTransferTimeout))
	if client.Timeout != 0 || client.CheckRedirect == nil || client.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Fatalf("fork transfer HTTP client lost no-timeout or no-redirect rule: timeout=%v", client.Timeout)
	}
	// The recipient never becomes the source owner, and the original is unchanged.
	if offer.Sender != "owner" || offer.Recipient != "other" || offer.CopyAgentID == source.ID || team.Agents[source.ID].OwnerID != "owner" {
		t.Fatal("self fork transferred source ownership")
	}
	for _, change := range []string{"only_me", "removed"} {
		t.Run(change, func(t *testing.T) {
			current := team
			current.Agents = map[string]crewTeamRegisteredAgent{source.ID: source}
			a := source
			switch change {
			case "only_me":
				a.InTeam = false
			case "removed":
				stopCrewUsersForTest(t, externalCommandCrewRoot)
				t.Cleanup(func() { shareCrewUsersForTest(t, externalCommandCrewRoot, "other") })
				current.People = nil
			}
			current.Agents[source.ID] = a
			if _, err := f.api.selfForkCrewAgent(current, "other", source.ID, time.Now()); err == nil {
				t.Fatal("source export admitted after sharing changed")
			}
			if _, err := downloadCrewAgentFork(current, offer, "other", time.Now()); err == nil {
				t.Fatal("existing pending copy bypassed new source rule")
			}
			if err := completeCrewAgentFork(current, offer, "other", time.Now()); err == nil {
				t.Fatal("completion bypassed new source rule")
			}
		})
	}
	if _, err := downloadCrewAgentFork(team, offer, "owner", time.Now()); err == nil {
		t.Fatal("maker read a recipient-only export")
	}
	// #3218: the maker's Send copies the same synced chat, only to someone the agent is shared with.
	sent, err := f.api.sendCrewAgentFromSyncedCopy(team, "owner", "other", source.ID, false, "", time.Now())
	if err != nil || sent.SelfFork || !sent.Ready || sent.Recipient != "other" {
		t.Fatalf("maker send from synced copy: %+v %v", sent, err)
	}
	unshared := team
	unshared.Agents = map[string]crewTeamRegisteredAgent{source.ID: source}
	only := source
	only.InTeam = false
	unshared.Agents[source.ID] = only
	if _, err := f.api.sendCrewAgentFromSyncedCopy(unshared, "owner", "other", source.ID, false, "", time.Now()); err == nil || !strings.Contains(err.Error(), "Share this agent") {
		t.Fatalf("unshared agent was sent: %v", err)
	}
	if _, err := f.api.sendCrewAgentFromSyncedCopy(team, "other", "owner", source.ID, false, "", time.Now()); err == nil {
		t.Fatal("a teammate sent someone else's agent")
	}
	// Terminal source: the export retains the native bundle, not the virtual
	// responder's runtime or its threads. The same Hidden revocation applies.
	native := source
	native.ID = crewTeamAgentIDPrefix + "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	native.Kind = "terminal"
	native.Tab = "native"
	native.ChatKey = "11111111-2222-4333-8444-555555555555"
	native.Terminal = &crewTeamTerminal{Provider: "claude", AttachmentID: "source-attachment"}
	team.Agents[native.ID] = native
	// Preserve the already provisioned home while installing the second source.
	if err = fsutil.WriteJSONAtomic(filepath.Join(teamDir, "team.json"), team, 0600); err != nil {
		t.Fatal(err)
	}
	nb := crewOfflineBinding{Provider: "claude", Session: native.ChatKey, Attachment: native.Terminal.AttachmentID}
	nd, err := crewOfflineWritableDirectory(team.ProjectID, native.ID)
	if err != nil {
		t.Fatal(err)
	}
	nh, err := readCrewOfflineHistory(nd, nb)
	if err != nil {
		t.Fatal(err)
	}
	// #3140: a native source travels whole, tool calls and results included, so a copy on another program has the full chat.
	nr := []byte(`{"type":"user","sessionId":"11111111-2222-4333-8444-555555555555","timestamp":"2026-11-17T05:00:00Z","message":{"content":"native source marker"}}` + "\n" +
		`{"type":"assistant","sessionId":"11111111-2222-4333-8444-555555555555","timestamp":"2026-11-17T05:00:01Z","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"npm test"}}]}}` + "\n" +
		`{"type":"user","sessionId":"11111111-2222-4333-8444-555555555555","timestamp":"2026-11-17T05:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"FAIL login"}]}}` + "\n")
	batch, err := chunkReader(bytes.NewReader(nr), int64(len(nr)), false, func(id string, data []byte) error { return putChunk(filepath.Join(nd, "chunks"), id, data) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err = commitCrewOfflineDelta(team.ProjectID, native.ID, nd, nh, crewOfflineDelta{crewOfflineBinding: nb, PreviousTailHash: nh.TailHash, Delta: batch, SourceSize: int64(len(nr))}); err != nil {
		t.Fatal(err)
	}
	no, err := f.api.selfForkCrewAgent(team, "other", native.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	np, err := downloadCrewAgentFork(team, no, "other", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if np.Conversation.Native == nil || len(np.NativeFiles) == 0 || len(np.Conversation.History) != 3 || np.Conversation.History[2].Role != llmtypes.ChatMessageTypeTool {
		t.Fatalf("native source context missing: %+v", np)
	}

	posts, err := readCrewTeamActivityPosts(team.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, post := range posts.Forks {
		if post.Event == "forked" && post.OwnerID == "other" {
			found = true
		}
	}
	if !found {
		t.Fatal("maker got no Team Activity audit of the fork")
	}
	// #3577: a synced chat is kept while its agent is on the Team with a Live chat and deleted once that ends.
	if err = fsutil.WriteJSONAtomic(filepath.Join(teamDir, "team.json"), saved, 0600); err != nil {
		t.Fatal(err)
	}
	pruneCrewSyncedChats(team.ProjectID)
	if _, err := os.Stat(filepath.Join(dir, "history.json")); err != nil {
		t.Fatal("a current agent's synced chat was pruned", err)
	}
	// Reviewer, #3577: an unreadable people directory makes every account look inactive; that pass must delete nothing.
	working := userDirectoryStore
	userDirectoryStore = unreadableUserDirectory{working}
	pruneCrewSyncedChats(team.ProjectID)
	userDirectoryStore = working
	if _, err := os.Stat(filepath.Join(dir, "history.json")); err != nil {
		t.Fatal("an unreadable people directory pruned a kept synced chat", err)
	}
	// Owner, 28 Nov: hiding the chat deletes its server copy, like taking the agent off the Team.
	if err = fsutil.WriteJSONAtomic(filepath.Join(teamDir, "team.json"), hidden, 0600); err != nil {
		t.Fatal(err)
	}
	pruneCrewSyncedChats(team.ProjectID)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("a Hidden chat's synced copy was kept", err)
	}
}

// #3218 (owner, 19 Nov: "above that size limit .. we still need to transfer what we can"): a chat over the copy limit
// keeps its newest whole messages, starting at a person's message, never a cut-off reply.
func TestCrewForkJournalTailKeepsNewestFromPersonMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	var raw []byte
	var sizes []int64
	for _, m := range []llmtypes.MessageContent{
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "old question"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "old answer"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "new question"),
		llmtypes.TextPart(llmtypes.ChatMessageTypeAI, "new answer"),
	} {
		line, _ := json.Marshal(m)
		raw = append(append(raw, line...), '\n')
		sizes = append(sizes, int64(len(line))+1)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	// Room for the last three lines: the copy must skip "old answer" and open on "new question".
	limit := sizes[1] + sizes[2] + sizes[3]
	got, trimmed, err := readCrewForkJournalTail(file, limit)
	if err != nil || !trimmed || len(got) != 2 || got[0].Role != llmtypes.ChatMessageTypeHuman {
		t.Fatalf("tail: trimmed=%v err=%v %+v", trimmed, err, got)
	}
	if _, err = file.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	if all, trimmed, err := readCrewForkJournalTail(file, int64(len(raw))); err != nil || trimmed || len(all) != 4 {
		t.Fatalf("whole chat under the limit: trimmed=%v err=%v n=%d", trimmed, err, len(all))
	}
}

// #3329: a refusal the person can act on is shown as written (a Mac recipient must accept on the Mac); any other
// error, which can carry a private path, is logged as a class only and never shown.
func TestCrewAgentForkShowsOnlyItsOwnRefusals(t *testing.T) {
	if got := crewAgentForkFailureReason(crewAgentForkRefuse("accept this copy on your computer")); got != "accept this copy on your computer" {
		t.Fatalf("refusal not kept: %q", got)
	}
	if got := crewAgentForkFailureReason(errors.New("open /Users/example/private/chat.json: no such file")); strings.Contains(got, "/Users/") {
		t.Fatalf("raw error with a path was kept: %q", got)
	}
	offer := crewAgentFork{Project: "team", Sender: "owner", Recipient: "recipient", Expires: time.Now().Add(-time.Hour)}
	var refusal crewAgentForkRefusal
	if err := offer.admit(crewTeam{ProjectID: "team", On: true}, "recipient", true, time.Now()); !errors.As(err, &refusal) {
		t.Fatalf("expired fork was not a plain refusal: %v", err)
	}
}

// #5904: a Mac tab refresh running mid-download must not prune the pending fork's reserved
// CopyAgentID before /complete runs, while still pruning genuinely deleted Mac agents.
func TestPruneDeletedCrewMacAgentsKeepsPendingForkCopy(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"owner","can_create":true,"products":["work"]},{"id":"recipient","username":"recipient","can_create":true,"products":["work"]}]}`)
	sourceID := crewTeamAgentIDPrefix + "11111111-1111-1111-1111-111111111111"
	staleID := crewTeamAgentIDPrefix + "22222222-2222-2222-2222-222222222222"
	copyID := crewTeamAgentIDPrefix + "33333333-3333-3333-3333-333333333333"
	now := time.Now().UTC()
	team := crewTeam{
		ProjectID: "team-fork-prune",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "recipient", MacPair: "recipient-pair"}},
		Agents: map[string]crewTeamRegisteredAgent{
			sourceID: {ID: sourceID, OwnerID: "owner", Tab: "work", ChatKey: "team-fork-prune:chat:work", Name: "Workflows", Place: "mac", InTeam: true},
			staleID:  {ID: staleID, OwnerID: "recipient", Tab: "gone-tab", ChatKey: "team-fork-prune:chat:gone-tab", Name: "Gone", Place: "mac", InTeam: true},
		},
	}
	if err := writeCrewTeam(team); err != nil {
		t.Fatal(err)
	}
	team, err := readCrewTeam(team.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	offer := crewAgentFork{
		ID:          "44444444-4444-4444-4444-444444444444",
		Project:     team.ProjectID,
		Sender:      "owner",
		Recipient:   "recipient",
		CopyAgentID: copyID,
		Agent:       team.Agents[sourceID],
		Created:     now,
		Expires:     now.Add(time.Hour),
		Ready:       true,
	}
	if err := saveCrewAgentFork(offer); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareCrewAgentForkCopy(team, offer, "recipient", "mac", now); err != nil {
		t.Fatalf("prepareCrewAgentForkCopy: %v", err)
	}
	// Simulate a Mac tab refresh mid-download where neither gone-tab nor fork-fork-5904 is on the Mac yet.
	pruneDeletedCrewMacAgents(team.ProjectID, "recipient", map[string]bool{})
	after, err := readCrewTeam(team.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := after.Agents[staleID]; ok {
		t.Fatalf("deleted Mac agent %s was not pruned", staleID)
	}
	if _, ok := after.Agents[copyID]; !ok {
		t.Fatalf("pending fork copy %s was pruned mid-download", copyID)
	}
	if err := completeCrewAgentFork(after, offer, "recipient", now); err != nil {
		t.Fatalf("completeCrewAgentFork failed after prune: %v", err)
	}
	// Once the fork offer is completed (removed), a missing tab can be pruned normally.
	pruneDeletedCrewMacAgents(team.ProjectID, "recipient", map[string]bool{})
	final, err := readCrewTeam(team.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := final.Agents[copyID]; ok {
		t.Fatalf("completed fork copy %s stayed after tab disappeared", copyID)
	}
}

// #5914: the maker can upload a one-off copy of a Private / Only me Mac chat without changing its
// Share setting; non-senders cannot upload chunks or commit someone else's fork.
func TestCrewAgentForkDirectUploadAllowsPrivateAgentAndRejectsNonSender(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	sourceID := crewTeamAgentIDPrefix + "55555555-5555-5555-5555-555555555555"
	team := crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "other", Where: "mac", MacPair: "recipient-pair"}},
		Agents: map[string]crewTeamRegisteredAgent{
			sourceID: {
				ID: sourceID, OwnerID: "owner", Tab: "private-tab", ChatKey: "team:chat:private-tab",
				Name: "Private Work", Place: "mac", InTeam: false,
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync("team", crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "owner-pair", PeerProjectID: "owner-mac"}); err != nil {
		t.Fatal(err)
	}
	// Create unready upload offer for the Private / Only me agent.
	createReq := mux.SetURLVars(sharedSecretsRequest(http.MethodPost, "/api/crew-teams/team/agent-forks?pair=owner-pair", "owner", map[string]any{
		"operation": "upload", "agent_id": sourceID, "recipient_id": "other",
	}), map[string]string{"project": "team"})
	createResp := httptest.NewRecorder()
	f.api.handleCrewAgentFork(createResp, createReq)
	if createResp.Code != 200 {
		t.Fatalf("create upload offer: %d %s", createResp.Code, createResp.Body.String())
	}
	var offer crewAgentFork
	if err := json.Unmarshal(createResp.Body.Bytes(), &offer); err != nil || offer.ID == "" || offer.Ready {
		t.Fatalf("unexpected upload offer: %+v err=%v", offer, err)
	}
	// Non-sender must be refused chunk upload and commit.
	badChunkReq := mux.SetURLVars(sharedSecretsRequest(http.MethodPut, "/api/crew-teams/team/agent-forks/"+offer.ID+"/chunks?pair=recipient-pair", "other", nil), map[string]string{"project": "team", "fork": offer.ID, "op": "chunks"})
	badChunkResp := httptest.NewRecorder()
	f.api.handleCrewAgentFork(badChunkResp, badChunkReq)
	if badChunkResp.Code != 403 {
		t.Fatalf("non-sender chunk upload should be 403, got %d", badChunkResp.Code)
	}
	badCommitReq := mux.SetURLVars(sharedSecretsRequest(http.MethodPost, "/api/crew-teams/team/agent-forks/"+offer.ID+"/commit?pair=recipient-pair", "other", crewAgentForkPayload{}), map[string]string{"project": "team", "fork": offer.ID, "op": "commit"})
	badCommitResp := httptest.NewRecorder()
	f.api.handleCrewAgentFork(badCommitResp, badCommitReq)
	if badCommitResp.Code != 403 {
		t.Fatalf("non-sender commit should be 403, got %d", badCommitResp.Code)
	}
	// Maker commits portable conversation payload; offer becomes Ready without changing InTeam.
	payload := crewAgentForkPayload{
		Conversation: &crewHandoffConversation{
			ConversationID: "conversation-private-copy",
			History:        []llmtypes.MessageContent{llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "private-copy-secret-free-text")},
		},
	}
	commitReq := mux.SetURLVars(sharedSecretsRequest(http.MethodPost, "/api/crew-teams/team/agent-forks/"+offer.ID+"/commit?pair=owner-pair", "owner", payload), map[string]string{"project": "team", "fork": offer.ID, "op": "commit"})
	commitResp := httptest.NewRecorder()
	f.api.handleCrewAgentFork(commitResp, commitReq)
	if commitResp.Code != 200 {
		t.Fatalf("commit upload offer: %d %s", commitResp.Code, commitResp.Body.String())
	}
	var ready crewAgentFork
	if err := json.Unmarshal(commitResp.Body.Bytes(), &ready); err != nil || !ready.Ready {
		t.Fatalf("committed offer not ready: %+v err=%v", ready, err)
	}
	after, err := readCrewTeam("team")
	if err != nil || after.Agents[sourceID].InTeam {
		t.Fatalf("private agent sharing changed after sending copy: err=%v in_team=%v", err, after.Agents[sourceID].InTeam)
	}
	// Recipient can download the committed copy.
	dlReq := mux.SetURLVars(sharedSecretsRequest(http.MethodPost, "/api/crew-teams/team/agent-forks/"+offer.ID+"/download?pair=recipient-pair", "other", nil), map[string]string{"project": "team", "fork": offer.ID, "op": "download"})
	dlResp := httptest.NewRecorder()
	f.api.handleCrewAgentFork(dlResp, dlReq)
	if dlResp.Code != 200 || !bytes.Contains(dlResp.Body.Bytes(), []byte("private-copy-secret-free-text")) {
		t.Fatalf("recipient download failed: %d %s", dlResp.Code, dlResp.Body.String())
	}
}

// #5991: a non-owner Mac member's agent registry sync rewrites the reserved fork copy's ChatKey
// to the member-prefixed mac-<user>-fork-<id> key while a large fork is importing; complete must accept it.
func TestCompleteCrewAgentForkAcceptsMemberMacPrefixedChatKey(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	newExternalCrewCommandFixture(t)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "member")
	now := time.Now().UTC()
	sourceID := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111111"
	copyID := crewTeamAgentIDPrefix + "22222222-2222-4222-8222-222222222222"
	offer := crewAgentFork{
		ID:          "33333333-3333-4333-8333-333333333333",
		Project:     "team",
		Sender:      "owner",
		Recipient:   "member",
		CopyAgentID: copyID,
		Agent:       crewTeamRegisteredAgent{ID: sourceID, OwnerID: "owner", Tab: "main", ChatKey: "team:chat:main", Name: "Helper", Place: "mac", InTeam: true},
		Created:     now,
		Expires:     now.Add(time.Hour),
		Ready:       true,
	}
	if err := saveCrewAgentFork(offer); err != nil {
		t.Fatal(err)
	}
	memberTab := "fork-" + offer.ID
	memberMacKey := crewMacTabRow("team", crewMacTeamTab{Person: "member", Tab: memberTab}).ConversationKey
	team := crewTeam{
		ProjectID: "team",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "member", Where: "mac", MacPair: "member-pair"}},
		Agents: map[string]crewTeamRegisteredAgent{
			sourceID: offer.Agent,
			copyID:   {ID: copyID, OwnerID: "member", Tab: memberTab, ChatKey: memberMacKey, Name: "Helper (fork)", Place: "mac", InTeam: false},
		},
	}
	if _, err := prepareCrewAgentForkCopy(team, offer, "member", "mac", now); err != nil {
		t.Fatalf("prepare rejected member-prefixed copy key: %v", err)
	}
	if err := completeCrewAgentFork(team, offer, "member", now); err != nil {
		t.Fatalf("complete rejected member-prefixed copy key: %v", err)
	}
}

// #6009: retrying Fork to my Mac supersedes stale pending self-forks for the same (recipient, source agent)
// without removing maker-sent copies or self-forks of other agents/recipients.
func TestSupersedePendingSelfForksRemovesOnlyMatchingStaleSelfForks(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	newExternalCrewCommandFixture(t)
	now := time.Now().UTC()
	sourceA := crewTeamAgentIDPrefix + "11111111-1111-4111-8111-111111111111"
	sourceB := crewTeamAgentIDPrefix + "22222222-2222-4222-8222-222222222222"
	makeOffer := func(id, recipient, source string, self bool) crewAgentFork {
		return crewAgentFork{
			ID:          id,
			Project:     "team",
			Sender:      "owner",
			Recipient:   recipient,
			CopyAgentID: crewTeamAgentIDPrefix + id,
			Agent:       crewTeamRegisteredAgent{ID: source, OwnerID: "owner", Tab: "main", ChatKey: "team:chat:main", Name: "Helper", Place: "mac", InTeam: true},
			SelfFork:    self,
			Created:     now,
			Expires:     now.Add(time.Hour),
			Ready:       true,
		}
	}
	staleSelf := makeOffer("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "member", sourceA, true)
	freshSelf := makeOffer("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "member", sourceA, true)
	makerSent := makeOffer("cccccccc-cccc-4ccc-8ccc-cccccccccccc", "member", sourceA, false)
	otherAgent := makeOffer("dddddddd-dddd-4ddd-8ddd-dddddddddddd", "member", sourceB, true)
	otherPerson := makeOffer("eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", "teammate2", sourceA, true)
	for _, o := range []crewAgentFork{staleSelf, freshSelf, makerSent, otherAgent, otherPerson} {
		if err := saveCrewAgentFork(o); err != nil {
			t.Fatal(err)
		}
	}
	if n := supersedePendingSelfForks("team", "member", sourceA, freshSelf.ID); n != 1 {
		t.Fatalf("superseded=%d want 1", n)
	}
	if _, err := readCrewAgentFork("team", staleSelf.ID); err == nil {
		t.Fatalf("stale self-fork %s should have been removed", staleSelf.ID)
	}
	for _, keep := range []crewAgentFork{freshSelf, makerSent, otherAgent, otherPerson} {
		if _, err := readCrewAgentFork("team", keep.ID); err != nil {
			t.Fatalf("fork %s should have been kept: %v", keep.ID, err)
		}
	}
}

type unreadableUserDirectory struct{ userDirectoryBackend }

func (unreadableUserDirectory) Version(context.Context) (string, error) {
	return "", errors.New("people directory unavailable")
}

// #7016: calling messages action=history on the caller's own unshared chat-* address
// returns a clear hint pointing to chat_history_read instead of "not shared with you now",
// while another person's unshared chat-* still returns the standard refusal.
func TestCrewTeamReadChatOwnChatHint(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","username":"Owner"},{"id":"other","username":"Other"}]}`)
	ctx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})

	if _, err := crewTeamReadChat(ctx, "owner", "agent:Owner/chat-12345678", nil); err == nil || !strings.Contains(err.Error(), "chat_history_read") {
		t.Fatalf("own unshared chat should hint chat_history_read, got: %v", err)
	}
	if _, err := crewTeamReadChat(ctx, "owner", "agent:Other/chat-12345678", nil); err == nil || !strings.Contains(err.Error(), "not shared with you now") {
		t.Fatalf("other person's unshared chat should keep standard refusal, got: %v", err)
	}
}

// #7525: forking a chat to a teammate with pair_with_sender=true records the parent link on the new
// recipient-owned chat, opens a Pair session for the sender on completion (never for uninvolved
// teammates), keeps the sender's Pair revocable by the recipient, and exposes pending forks only to sender/recipient.
func TestCrewAgentForkToTeammateAutoPairsAndLinksParent(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[{"id":"owner","role":"member","products":["work"]},{"id":"recipient","role":"member","products":["work"]},{"id":"other","role":"member","products":["work"]}]}`)
	shareCrewUsersForTest(t, externalCommandCrewRoot, "recipient", "other")
	team := crewTeam{
		RegistryVersion: 1,
		ProjectID:       "team",
		OwnerID:         "owner",
		On:              true,
		People:          []crewTeamPerson{{UserID: "recipient"}, {UserID: "other"}},
		Agents:          crewTeamAgentFixtures("team", map[string]map[string]bool{"owner": {"parent": true}}),
	}
	var source crewTeamRegisteredAgent
	for _, a := range team.Agents {
		a.Name = "Auth refactor"
		team.Agents[a.ID] = a
		source = a
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	team, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	offer, err := newCrewAgentFork(team, "owner", "recipient", source.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	offer.PairWithSender = true
	offer.Note = trimCrewForkNote("Start from the token check above.")
	if err := saveCrewAgentFork(offer); err != nil {
		t.Fatal(err)
	}
	payload := crewAgentForkPayload{Conversation: &crewHandoffConversation{ConversationID: "conversation-paired-fork"}}
	if err := stageCrewAgentFork(team, offer, "owner", payload, now); err != nil {
		t.Fatal(err)
	}
	offer.Ready = true

	// Pending fork is visible to sender and recipient, never to an uninvolved third teammate.
	for _, viewer := range []string{"owner", "recipient"} {
		list, err := listCrewAgentForks("team", viewer, now)
		if err != nil || len(list) != 1 || !list[0].PairWithSender || list[0].Note != "Start from the token check above." {
			t.Fatalf("%s pending forks = %+v err=%v", viewer, list, err)
		}
	}
	if otherList, err := listCrewAgentForks("team", "other", now); err != nil || len(otherList) != 0 {
		t.Fatalf("uninvolved teammate saw pending fork: %+v err=%v", otherList, err)
	}
	// #8148: the Team monitor pops the copy up for its recipient only; the sender sees it in Agent copies, not as a pop-up.
	if got := crewTeamForkOffersFor(team, "recipient", now); len(got) != 1 || got[0].ID != offer.ID || got[0].AgentName != "Auth refactor" {
		t.Fatalf("recipient's monitor offers = %+v", got)
	}
	for _, viewer := range []string{"owner", "other"} {
		if got := crewTeamForkOffersFor(team, viewer, now); len(got) != 0 {
			t.Fatalf("%s's monitor offers = %+v, want none", viewer, got)
		}
	}

	// Prepare reserves the recipient-owned copy with the parent link while staying InTeam=false until import finishes.
	prepared, err := prepareCrewAgentForkCopy(team, offer, "recipient", "mac", now)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.OwnerID != "recipient" || prepared.InTeam || prepared.ForkedFromAgentID != source.ID || prepared.ForkedFromOwnerID != "owner" || prepared.ForkedFromName != "Auth refactor" {
		t.Fatalf("unexpected prepared copy: %+v", prepared)
	}

	// Completing the fork shares the copy with the sender only (#8197: Chosen people).
	team, err = readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	if err := completeCrewAgentFork(team, offer, "recipient", now); err != nil {
		t.Fatal(err)
	}
	after, err := readCrewTeam("team")
	if err != nil {
		t.Fatal(err)
	}
	copyRow, ok := after.Agents[offer.CopyAgentID]
	if !ok || copyRow.audience() != crewTeamAudienceChosen || !copyRow.canRead("owner") || copyRow.OwnerID != "recipient" || copyRow.ForkedFromAgentID != source.ID || copyRow.ForkedFromOwnerID != "owner" {
		t.Fatalf("completed copy row missing sharing/parent state: ok=%t row=%+v", ok, copyRow)
	}
	// The sender works in the copy; an uninvolved teammate does not.
	later := now.Add(5 * time.Hour)
	if !after.pairAllows(copyRow.ID, "owner", later) {
		t.Fatal("sender lost auto-pair on accepted teammate fork")
	}
	if after.pairAllows(copyRow.ID, "other", later) {
		t.Fatal("uninvolved teammate received auto-pair write access")
	}
	// First-turn note carries paired context and sender note without auto-reporting instructions.
	note := forkCopyFirstTurnNoteForOffer(offer, "Owner")
	if !strings.Contains(note, "Start from the token check above.") || !strings.Contains(note, "do not send automatic status reports") {
		t.Fatalf("unexpected paired fork first-turn note: %s", note)
	}
	noteOnlyOffer := offer
	noteOnlyOffer.NoteOnly = true
	noteOnlyText := forkCopyFirstTurnNoteForOffer(noteOnlyOffer, "Owner")
	if !strings.Contains(noteOnlyText, "starting fresh without the earlier chat history") || !strings.Contains(noteOnlyText, "Start from the token check above.") {
		t.Fatalf("unexpected note-only fork first-turn note: %s", noteOnlyText)
	}
	// Recipient remains owner and can make it Only me at any time (the sender cannot change it for them).
	if err := setCrewTeamAgentAudience(t.Context(), "team", "owner", copyRow.ID, crewTeamAudienceOnlyMe, nil); err == nil {
		t.Fatal("sender changed sharing on recipient's forked chat")
	}
	if err := setCrewTeamAgentAudience(t.Context(), "team", "recipient", copyRow.ID, crewTeamAudienceOnlyMe, nil); err != nil {
		t.Fatalf("recipient could not stop sharing: %v", err)
	}
	if stopped, err := readCrewTeam("team"); err != nil || stopped.pairAllows(copyRow.ID, "owner", later) {
		t.Fatal("sender kept access after recipient made the copy Only me", err)
	}
	_ = f
}

// #8182: a private SSH tab isn't in the Mac registry. Even identical tab
// suffixes on two linked machines must never select the other history.
func TestMachineForkReadsOnlySelectedSession(t *testing.T) {
	other := crewMachineProject{ConnectionID: "other", ProjectID: "p", Chats: []crewMachineChat{{Tab: "abc", SessionID: "other"}}}
	selected := crewMachineProject{ConnectionID: "box", ProjectID: "p", Chats: []crewMachineChat{{Tab: "abc", SessionID: "mine", ConversationID: "conversation-selected"}}}
	machines := []crewMachineProject{other, selected}
	tab := selected.prefix() + "abc"
	count := 0
	session := "mine"
	read := func(m crewMachineProject, c crewMachineChat) crewChatResult {
		count++
		if m.ConnectionID != "box" || c.Tab != "abc" {
			t.Fatal("read unrelated chat")
		}
		raw, err := json.Marshal(map[string]any{"session_id": session, "conversation_history": []llmtypes.MessageContent{llmtypes.TextPart(llmtypes.ChatMessageTypeHuman, "selected")}})
		if err != nil {
			t.Fatal(err)
		}
		return crewChatResult{Status: http.StatusOK, Body: raw}
	}
	got, err := machineForkSnapshot(machines, tab, read)
	if err != nil || count != 1 || got.Conversation.ConversationID != "conversation-selected" || len(got.Conversation.History) != 1 {
		t.Fatalf("snapshot reads=%d err=%v", count, err)
	}
	session = "other"
	if _, err = machineForkSnapshot(machines, tab, read); err == nil {
		t.Fatal("accepted replacement session")
	}
	if _, err = machineForkSnapshot(machines[:1], tab, read); err == nil || count != 2 {
		t.Fatal("fell back to unrelated chat")
	}
}
