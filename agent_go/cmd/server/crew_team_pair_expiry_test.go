package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/agent_go/internal/events"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

type notifyFlushRecorder struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
}

func (r *notifyFlushRecorder) Flush() {
	r.ResponseRecorder.Flush()
	select {
	case r.flushed <- struct{}{}:
	default:
	}
}

func saveTestConversationRecord(t *testing.T, owner string, rec ProductConversationRecord) {
	t.Helper()
	store := defaultProductConversationRegistryStore()
	path := productConversationRegistryPath(owner)
	doc, err := store.loadDocument(context.Background(), path)
	if err != nil {
		doc = productConversationRegistryDocument{
			Version: productConversationRegistryVersion,
			Entries: map[string]ProductConversationRecord{},
		}
	}
	if doc.Entries == nil {
		doc.Entries = map[string]ProductConversationRecord{}
	}
	doc.Entries[productConversationRegistryEntryKey(rec.ProfileID, rec.ConversationKey)] = rec
	if err := store.writeDocument(context.Background(), path, doc); err != nil {
		t.Fatal(err)
	}
}

type fixedPairClock struct {
	mu  sync.RWMutex
	now time.Time
}

func (c *fixedPairClock) Get() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

func (c *fixedPairClock) Set(ts time.Time) {
	c.mu.Lock()
	c.now = ts.UTC()
	c.mu.Unlock()
}

func withFixedPairClock(t *testing.T, start time.Time) *fixedPairClock {
	t.Helper()
	clock := &fixedPairClock{now: start.UTC()}
	prev := crewPairNow
	crewPairNow = clock.Get
	t.Cleanup(func() { crewPairNow = prev })
	return clock
}

