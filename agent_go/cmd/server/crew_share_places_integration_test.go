package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/conditiontrigger"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/productschedule"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/schedulerstate"
)

// #8557 (PLAT-746-2476): end-to-end HTTP integration check of GET /crew-teams/{project}/share?places_for=
// through the real route and handlers with isolated local fixtures (no external sends or real watches):
//   - Owner receives Share places only for the explicitly requested own agent key, reflecting exact
//     chat-scoped active jobs (enabled watcher + tagged schedule), ignoring disabled jobs, surfacing
//     safe Team context hints without marking them enabled, and reflecting existing MCP bridge grants.
//   - Wrong/sibling chat keys never inherit another chat's active jobs or MCP grant, and missing/unknown/
//     raw-key queries leave Places empty.
//   - Co-owner/peer who can read the owner's shared chat never receives Places, active job state, or MCP
//     setup for the owner's agent; peer's own agent receives only peer's own state.
//   - Outsiders are refused (403), and opening /share?places_for= creates no new jobs or MCP grants.
func TestCrewSharePlacesHTTPIntegration(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")

	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"peer","username":"peer","role":"member","products":["work"]},
		{"id":"outsider","username":"outsider","role":"member","products":["work"]}
	]}`)
	if _, err := defaultProjectOwners().AddCoOwner(crewProfileID, "test-team", "peer"); err != nil {
		t.Fatal(err)
	}
	resetCrewOwnerCache()

	state, err := schedulerstate.Open(filepath.Join(t.TempDir(), "scheduler.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = state.Close() })
	f.api.scheduler = &SchedulerService{api: f.api, stateStore: state, runtimeStates: map[string]*ScheduleRuntimeState{}}
	f.api.projectActions = NewProjectActionDispatcher(f.api, f.api.agentProfiles)
	prevAPI := runningServerAPI
	runningServerAPI = f.api
	t.Cleanup(func() { runningServerAPI = prevAPI })

	createTab := func(user, tabID, name string) ProductConversationRecord {
		t.Helper()
		ctx := internalBotRequestContext(t.Context(), user)
		profile, err := f.api.agentProfiles.Resolve(crewProfileID, 0, user)
		if err != nil {
			t.Fatalf("resolve profile for %s: %v", user, err)
		}
		binding, owned, err := resolveConversationBindingForUser(ctx, user, profile, "team"+codeChatSideMarker+tabID)
		if err != nil || !owned {
			t.Fatalf("resolve binding %s/%s: owned=%t err=%v", user, tabID, owned, err)
		}
		rec, err := defaultProductConversationRegistryStore().resolveOrCreate(ctx, user, profile, binding, "")
		if err != nil {
			t.Fatalf("create tab %s/%s: %v", user, tabID, err)
		}
		if err := setCodeTabName(ctx, user, rec.ConversationKey, name, crewProfileID); err != nil {
			t.Fatalf("name tab %s/%s: %v", user, tabID, err)
		}
		return rec
	}

	ownerChatA := createTab("owner", "owner-alpha", "Release helper")
	ownerChatB := createTab("owner", "owner-beta", "Private helper")
	peerChat := createTab("peer", "peer-one", "Peer helper")

	team := crewTeam{
		ProjectID:    "team",
		Name:         "Test Team",
		OwnerID:      "owner",
		On:           true,
		SharingModel: crewTeamSharingModel,
		Repos:        []string{"Example/App"},
		People:       []crewTeamPerson{{UserID: "peer"}},
		Folder:       crewTeamFolder{ID: "shared", Folders: []string{"team"}},
		Agents: map[string]crewTeamRegisteredAgent{
			"ag-owner-a": {
				ID: "ag-owner-a", OwnerID: "owner", Tab: "owner-alpha", ChatKey: ownerChatA.ConversationKey,
				Name: "Release helper", Purpose: "Release triage", Place: "server", InTeam: true, Shared: true,
			},
			"ag-owner-b": {
				ID: "ag-owner-b", OwnerID: "owner", Tab: "owner-beta", ChatKey: ownerChatB.ConversationKey,
				Name: "Private helper", Purpose: "Private notes", Place: "server",
			},
			"ag-peer-1": {
				ID: "ag-peer-1", OwnerID: "peer", Tab: "peer-one", ChatKey: peerChat.ConversationKey,
				Name: "Peer helper", Purpose: "QA checks", Place: "server",
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	teamDir, err := crewTeamDir("team")
	if err != nil {
		t.Fatal(err)
	}
	// Team context includes one safe public Slack channel plus DM/secret-like entries that must never surface.
	contextBook := teamSourceBook{
		Version: 4,
		Sources: []teamSource{
			{ID: "s-1", Kind: "Slack", Title: "#releases — Prod deploys", URL: "https://example.slack.com/archives/C01234567"},
			{ID: "s-2", Kind: "Slack", Title: "DM with Alex", URL: "https://example.slack.com/archives/D01234567"},
			{ID: "s-3", Kind: "Slack", Title: "xoxb-secret-token", URL: "https://example.slack.com/archives/C09999999"},
		},
	}
	if err := fsutil.WriteJSONAtomic(filepath.Join(teamDir, "team-context.json"), contextBook, 0o600); err != nil {
		t.Fatal(err)
	}

	ownerCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner"})
	peerCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "peer", Username: "peer"})

	// Active tagged project schedule on ownerChatA (linear=enabled) and a disabled one (notion=disabled).
	if _, err := f.api.projectActions.CreateProjectSchedule(ownerCtx, "owner", crewProfileID, "team", productschedule.Schedule{
		Name:           "[Share:linear] Backlog blockers",
		Enabled:        true,
		CronExpression: "*/30 * * * *",
		Timezone:       "UTC",
		ChatKey:        ownerChatA.ConversationKey,
		Messages:       []string{"Check Linear blockers."},
	}); err != nil {
		t.Fatalf("create owner linear schedule: %v", err)
	}
	if _, err := f.api.projectActions.CreateProjectSchedule(ownerCtx, "owner", crewProfileID, "team", productschedule.Schedule{
		Name:           "[Share:notion] Release notes",
		Enabled:        false,
		CronExpression: "*/30 * * * *",
		Timezone:       "UTC",
		ChatKey:        ownerChatA.ConversationKey,
		Messages:       []string{"Check Notion changes."},
	}); err != nil {
		t.Fatalf("create owner disabled notion schedule: %v", err)
	}

	// Saved local watcher states (no external connector calls): owner Slack watcher on ownerChatA; peer Gmail watcher on peerChat.
	writeUserWatcher := func(ctx context.Context, user, id string, sched productschedule.Schedule) {
		t.Helper()
		sched.ID = id
		states := map[string]productScheduleUserState{
			projectScheduleStateKey(crewProfileID, "team", id): {
				Watcher: &conditionCallerDefinition{
					Source: conditionSource{
						ProfileID: crewProfileID,
						ProjectID: "team",
						Path:      externalCommandCrewRoot,
						Label:     "Test Team",
					},
					Schedule: sched,
				},
			},
		}
		raw, err := json.Marshal(states)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.api.projectActions.writeFile(ctx, productScheduleStatePath(user), string(raw)); err != nil {
			t.Fatalf("write watcher state for %s: %v", user, err)
		}
	}
	writeUserWatcher(ownerCtx, "owner", "w-owner-slack", productschedule.Schedule{
		Name:    "[Share:slack] Release channel",
		Enabled: true,
		Condition: &conditiontrigger.Config{
			ReplyWait: &conditiontrigger.ReplyWait{
				Source:  conditiontrigger.ReplySourceSlack,
				ChatKey: ownerChatA.ConversationKey,
				Ongoing: true,
			},
			Target: conditiontrigger.Target{Kind: "agent", ChatID: "owner-alpha"},
		},
	})
	writeUserWatcher(peerCtx, "peer", "w-peer-gmail", productschedule.Schedule{
		Name:    "[Share:gmail] Peer inbox",
		Enabled: true,
		Condition: &conditiontrigger.Config{
			CheckMode:      "inbox",
			EmailSource:    "personal_gmail",
			EmailAccountID: "g-peer",
			Target:         conditiontrigger.Target{Kind: "agent", ChatID: "peer-one"},
		},
	})

	// Existing MCP bridge registration on ownerChatA only (ownerChatB and peerChat stay unregistered).
	if _, err := f.api.registerHostedBridgeChat(internalBotRequestContext(t.Context(), "owner"), "owner", hostedBridgeBinding{
		Profile: crewProfileID,
		Project: "team",
		Chat:    ownerChatA.ConversationKey,
	}); err != nil {
		t.Fatalf("register ownerChatA MCP bridge: %v", err)
	}

	router := mux.NewRouter()
	f.api.registerCrewTeamRoutes(router)
	getShare := func(user, placesFor string) (int, crewSharePage) {
		t.Helper()
		path := "/crew-teams/team/share"
		if placesFor != "" {
			path += "?places_for=" + url.QueryEscape(placesFor)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, adminRequest(http.MethodGet, path, "", &UserClaims{UserID: user, Username: user}, nil))
		var page crewSharePage
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
				t.Fatalf("decode share page (%s, places_for=%q): %v\nbody=%s", user, placesFor, err, rec.Body.String())
			}
		}
		return rec.Code, page
	}
	findCard := func(page crewSharePage, key string) *crewShareAgent {
		for i := range page.Agents {
			if page.Agents[i].Key == key {
				return &page.Agents[i]
			}
		}
		return nil
	}
	placesByID := func(places []apicontract.CrewSharePlace) map[string]apicontract.CrewSharePlace {
		out := make(map[string]apicontract.CrewSharePlace, len(places))
		for _, p := range places {
			out[p.ID] = p
		}
		return out
	}

	ownerJobsBefore, err := f.api.projectActions.JobsForUserProject(ownerCtx, "owner", "team")
	if err != nil {
		t.Fatalf("owner jobs before: %v", err)
	}

	// 1. Plain GET /share without places_for omits Places on all own cards.
	code, plain := getShare("owner", "")
	if code != http.StatusOK {
		t.Fatalf("owner plain /share status=%d, want 200", code)
	}
	for _, card := range plain.Agents {
		if card.Ask != nil && len(card.Ask.Places) > 0 {
			t.Fatalf("plain /share without places_for populated Places on %s: %+v", card.Key, card.Ask.Places)
		}
	}

	// 2. Owner GET /share?places_for=ag-owner-a returns accurate chat-scoped places, hints, active jobs, and MCP grant.
	code, ownerA := getShare("owner", "ag-owner-a")
	if code != http.StatusOK {
		t.Fatalf("owner places_for=ag-owner-a status=%d, want 200", code)
	}
	cardA := findCard(ownerA, "ag-owner-a")
	cardB := findCard(ownerA, "ag-owner-b")
	if cardA == nil || cardA.Ask == nil || len(cardA.Ask.Places) == 0 {
		t.Fatalf("expected Places on ag-owner-a, got agents=%+v", ownerA.Agents)
	}
	if cardB == nil || cardB.Ask == nil || len(cardB.Ask.Places) != 0 {
		t.Fatalf("sibling chat ag-owner-b must not get Places when requesting ag-owner-a: %+v", cardB)
	}
	pA := placesByID(cardA.Ask.Places)
	if !pA["slack"].Enabled || !strings.Contains(pA["slack"].Suggestion, "#releases") || !strings.Contains(pA["slack"].Action, "#releases") {
		t.Fatalf("slack place mismatch on ag-owner-a: %+v", pA["slack"])
	}
	if strings.Contains(pA["slack"].Suggestion, "xoxb") || strings.Contains(pA["slack"].Suggestion, "DM with") {
		t.Fatalf("unsafe Team context hint leaked into slack suggestion: %+v", pA["slack"])
	}
	if !pA["linear"].Enabled {
		t.Fatalf("active [Share:linear] schedule on ag-owner-a not enabled: %+v", pA["linear"])
	}
	if pA["notion"].Enabled {
		t.Fatalf("disabled [Share:notion] schedule reported enabled: %+v", pA["notion"])
	}
	if pA["github"].Enabled || !strings.Contains(pA["github"].Suggestion, "example/app") {
		t.Fatalf("github hint must populate suggestion without enabling watch: %+v", pA["github"])
	}
	if pA["gmail"].Enabled {
		t.Fatalf("peer's Gmail watcher leaked onto owner's ag-owner-a: %+v", pA["gmail"])
	}
	if pA["google_chat"].Enabled || pA["google_chat"].Action != "" {
		t.Fatalf("unsupported google_chat must stay disabled without setup action: %+v", pA["google_chat"])
	}
	ownerAAddr := bridgeChatAddress("owner", crewProfileID, "team", ownerChatA.ConversationKey)
	if !pA["mcp"].Enabled || !strings.Contains(pA["mcp"].Action, ownerAAddr) {
		t.Fatalf("registered MCP bridge grant missing on ag-owner-a: %+v (want %s)", pA["mcp"], ownerAAddr)
	}

	// 3. Owner sibling chat ag-owner-b must not inherit ag-owner-a's active jobs or MCP grant.
	code, ownerB := getShare("owner", "ag-owner-b")
	if code != http.StatusOK {
		t.Fatalf("owner places_for=ag-owner-b status=%d, want 200", code)
	}
	if c := findCard(ownerB, "ag-owner-a"); c == nil || (c.Ask != nil && len(c.Ask.Places) != 0) {
		t.Fatalf("ag-owner-a got Places while requesting ag-owner-b: %+v", c)
	}
	cardBOnly := findCard(ownerB, "ag-owner-b")
	if cardBOnly == nil || cardBOnly.Ask == nil || len(cardBOnly.Ask.Places) == 0 {
		t.Fatalf("expected Places on ag-owner-b, got %+v", cardBOnly)
	}
	pB := placesByID(cardBOnly.Ask.Places)
	ownerBAddr := bridgeChatAddress("owner", crewProfileID, "team", ownerChatB.ConversationKey)
	if pB["slack"].Enabled || pB["linear"].Enabled || pB["mcp"].Enabled {
		t.Fatalf("ag-owner-a active jobs/MCP leaked onto ag-owner-b: slack=%t linear=%t mcp=%t", pB["slack"].Enabled, pB["linear"].Enabled, pB["mcp"].Enabled)
	}
	if !strings.Contains(pB["mcp"].Action, ownerBAddr) || strings.Contains(pB["mcp"].Action, ownerAAddr) {
		t.Fatalf("ag-owner-b MCP action targeted wrong chat: %q (want %s)", pB["mcp"].Action, ownerBAddr)
	}

	// 4. Wrong chat keys (unknown, peer agent ID, raw conversation key of a registered agent) leave Places empty.
	for _, wrong := range []string{"nonexistent-agent", "ag-peer-1", ownerChatA.ConversationKey} {
		code, res := getShare("owner", wrong)
		if code != http.StatusOK {
			t.Fatalf("owner places_for=%q status=%d, want 200", wrong, code)
		}
		for _, card := range res.Agents {
			if card.Ask != nil && len(card.Ask.Places) != 0 {
				t.Fatalf("wrong places_for=%q populated Places on %s: %+v", wrong, card.Key, card.Ask.Places)
			}
		}
	}

	// 5. Peer (co-owner who can read ag-owner-a) requesting owner's agent gets zero Places/MCP details for it.
	code, peerForOwner := getShare("peer", "ag-owner-a")
	if code != http.StatusOK {
		t.Fatalf("peer places_for=ag-owner-a status=%d, want 200", code)
	}
	if findCard(peerForOwner, "ag-owner-a") != nil {
		t.Fatalf("owner's agent appeared in peer's own Agents list: %+v", peerForOwner.Agents)
	}
	for _, card := range peerForOwner.Agents {
		if card.Ask != nil && len(card.Ask.Places) != 0 {
			t.Fatalf("peer requesting owner's agent populated Places on %s: %+v", card.Key, card.Ask.Places)
		}
	}

	// 6. Peer requesting peer's own agent gets only peer's own watcher/MCP state (never owner's).
	code, peerOwn := getShare("peer", "ag-peer-1")
	if code != http.StatusOK {
		t.Fatalf("peer places_for=ag-peer-1 status=%d, want 200", code)
	}
	peerCard := findCard(peerOwn, "ag-peer-1")
	if peerCard == nil || peerCard.Ask == nil || len(peerCard.Ask.Places) == 0 {
		t.Fatalf("expected Places on peer's own ag-peer-1, got %+v", peerOwn.Agents)
	}
	pPeer := placesByID(peerCard.Ask.Places)
	peerAddr := bridgeChatAddress("peer", crewProfileID, "team", peerChat.ConversationKey)
	if !pPeer["gmail"].Enabled {
		t.Fatalf("peer's own Gmail watcher not enabled on ag-peer-1: %+v", pPeer["gmail"])
	}
	if pPeer["slack"].Enabled || pPeer["linear"].Enabled || pPeer["mcp"].Enabled {
		t.Fatalf("owner's active jobs/MCP leaked onto peer's ag-peer-1: slack=%t linear=%t mcp=%t", pPeer["slack"].Enabled, pPeer["linear"].Enabled, pPeer["mcp"].Enabled)
	}
	if !strings.Contains(pPeer["mcp"].Action, peerAddr) || strings.Contains(pPeer["mcp"].Action, ownerAAddr) {
		t.Fatalf("peer MCP action targeted wrong address: %q (want %s)", pPeer["mcp"].Action, peerAddr)
	}

	// 7. Outsider is refused (403).
	if code, _ := getShare("outsider", "ag-owner-a"); code != http.StatusForbidden {
		t.Fatalf("outsider GET /share?places_for=ag-owner-a status=%d, want 403", code)
	}

	// 8. Opening /share?places_for= is strictly read-only: no new jobs or MCP registrations were created.
	ownerJobsAfter, err := f.api.projectActions.JobsForUserProject(ownerCtx, "owner", "team")
	if err != nil {
		t.Fatalf("owner jobs after: %v", err)
	}
	if len(ownerJobsAfter) != len(ownerJobsBefore) {
		t.Fatalf("GET /share?places_for= mutated jobs count: before=%d after=%d", len(ownerJobsBefore), len(ownerJobsAfter))
	}
	snapshot, err := readAgentMessageSnapshot(t.Context())
	if err != nil {
		t.Fatalf("read mailbox snapshot: %v", err)
	}
	_, bName, _ := strings.Cut(strings.TrimPrefix(ownerBAddr, "agent:"), "/")
	if _, reg, err := existingHostedBridgeRegistration(snapshot, "owner", hostedBridgeBinding{Profile: crewProfileID, Project: "team", Chat: ownerChatB.ConversationKey}, bName); err != nil || reg {
		t.Fatalf("GET /share?places_for= registered unregistered chat ownerChatB: reg=%t err=%v", reg, err)
	}
}