func TestCrewTeamPairExpiryLifecycleAndCapabilityGate(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"priya","username":"priya","role":"member","products":["work"]},
		{"id":"sam","username":"sam","role":"member","products":["work"]}
	]}`)
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: "work", Folder: "timer-proj", OwnerID: "owner", ProjectID: "timer-proj", Users: []string{"priya", "sam"},
	}); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	clock := withFixedPairClock(t, base)

	agentID := "team-agent-11111111-1111-1111-1111-111111111111"
	team := crewTeam{
		ProjectID:       "timer-proj",
		OwnerID:         "owner",
		Name:            "Timer Team",
		On:              true,
		RegistryVersion: 1,
		SharingModel:    crewTeamSharingModel,
		People:          []crewTeamPerson{{UserID: "priya"}, {UserID: "sam"}},
		Agents: map[string]crewTeamRegisteredAgent{
			agentID: {
				ID:           agentID,
				OwnerID:      "owner",
				Tab:          "helper",
				ChatKey:      "timer-proj:chat:helper",
				Name:         "Helper",
				Place:        "server",
				Shared:       true,
				OrgShared:    true,
				OrgAskTeams:  []string{"qa-team"},
				OrgAskPeople: []string{"sam"},
				Rule:         crewTeamAgentRule{WhenOthersAsk: "Be concise."},
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	callRule := func(actor, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/crew-teams/timer-proj/agent-rule", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: actor, Username: actor, Provider: "web"}))
		rec := httptest.NewRecorder()
		handleCrewTeamAgentRule(rec, r, "timer-proj", actor)
		return rec
	}

	// 1. Customer ring (flag off): creation refused with 403 pair_timer_disabled.
	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	if crewPairTimerEnabled() {
		t.Fatal("expected pair_timer disabled on customer ring")
	}
	rec := callRule("owner", `{"agent_key":"`+agentID+`","pair":"chosen","people":["priya"],"pair_timer":"30m"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "pair_timer_disabled") {
		t.Fatalf("customer ring create = %d %s, want 403 pair_timer_disabled", rec.Code, rec.Body.String())
	}

	// 2. Test ring (flag on): fresh pair without pair_timer defaults to No timer.
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	if !crewPairTimerEnabled() {
		t.Fatal("expected pair_timer enabled on test ring")
	}
	rec = callRule("owner", `{"agent_key":"`+agentID+`","pair":"chosen","people":["priya"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("fresh pair = %d %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if _, has := resp["pair_expires_at"]; has {
		t.Fatalf("fresh pair without timer should omit pair_expires_at, got %v", resp["pair_expires_at"])
	}
	if resp["pair_timer_enabled"] != true {
		t.Fatalf("expected pair_timer_enabled=true, got %v", resp["pair_timer_enabled"])
	}

	// Extending an untimed pair is refused.
	rec = callRule("owner", `{"agent_key":"`+agentID+`","pair_timer":"extend_30m"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_pair_timer") {
		t.Fatalf("extend untimed = %d %s, want 400 invalid_pair_timer", rec.Code, rec.Body.String())
	}

	// 3. Set 30m timer with mixed pair_access (priya Can type, sam View only).
	rec = callRule("owner", `{"agent_key":"`+agentID+`","pair":"chosen","people":["priya","sam"],"pair_access":{"default":"view","people":{"priya":"type"}},"pair_timer":"30m"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("set 30m = %d %s", rec.Code, rec.Body.String())
	}
	want30 := base.Add(30 * time.Minute).Format(time.RFC3339)
	resp = map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["pair_expires_at"] != want30 {
		t.Fatalf("pair_expires_at = %v, want %s", resp["pair_expires_at"], want30)
	}
	peopleView, _ := resp["people"].(map[string]any)
	if peopleView["expires_at"] != want30 {
		t.Fatalf("people.expires_at = %v, want %s", peopleView["expires_at"], want30)
	}

	// Verify /tab and /share expose pair_timer_enabled and pair_expires_at for owner AND View-only teammate.
	loaded, err := readCrewTeam("timer-proj")
	if err != nil {
		t.Fatal(err)
	}
	ownerTab := crewTeamTabFor(context.Background(), loaded, "owner")
	if !ownerTab.PairTimerEnabled {
		t.Fatal("expected TeamTabView.PairTimerEnabled=true")
	}
	var ownerRow *crewTeamTabAgent
	for i := range ownerTab.Agents {
		if ownerTab.Agents[i].ID == agentID {
			ownerRow = &ownerTab.Agents[i]
		}
	}
	if ownerRow == nil || ownerRow.PairExpiresAt != want30 || ownerRow.Pair == nil || ownerRow.Pair.ExpiresAt != want30 {
		t.Fatalf("owner tab row missing expiry: %+v", ownerRow)
	}
	card := crewShareAgentCard(loaded, *ownerRow)
	if card.Ask == nil || !card.Ask.PairTimerEnabled || card.Ask.PairExpiresAt != want30 {
		t.Fatalf("share card missing timer fields: %+v", card.Ask)
	}
	samTab := crewTeamTabFor(context.Background(), loaded, "sam")
	var samRow *crewTeamTabAgent
	for i := range samTab.Agents {
		if samTab.Agents[i].ID == agentID {
			samRow = &samTab.Agents[i]
		}
	}
	if samRow == nil || !samRow.ChatInvited || samRow.CanPairWrite || samRow.PairExpiresAt != want30 {
		t.Fatalf("view-only teammate row should carry pair_expires_at without write: %+v", samRow)
	}

	// 4. Unrelated saves (share, purpose, when_others_ask, questions_only, audience edit) must preserve pair_expires_at.
	for _, body := range []string{
		`{"agent_key":"` + agentID + `","share":false}`,
		`{"agent_key":"` + agentID + `","share":true}`,
		`{"agent_key":"` + agentID + `","purpose":"Help with timers"}`,
		`{"agent_key":"` + agentID + `","when_others_ask":"Stay brief."}`,
		`{"agent_key":"` + agentID + `","questions_only":true}`,
		`{"agent_key":"` + agentID + `","pair":"chosen","people":["priya","sam"],"pair_access":{"default":"view","people":{"priya":"type"}}}`,
	} {
		rec = callRule("owner", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("unrelated save %s = %d %s", body, rec.Code, rec.Body.String())
		}
		got, _ := readCrewTeam("timer-proj")
		if got.Agents[agentID].PairExpiresAt != want30 {
			t.Fatalf("unrelated save %s altered pair_expires_at to %q, want %q", body, got.Agents[agentID].PairExpiresAt, want30)
		}
	}

	// 5. Set 60m standalone, then extend +30m -> 90m.
	rec = callRule("owner", `{"agent_key":"`+agentID+`","pair_timer":"60m"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("set 60m = %d %s", rec.Code, rec.Body.String())
	}
	want60 := base.Add(60 * time.Minute).Format(time.RFC3339)
	if got, _ := readCrewTeam("timer-proj"); got.Agents[agentID].PairExpiresAt != want60 {
		t.Fatalf("after 60m = %q, want %q", got.Agents[agentID].PairExpiresAt, want60)
	}
	rec = callRule("owner", `{"agent_key":"`+agentID+`","pair_timer":"extend_30m"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("extend +30m = %d %s", rec.Code, rec.Body.String())
	}
	want90 := base.Add(90 * time.Minute).Format(time.RFC3339)
	if got, _ := readCrewTeam("timer-proj"); got.Agents[agentID].PairExpiresAt != want90 {
		t.Fatalf("after extend_30m = %q, want %q", got.Agents[agentID].PairExpiresAt, want90)
	}

	// Contradictory requests refused.
	for _, bad := range []string{
		`{"agent_key":"` + agentID + `","pair":"only_me","pair_timer":"30m"}`,
		`{"agent_key":"` + agentID + `","pair":"whole_team","pair_timer":"end"}`,
		`{"agent_key":"` + agentID + `","pair_timer":"bogus"}`,
	} {
		rec = callRule("owner", bad)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("contradictory %s = %d %s, want 400", bad, rec.Code, rec.Body.String())
		}
	}

	// 6. Clear timer ("none") works even when creation flag is turned off (customer ring).
	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	rec = callRule("owner", `{"agent_key":"`+agentID+`","pair_timer":"none"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear timer on customer ring = %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := readCrewTeam("timer-proj"); got.Agents[agentID].PairExpiresAt != "" || got.Agents[agentID].audience() != crewTeamAudienceChosen {
		t.Fatalf("clear timer should keep chosen audience with empty expiry: %+v", got.Agents[agentID])
	}

	// 7. Re-enable 30m timer, then End session ("end") on customer ring: revokes Full chat while preserving Shared/OrgShared/Rule.
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	if rec = callRule("owner", `{"agent_key":"`+agentID+`","pair_timer":"30m"}`); rec.Code != http.StatusOK {
		t.Fatalf("re-arm 30m = %d %s", rec.Code, rec.Body.String())
	}
	t.Setenv(featureflags.RingEnv, featureflags.RingCustomer)
	rec = callRule("owner", `{"agent_key":"`+agentID+`","pair_timer":"end"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("end session = %d %s", rec.Code, rec.Body.String())
	}
	afterEnd, _ := readCrewTeam("timer-proj")
	rowAfterEnd := afterEnd.Agents[agentID]
	if rowAfterEnd.InTeam || len(rowAfterEnd.People) != 0 || rowAfterEnd.PairAccess != nil || rowAfterEnd.PairExpiresAt != "" {
		t.Fatalf("end session did not clear Full chat fields: %+v", rowAfterEnd)
	}
	if !rowAfterEnd.Shared || !rowAfterEnd.OrgShared || rowAfterEnd.Rule.WhenOthersAsk != "Stay brief." || !rowAfterEnd.Rule.QuestionsOnly {
		t.Fatalf("end session must preserve Ask/OrgShared/Rule: %+v", rowAfterEnd)
	}

	if !slices.Equal(rowAfterEnd.OrgAskTeams, []string{"qa-team"}) || !slices.Equal(rowAfterEnd.OrgAskPeople, []string{"sam"}) {
		t.Fatal("ending full chat must preserve scoped organization Ask grants")
	}

	// 8. Malformed pair_expires_at fails closed.
	badAgent := crewTeamRegisteredAgent{OwnerID: "owner", InTeam: true, PairExpiresAt: "not-a-timestamp"}
	if !badAgent.pairExpiredAt(clock.Get()) || badAgent.audienceAt(clock.Get()) != crewTeamAudienceOnlyMe || badAgent.canReadAt("priya", clock.Get()) {
		t.Fatal("malformed pair_expires_at must fail closed")
	}
}

func TestCrewTeamPairExpiryLiveReadsStreamsQueuedWritesAndCoOwnerPreserved(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	ws, _ := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"coowner","username":"casey","role":"member","products":["work"]},
		{"id":"priya","username":"priya","role":"member","products":["work"]},
		{"id":"sam","username":"sam","role":"member","products":["work"]}
	]}`)

	base := time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC)
	clock := withFixedPairClock(t, base)

	projectID := "online-timer-proj"
	wsPath := "Crew/" + projectID
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: "work", Folder: projectID, OwnerID: "owner", ProjectID: projectID,
		CoOwners: []string{"coowner"}, Users: []string{"priya", "sam"},
	}); err != nil {
		t.Fatal(err)
	}
	chatKey := projectID + codeChatSideMarker + "helper"
	sessionID := "sess-timer-live-1"
	saveTestConversationRecord(t, "owner", ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationKey: chatKey,
		ConversationID:  "conv-timer-1",
		SessionID:       sessionID,
		WorkspacePath:   wsPath,
		Title:           "Timed Helper",
	})

	agentID := "team-agent-22222222-2222-2222-2222-222222222222"
	expiresAt := base.Add(30 * time.Minute).Format(time.RFC3339)
	team := crewTeam{
		ProjectID:       projectID,
		OwnerID:         "owner",
		Name:            "Online Timer",
		On:              true,
		RegistryVersion: 1,
		SharingModel:    crewTeamSharingModel,
		People:          []crewTeamPerson{{UserID: "coowner"}, {UserID: "priya"}, {UserID: "sam"}},
		Agents: map[string]crewTeamRegisteredAgent{
			agentID: {
				ID:            agentID,
				OwnerID:       "owner",
				Tab:           "helper",
				ChatKey:       chatKey,
				Name:          "Timed Helper",
				Place:         "server",
				People:        []string{"priya", "sam"},
				PairAccess:    &crewPairAccess{Default: "view", People: map[string]string{"priya": "type"}},
				PairExpiresAt: expiresAt,
				Shared:        true,
				OrgShared:     true,
				AskPeople:     []string{"sam"},
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	store := events.NewEventStore(100)
	store.SetSessionOwner(sessionID, "owner")
	api := &StreamingAPI{eventStore: store}

	reqAs := func(uid, target string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		return r.WithContext(context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: uid, Username: uid, Provider: "web"}))
	}

	// Before expiry: priya & sam can read retained session; priya can write; sam is view_only.
	if limit := api.crewSessionChatLimit(reqAs("priya", "/api/sessions/"+sessionID+"/events"), sessionID); limit != nil {
		t.Fatalf("expected priya allowed before expiry, got %+v", limit)
	}
	if limit := api.crewSessionChatLimit(reqAs("sam", "/api/sessions/"+sessionID+"/events"), sessionID); limit != nil {
		t.Fatalf("expected sam allowed before expiry, got %+v", limit)
	}
	if _, status, code, _ := admitCrewPairChat(reqAs("priya", "/api/crew-teams/"+projectID+"/pair-send"), projectID, agentID); status != 0 {
		t.Fatalf("expected priya pair-send admitted before expiry, got %d %s", status, code)
	}
	if _, status, code, _ := admitCrewPairChat(reqAs("sam", "/api/crew-teams/"+projectID+"/pair-send"), projectID, agentID); status != 403 || code != "view_only" {
		t.Fatalf("expected sam view_only before expiry, got %d %s", status, code)
	}
	if ok, reason := crewPairTypingAllowed(context.Background(), "owner", chatKey, sessionID, "priya"); !ok || reason != "can_type" {
		t.Fatalf("expected queued typing allowed before expiry, got (%v, %q)", ok, reason)
	}

	// Advance clock past pair_expires_at WITHOUT running cleanup sweep yet!
	clock.Set(base.Add(31 * time.Minute))

	// 1. Live & retained reads fail closed immediately for priya and sam.
	if limit := api.crewSessionChatLimit(reqAs("priya", "/api/sessions/"+sessionID+"/events"), sessionID); limit == nil {
		t.Fatal("expected priya retained session read refused after expiry")
	}
	if limit := api.crewSessionChatLimit(reqAs("sam", "/api/sessions/"+sessionID+"/events"), sessionID); limit == nil {
		t.Fatal("expected sam retained session read refused after expiry")
	}
	if _, ok := projectAgentForViewer(context.Background(), projectID, "priya", chatKey); ok {
		t.Fatal("expected projectAgentForViewer false after expiry")
	}
	if rows := projectTeamAgentsFor(context.Background(), projectID, "priya"); len(rows) != 0 {
		t.Fatalf("expected projectTeamAgentsFor empty after expiry, got %+v", rows)
	}
	if loaded, _ := readCrewTeam(projectID); crewTeamViewerCanReadChat(loaded, loaded.Agents[agentID], "priya") {
		t.Fatal("expected crewTeamViewerCanReadChat false after expiry")
	}

	// 2. Stale writes and queued turn recheck fail closed with pair_expired.
	if _, status, code, _ := admitCrewPairChat(reqAs("priya", "/api/crew-teams/"+projectID+"/pair-send"), projectID, agentID); status != 403 || code != "pair_expired" {
		t.Fatalf("expected 403 pair_expired on stale pair-send, got %d %s", status, code)
	}
	if ok, reason := crewPairTypingAllowed(context.Background(), "owner", chatKey, sessionID, "priya"); ok || reason != "pair_expired" {
		t.Fatalf("expected queued typing refused with pair_expired, got (%v, %q)", ok, reason)
	}
	// Queued turn recheck rejects priya's queued team_pair turn.
	qTurn := queuedConversationTurn{
		ID:        "q-1",
		UserID:    "owner",
		SessionID: sessionID,
		Request:   QueryRequest{AgentProfileConversationKey: chatKey},
		Principal: queuedConversationPrincipal{
			DeliveredMessageSession: sessionID,
			DeliveredMessageUser:    "owner",
			DeliveredMessage: map[string]interface{}{
				"source":         "team_pair",
				"sender_user_id": "priya",
				"sender_label":   "priya",
			},
		},
	}
	if err := crewPairQueuedTurnRecheck(context.Background(), qTurn); err == nil || !strings.Contains(err.Error(), "pair_expired") {
		t.Fatalf("expected queued turn recheck to fail with pair_expired, got %v", err)
	}

	// 3. /project-agents GET returns 403 pair_expired.
	projReq := mux.SetURLVars(reqAs("priya", "/api/crew-teams/"+projectID+"/project-agents?tab=helper"), map[string]string{"project": projectID})
	projRec := httptest.NewRecorder()
	api.handleProjectAgents(projRec, projReq)
	if projRec.Code != http.StatusForbidden || !strings.Contains(projRec.Body.String(), "pair_expired") {
		t.Fatalf("expected /project-agents 403 pair_expired, got %d %s", projRec.Code, projRec.Body.String())
	}

	// 4. Extending an expired session returns 409 pair_expired.
	extReq := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+projectID+"/agent-rule", strings.NewReader(`{"agent_key":"`+agentID+`","pair_timer":"extend_30m"}`))
	extReq = extReq.WithContext(context.WithValue(extReq.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner", Provider: "web"}))
	extRec := httptest.NewRecorder()
	handleCrewTeamAgentRule(extRec, extReq, projectID, "owner")
	if extRec.Code != http.StatusConflict || !strings.Contains(extRec.Body.String(), "pair_expired") {
		t.Fatalf("expected extend expired -> 409 pair_expired, got %d %s", extRec.Code, extRec.Body.String())
	}

	// 5. Ask (Shared, OrgShared, AskPeople) and inherited Co-owner reads stay untouched!
	loaded, _ := readCrewTeam(projectID)
	if !loaded.Agents[agentID].canBeAsked("priya") || !loaded.Agents[agentID].canBeAsked("sam") || !loaded.Agents[agentID].canBeAskedByOrg("outsider") {
		t.Fatalf("expiry must preserve Shared/AskPeople/OrgShared: %+v", loaded.Agents[agentID])
	}
	if limit := api.crewSessionChatLimit(reqAs("coowner", "/api/sessions/"+sessionID+"/events"), sessionID); limit != nil {
		t.Fatalf("expiry must preserve co-owner inherited read, got %+v", limit)
	}

	// 6. Live server SSE stream closes immediately on next event after expiry without leaking the event.
	clock.Set(base.Add(10 * time.Minute)) // active again for stream connect
	sseCtx, cancelSSE := context.WithCancel(context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "priya", Username: "priya", Provider: "web"}))
	defer cancelSSE()
	sseReq := mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/api/sessions/"+sessionID+"/events/stream", nil).WithContext(sseCtx), map[string]string{"session_id": sessionID})
	flushed := make(chan struct{}, 1)
	sseRec := &notifyFlushRecorder{ResponseRecorder: httptest.NewRecorder(), flushed: flushed}
	doneSSE := make(chan struct{})
	go func() {
		defer close(doneSSE)
		api.handleSSEStream(sseRec, sseReq)
	}()
	// Wait for initial SSE status flush (subscription active), then expire and publish a secret event.
	select {
	case <-flushed:
	case <-time.After(2 * time.Second):
		cancelSSE()
		t.Fatal("SSE stream never flushed initial status")
	}
	clock.Set(base.Add(35 * time.Minute))
	store.AddEvent(sessionID, events.Event{
		ID:        "ev-after-expiry",
		Type:      "user_message",
		SessionID: sessionID,
		Timestamp: clock.Get(),
		Data: unifiedevents.NewAgentEvent(&unifiedevents.GenericEventData{
			Data: map[string]interface{}{"content": "POST_EXPIRY_SECRET_LINE"},
		}),
	})
	select {
	case <-doneSSE:
	case <-time.After(3 * time.Second):
		cancelSSE()
		t.Fatal("live SSE stream did not close after pair_expires_at passed")
	}
	if strings.Contains(sseRec.Body.String(), "POST_EXPIRY_SECRET_LINE") {
		t.Fatalf("live SSE stream leaked post-expiry event: %s", sseRec.Body.String())
	}

	// 7. Re-pairing after expiry without pair_timer starts fresh with No timer (never carries stale expired timestamp).
	rePairReq := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+projectID+"/agent-rule", strings.NewReader(`{"agent_key":"`+agentID+`","pair":"chosen","people":["priya"]}`))
	rePairReq = rePairReq.WithContext(context.WithValue(rePairReq.Context(), UserContextKey, &UserClaims{UserID: "owner", Username: "owner", Provider: "web"}))
	rePairRec := httptest.NewRecorder()
	handleCrewTeamAgentRule(rePairRec, rePairReq, projectID, "owner")
	if rePairRec.Code != http.StatusOK {
		t.Fatalf("re-pair after expiry = %d %s", rePairRec.Code, rePairRec.Body.String())
	}
	reloaded, _ := readCrewTeam(projectID)
	if reloaded.Agents[agentID].PairExpiresAt != "" || !reloaded.pairAllows(agentID, "priya", clock.Get()) {
		t.Fatalf("re-pair after expiry should be active with No timer: %+v", reloaded.Agents[agentID])
	}
}

func TestCrewTeamPairExpiryOfflineOwnerSweepHeldWritesAndMirrors(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	ws, _ := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)
	prevMirrorPref := claudeAIMirrorPrefOverride
	claudeAIMirrorPrefOverride = filepath.Join(t.TempDir(), "claude-ai-mirror-prefs.json")
	t.Cleanup(func() { claudeAIMirrorPrefOverride = prevMirrorPref })

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"priya","username":"priya","role":"member","products":["work"]}
	]}`)

	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clock := withFixedPairClock(t, base)

	projectID := "offline-mac-proj"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: "work", Folder: projectID, OwnerID: "owner", ProjectID: projectID, Users: []string{"priya"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(projectID, crewroot.SyncBinding{
		Mode: "relay", Side: "server", Editing: "local", PairID: "owner-pair", PeerProjectID: "mac-offline",
	}); err != nil {
		t.Fatal(err)
	}
	macChatKey := projectID + codeChatSideMarker + "macpair"
	macAgentID := "team-agent-33333333-3333-3333-3333-333333333333"
	expiresAt := base.Add(30 * time.Minute).Format(time.RFC3339)
	macTeam := crewTeam{
		ProjectID:       projectID,
		OwnerID:         "owner",
		Name:            "Offline Owner Team",
		On:              true,
		RegistryVersion: 1,
		SharingModel:    crewTeamSharingModel,
		People:          []crewTeamPerson{{UserID: "priya"}},
		Agents: map[string]crewTeamRegisteredAgent{
			macAgentID: {
				ID:            macAgentID,
				OwnerID:       "owner",
				Tab:           "macpair",
				ChatKey:       macChatKey,
				Name:          "Mac Paired",
				Place:         "mac",
				InTeam:        true,
				PairExpiresAt: expiresAt,
				Shared:        true,
			},
		},
	}
	if err := writeCrewTeamAgentFixture(macTeam); err != nil {
		t.Fatal(err)
	}

	// Separate online project for Claude Mirror Bridge expiry & sweep verification (mirrors apply to online chats).
	mirrorProj := "online-mirror-proj"
	mirrorWS := "Crew/" + mirrorProj
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: "work", Folder: mirrorProj, OwnerID: "owner", ProjectID: mirrorProj, Users: []string{"priya"},
	}); err != nil {
		t.Fatal(err)
	}
	mirrorChatKey := mirrorProj + codeChatSideMarker + "mirror"
	sessionID := "sess-mirror-expire-1"
	saveTestConversationRecord(t, "owner", ProductConversationRecord{
		ProfileID:       crewProfileID,
		ConversationKey: mirrorChatKey,
		ConversationID:  "conv-mirror-1",
		SessionID:       sessionID,
		WorkspacePath:   mirrorWS,
		Title:           "Online Mirrored",
	})
	mirrorAgentID := "team-agent-44444444-4444-4444-4444-444444444444"
	mirrorTeam := crewTeam{
		ProjectID:       mirrorProj,
		OwnerID:         "owner",
		Name:            "Online Mirror Team",
		On:              true,
		RegistryVersion: 1,
		SharingModel:    crewTeamSharingModel,
		People:          []crewTeamPerson{{UserID: "priya"}},
		Agents: map[string]crewTeamRegisteredAgent{
			mirrorAgentID: {
				ID:            mirrorAgentID,
				OwnerID:       "owner",
				Tab:           "mirror",
				ChatKey:       mirrorChatKey,
				Name:          "Online Mirrored",
				Place:         "server",
				People:        []string{"priya"},
				PairExpiresAt: expiresAt,
				Shared:        true,
			},
		},
	}
	if err := writeCrewTeamAgentFixture(mirrorTeam); err != nil {
		t.Fatal(err)
	}

	// Queue an offline-Mac held pair_send, seed cached Mac tabs (Mac offline), and enable a Claude mirror preference while active.
	macConv := "mac-conv-offline-1"
	crewMacTeamTabsCache.Store(projectID+"\x00owner", crewMacTeamTabsRead{
		at:   base,
		tabs: []crewMacTeamTab{{Person: "owner", Tab: "macpair", ConversationID: macConv, Name: "Mac Paired"}},
	})
	t.Cleanup(func() { crewMacTeamTabsCache.Delete(projectID + "\x00owner") })
	admitted := crewPairAdmitted{team: macTeam, agent: macTeam.Agents[macAgentID], ownerID: "owner", senderID: "priya"}
	if err := holdCrewPairSend(projectID, admitted, crewChatCall{
		Operation:    crewPairHeldOperation,
		Tab:          "macpair",
		Message:      "queued while owner Mac is offline",
		SubmissionID: "sub-held-1",
		Caller:       "priya",
	}); err != nil {
		t.Fatal(err)
	}
	if err := setClaudeAIMirrorPref(sessionID, "priya", claudeAIMirrorPrefEntry{
		AccountID: "acct-priya", OwnerID: "owner", ProjectID: mirrorProj, AgentID: mirrorAgentID, ConversationKey: mirrorChatKey,
	}, true); err != nil {
		t.Fatal(err)
	}

	api := &StreamingAPI{}
	macSession := crewChatSessionID(projectID, macConv)
	macWatchReq := httptest.NewRequest(http.MethodGet, "/api/sessions/"+macSession+"/events/stream", nil)
	macWatchReq = macWatchReq.WithContext(context.WithValue(macWatchReq.Context(), UserContextKey, &UserClaims{UserID: "priya", Username: "priya", Provider: "web"}))

	// Before expiry: Mac relay watch & retained read allowed, held pair send allowed, mirror admitted.
	watchCtxReq, watchOK := api.crewMacTeamWatchContext(macWatchReq, projectID, macConv)
	if !watchOK || !crewMacTeamWatchAllowed(watchCtxReq, projectID) {
		t.Fatal("expected Mac relay watch allowed before expiry")
	}
	if limit := api.crewMacChatLimit(macWatchReq, projectID, macConv); limit != nil {
		t.Fatalf("expected Mac relay read allowed before expiry, got %+v", limit)
	}
	if allow, perm := heldPairSendAllowed(projectID, crewMacWaitingMessage{AgentID: macAgentID}, "priya"); !allow || perm {
		t.Fatalf("expected held pair send allowed before expiry, got allow=%v perm=%v", allow, perm)
	}
	if resolved := api.resolveClaudeMirrorChat(context.Background(), sessionID, "priya", mirrorProj); !resolved.Found || !resolved.Paired || resolved.Access != "write" {
		t.Fatalf("expected mirror write admitted before expiry, got %+v", resolved)
	}

	// Advance clock past expiry with owner Mac completely offline (no relay socket!).
	clock.Set(base.Add(31 * time.Minute))

	// Before sweep: open Mac watch stream closes, retained Mac read refuses, held pair send permanently refused, mirror shows pair_expired.
	if crewMacTeamWatchAllowed(watchCtxReq, projectID) {
		t.Fatal("expected open Mac relay watch refused after expiry while owner Mac offline")
	}
	if limit := api.crewMacChatLimit(macWatchReq, projectID, macConv); limit == nil {
		t.Fatal("expected retained Mac relay read refused after expiry while owner Mac offline")
	}
	if allow, perm := heldPairSendAllowed(projectID, crewMacWaitingMessage{AgentID: macAgentID}, "priya"); allow || !perm {
		t.Fatalf("expected held pair send permanently refused after expiry, got allow=%v perm=%v", allow, perm)
	}
	if resolved := api.resolveClaudeMirrorChat(context.Background(), sessionID, "priya", mirrorProj); !resolved.Found || resolved.Paired || resolved.Reason != "pair_expired" {
		t.Fatalf("expected mirror resolution pair_expired, got %+v", resolved)
	}

	// Linked-Team projection of the online project row reflects expiry immediately (no Pair audience, Ask preserved).
	linkedTeam := crewTeam{
		ProjectID: "linked-team-proj",
		OwnerID:   "owner",
		On:        true,
		Projects:  []crewTeamProject{{ProjectID: mirrorProj}},
		Agents: map[string]crewTeamRegisteredAgent{
			"linked-agent-1": {
				ID:      "linked-agent-1",
				OwnerID: crewTeamProjectMakerID(mirrorProj, "owner"),
				ChatKey: mirrorChatKey,
			},
		},
	}
	projected := linkedTeam.withProjectRecord(linkedTeam.Agents["linked-agent-1"])
	if projected.InTeam || len(projected.People) != 0 || projected.PairAccess != nil || !projected.Shared || projected.PairExpiresAt != expiresAt {
		t.Fatalf("linked-Team projection did not fail closed on expired pair: %+v", projected)
	}

	// Periodic cleanup sweep reverts BOTH expired teams to Off, preserves Shared (Ask), purges held pair sends, and revokes mirrors.
	if n := sweepExpiredCrewTeamPairs(context.Background(), clock.Get()); n != 2 {
		t.Fatalf("sweepExpiredCrewTeamPairs = %d, want 2", n)
	}
	after, err := readCrewTeam(projectID)
	if err != nil {
		t.Fatal(err)
	}
	row := after.Agents[macAgentID]
	if row.InTeam || len(row.People) != 0 || row.PairAccess != nil || row.PairExpiresAt != "" {
		t.Fatalf("sweep did not revert expired Mac pair: %+v", row)
	}
	if !row.Shared {
		t.Fatal("sweep must preserve Shared (Ask) on Mac project")
	}
	if waiting, err := readCrewMacWaiting(projectID); err == nil && len(waiting.Waiting) != 0 {
		t.Fatalf("sweep should purge expired held pair_send messages, remaining: %+v", waiting.Waiting)
	}
	if _, ok := getClaudeAIMirrorPref(sessionID, "priya"); ok {
		t.Fatal("sweep should clear expired Claude mirror preference")
	}
	afterMirror, err := readCrewTeam(mirrorProj)
	if err != nil {
		t.Fatal(err)
	}
	if mRow := afterMirror.Agents[mirrorAgentID]; mRow.InTeam || len(mRow.People) != 0 || mRow.PairExpiresAt != "" || !mRow.Shared {
		t.Fatalf("sweep did not cleanly revert online mirror pair while preserving Shared: %+v", mRow)
	}

	// Second sweep is a clean no-op with no revision churn.
	revBefore := after.Revision
	if n := sweepExpiredCrewTeamPairs(context.Background(), clock.Get()); n != 0 {
		t.Fatalf("second sweep = %d, want 0", n)
	}
	afterSecond, _ := readCrewTeam(projectID)
	if afterSecond.Revision != revBefore {
		t.Fatalf("no-op sweep bumped revision %d -> %d", revBefore, afterSecond.Revision)
	}
}

func assertCrewTeamWorkspaceUnlocked(t *testing.T, project, label string) {
	t.Helper()
	dir, err := crewTeamDir(project)
	if err != nil {
		t.Fatalf("%s: crewTeamDir(%q): %v", label, project, err)
	}
	lockCtx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	unlock, err := wf.LockWorkspace(lockCtx, dir)
	if err != nil {
		t.Fatalf("%s: workspace lock still held during post-save I/O: %v", label, err)
	}
	unlock()
}

func TestCrewTeamPairExpiryReleasesWorkspaceLockBeforeIO(t *testing.T) {
	t.Setenv("AGENTWORKS_STATE_ROOT", t.TempDir())
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("MULTI_USER_MODE", "true")
	t.Setenv(featureflags.RingEnv, featureflags.RingTest)
	ws, _ := newFakeWorkspaceServer(t)
	t.Setenv("WORKSPACE_API_URL", ws.URL)

	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"alex","role":"member","products":["work"]},
		{"id":"priya","username":"priya","role":"member","products":["work"]}
	]}`)

	base := time.Date(2026, 12, 19, 4, 0, 0, 0, time.UTC)
	clock := withFixedPairClock(t, base)

	projectID := "lock-release-expiry-proj"
	if err := defaultProjectOwners().Register(projectOwnerRecord{
		Product: "work", Folder: projectID, OwnerID: "owner", ProjectID: projectID, Users: []string{"priya"},
	}); err != nil {
		t.Fatal(err)
	}
	agentID := "team-agent-55555555-5555-5555-5555-555555555555"
	seedTeam := func(expiresAt string) {
		t.Helper()
		team := crewTeam{
			ProjectID:       projectID,
			OwnerID:         "owner",
			Name:            "Lock Check Team",
			On:              true,
			RegistryVersion: 1,
			SharingModel:    crewTeamSharingModel,
			People:          []crewTeamPerson{{UserID: "priya"}},
			Agents: map[string]crewTeamRegisteredAgent{
				agentID: {
					ID:            agentID,
					OwnerID:       "owner",
					Tab:           "main",
					ChatKey:       projectID + codeChatSideMarker + "main",
					Name:          "Main",
					Place:         "server",
					People:        []string{"priya"},
					PairExpiresAt: expiresAt,
					Shared:        true,
				},
			},
		}
		if err := writeCrewTeamAgentFixture(team); err != nil {
			t.Fatal(err)
		}
	}

	origReconcile := reconcileClaudeMirrorsForTeamAgentFn
	origPurge := purgeExpiredHeldPairSendsFn
	origNote := noteCrewTeamAgentChangedFn
	t.Cleanup(func() {
		reconcileClaudeMirrorsForTeamAgentFn = origReconcile
		purgeExpiredHeldPairSendsFn = origPurge
		noteCrewTeamAgentChangedFn = origNote
	})

	var reconcileCalls, purgeCalls, noteCalls int
	reconcileClaudeMirrorsForTeamAgentFn = func(ctx context.Context, project, ownerID, storedKey string) {
		reconcileCalls++
		assertCrewTeamWorkspaceUnlocked(t, project, "reconcileClaudeMirrorsForTeamAgent")
		origReconcile(ctx, project, ownerID, storedKey)
	}
	purgeExpiredHeldPairSendsFn = func(project, id, notice string) int {
		purgeCalls++
		assertCrewTeamWorkspaceUnlocked(t, project, "purgeExpiredHeldPairSends")
		return origPurge(project, id, notice)
	}
	noteCrewTeamAgentChangedFn = func(project, person, storedKey string) {
		noteCalls++
		assertCrewTeamWorkspaceUnlocked(t, project, "noteCrewTeamAgentChanged")
		origNote(project, person, storedKey)
	}

	// 1) applyCrewTeamPairTimer("end") releases workspace lock before purge & notice.
	seedTeam(base.Add(30 * time.Minute).Format(time.RFC3339))
	if err := applyCrewTeamPairTimer(context.Background(), projectID, "owner", agentID, crewPairTimerEnd); err != nil {
		t.Fatalf("applyCrewTeamPairTimer(end): %v", err)
	}
	if purgeCalls != 1 || noteCalls != 1 {
		t.Fatalf("end_session post-save hooks = purge:%d note:%d, want 1/1", purgeCalls, noteCalls)
	}

	// 2) applyCrewTeamPairTimer("none") on an already-expired pair releases workspace lock before purge.
	seedTeam(base.Add(-5 * time.Minute).Format(time.RFC3339))
	if err := applyCrewTeamPairTimer(context.Background(), projectID, "owner", agentID, crewPairTimerNone); err != nil {
		t.Fatalf("applyCrewTeamPairTimer(none expired): %v", err)
	}
	if purgeCalls != 2 {
		t.Fatalf("clear_timer expired purgeCalls = %d, want 2", purgeCalls)
	}

	// 3) expireCrewTeamPairsForProject releases workspace lock before mirror teardown, purge & notice.
	seedTeam(base.Add(10 * time.Minute).Format(time.RFC3339))
	clock.Set(base.Add(15 * time.Minute))
	if n := expireCrewTeamPairsForProject(context.Background(), projectID, clock.Get()); n != 1 {
		t.Fatalf("expireCrewTeamPairsForProject = %d, want 1", n)
	}
	if reconcileCalls != 1 || purgeCalls != 3 || noteCalls != 2 {
		t.Fatalf("sweep post-save hooks = reconcile:%d purge:%d note:%d, want 1/3/2", reconcileCalls, purgeCalls, noteCalls)
	}
}
