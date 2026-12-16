package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	"github.com/manishiitg/mcpagent/toolguard"
	"github.com/mark3labs/mcp-go/mcp"
)

// Protects #7215 PR 2 backend read-only/privacy enforcement:
// teammate BTW turns refuse 100% of tool calls (read or write, MCP, custom, and virtual)
// through the process-wide serverToolGuard, never relying on prompt or PlanMode alone.
func TestTeammateBtwToolGuardRefusesAllTools(t *testing.T) {
	session := "btw-session-guard-test"
	release := markTeammateBtwTurn(session)
	defer release()

	readOnlyTrue := true
	hint := func(ro *bool) func(context.Context) (mcp.ToolAnnotation, bool, error) {
		return func(context.Context) (mcp.ToolAnnotation, bool, error) {
			return mcp.ToolAnnotation{ReadOnlyHint: ro}, true, nil
		}
	}

	cases := []struct {
		name string
		call toolguard.Call
	}{
		{"read-only MCP tool", toolguard.Call{SessionID: session, Kind: toolguard.KindMCP, Server: "github", Tool: "list_issues", Annotations: hint(&readOnlyTrue)}},
		{"write MCP tool", toolguard.Call{SessionID: session, Kind: toolguard.KindMCP, Server: "github", Tool: "create_issue"}},
		{"custom chat_history_read", toolguard.Call{SessionID: session, Kind: toolguard.KindCustom, Tool: "chat_history_read"}},
		{"custom agent_status", toolguard.Call{SessionID: session, Kind: toolguard.KindCustom, Tool: "agent_status"}},
		{"custom messages send", toolguard.Call{SessionID: session, Kind: toolguard.KindCustom, Tool: "messages", Args: map[string]any{"action": "send", "target": "agent:owner/a"}}},
		{"virtual call_tool read", toolguard.Call{SessionID: session, Kind: toolguard.KindVirtual, Tool: "call_tool", Args: map[string]any{"tool_name": "workspace", "arguments": map[string]any{"action": "read"}}}},
		{"virtual-tool scoped session", toolguard.Call{SessionID: session + ":vt:trace-1", Kind: toolguard.KindCustom, Tool: "search_tools"}},
	}
	for _, tc := range cases {
		dec := serverToolGuard(context.Background(), tc.call)
		if !dec.Stub || !dec.IsError {
			t.Fatalf("%s: expected teammate BTW tool guard to refuse call, got %+v", tc.name, dec)
		}
		if !strings.Contains(dec.Result, "strictly read-only") {
			t.Fatalf("%s: unexpected refusal text: %q", tc.name, dec.Result)
		}
	}

	// Unrelated session is unaffected.
	if dec := serverToolGuard(context.Background(), toolguard.Call{SessionID: "other-session", Kind: toolguard.KindCustom, Tool: "chat_history_read"}); dec.Stub {
		t.Fatalf("unrelated session should not be refused, got %+v", dec)
	}

	// Releasing the guard restores normal behavior.
	release()
	if dec := serverToolGuard(context.Background(), toolguard.Call{SessionID: session, Kind: toolguard.KindCustom, Tool: "chat_history_read"}); dec.Stub {
		t.Fatalf("session after release should not be refused, got %+v", dec)
	}
}

// Protects #7215 PR 2 admission, privacy, and recheck-before-delivery rules:
//   - Whole-chat shared server agent succeeds, returning source="side_reply", answered_at, asked_by, owner_guidance.
//   - Summaries-only shared agent is refused (no full-history fork; points to team_sync search).
//   - Private and Only-me agents are refused.
//   - Non-members are refused.
//   - Access revoked/downgraded while the BTW runs withholds delivery.
func TestTeammateBtwAdmissionAndPrivacyBoundaries(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"u-priya","username":"priya","role":"member","products":["work"]},
		{"id":"u-charlie","username":"charlie","role":"member","products":["work"]},
		{"id":"u-outsider","username":"outsider","role":"member","products":["work"]}
	]}`)

	const project = "proj-btw-test"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project, Users: []string{"u-priya", "u-charlie"}}); err != nil {
		t.Fatal(err)
	}

	const (
		idWhole      = "team-agent-11111111-1111-4111-8111-111111111111"
		idSum        = "team-agent-22222222-2222-4222-8222-222222222222"
		idPrivate    = "team-agent-33333333-3333-4333-8333-333333333333"
		idOnlyMe     = "team-agent-44444444-4444-4444-8444-444444444444"
		idSharedOnly = "team-agent-55555555-5555-4555-8555-555555555555"
		idChosen     = "team-agent-66666666-6666-4666-8666-666666666666"
	)
	team := crewTeam{
		RegistryVersion: 1,
		On:              true,
		ProjectID:       project,
		Name:            "Core Team",
		OwnerID:         "owner",
		People:          []crewTeamPerson{{UserID: "u-priya"}, {UserID: "u-charlie"}},
		Agents: map[string]crewTeamRegisteredAgent{
			idWhole: {
				ID: idWhole, OwnerID: "owner", Name: "Backend", Tab: "tab-whole",
				ChatKey: project + codeChatSideMarker + "tab-whole", Place: "online", InTeam: true, Purpose: "Backend status",
				Rule: crewTeamAgentRule{WhenOthersAsk: "Share status only, never credentials.", WhenAsks: map[string]string{"u-priya": "Include release ID."}},
			},
			idSum: { // #7509: a Team agent with no purpose line is readable and askable
				ID: idSum, OwnerID: "owner", Name: "NoPurpose", Tab: "tab-sum",
				ChatKey: project + codeChatSideMarker + "tab-sum", Place: "online", InTeam: true,
				Rule: crewTeamAgentRule{},
			},
			idPrivate: {
				ID: idPrivate, OwnerID: "owner", Name: "SecretAgent", Tab: "tab-priv", Purpose: "Secret work",
				ChatKey: project + codeChatSideMarker + "tab-priv", Place: "online", InTeam: false,
				Rule: crewTeamAgentRule{},
			},
			idOnlyMe: {
				ID: idOnlyMe, OwnerID: "owner", Name: "OnlyMeAgent", Tab: "tab-onlyme",
				ChatKey: project + codeChatSideMarker + "tab-onlyme", Place: "online", InTeam: false,
				Rule: crewTeamAgentRule{},
			},
			idSharedOnly: { // #8444: Shared with Team (askable), Pair Only me (not readable via BTW)
				ID: idSharedOnly, OwnerID: "owner", Name: "SharedOnly", Tab: "tab-shared-only",
				ChatKey: project + codeChatSideMarker + "tab-shared-only", Place: "online", InTeam: false, Shared: true, Purpose: "Ask only",
			},
			idChosen: { // #8444: Paired with chosen teammate + Shared with Team
				ID: idChosen, OwnerID: "owner", Name: "ChosenPair", Tab: "tab-chosen",
				ChatKey: project + codeChatSideMarker + "tab-chosen", Place: "online", InTeam: false, People: []string{"u-priya"}, Shared: true, Purpose: "Chosen pair",
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	api := f.api
	ownerCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "owner"})
	priyaCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "u-priya"})
	charlieCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "u-charlie"})
	outsiderCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "u-outsider"})

	hookCalls := 0
	var gotGuidance, gotAsker string
	prevHook := teammateBtwExecHook
	teammateBtwExecHook = func(_ context.Context, ownerID, projectID, tab, question, askerID, askerName, ownerGuidance string) (btwQuestion, error) {
		hookCalls++
		gotGuidance = ownerGuidance
		gotAsker = askerID
		return btwQuestion{
			ConversationKey: projectID + codeChatSideMarker + btwChatPrefix + "copy1",
			SessionID:       "btw-sess-1",
			Question:        question,
			Status:          "done",
			Answer:          "PR #42 was merged at 10:15.",
			AskedAt:         time.Now().UTC(),
			AskedBy:         askerID,
			AskedByName:     askerName,
		}, nil
	}
	t.Cleanup(func() { teammateBtwExecHook = prevHook })

	// 1. Happy path: Whole-chat shared agent.
	wholeAddr := crewTeamAgentAddress(project, idWhole)
	out, err := api.crewTeamBtw(priyaCtx, "u-priya", wholeAddr, map[string]any{"question": "Did PR #42 merge?"})
	if err != nil {
		t.Fatalf("whole-chat BTW failed: %v", err)
	}
	if hookCalls != 1 {
		t.Fatalf("expected 1 hook call, got %d", hookCalls)
	}
	if out["source"] != "side_reply" || out["evidence_mode"] != "side_reply" || out["answer"] != "PR #42 was merged at 10:15." {
		t.Fatalf("unexpected BTW output: %#v", out)
	}
	if out["answered_at"] == "" || out["asked_by"] != "u-priya" || gotAsker != "u-priya" {
		t.Fatalf("missing provenance fields: %#v", out)
	}
	if !strings.Contains(gotGuidance, "Share status only, never credentials.") || !strings.Contains(gotGuidance, "Include release ID.") {
		t.Fatalf("missing owner_guidance / per-asker rule: %q out=%#v", gotGuidance, out)
	}

	// #7707: eligible agents need no purpose for a side question.
	if _, _, _, err := admitTeammateBtw(priyaCtx, "u-priya", crewTeamAgentAddress(project, idSum)); err != nil {
		t.Fatal(err)
	}
	// #8444: Share-only (Pair=OnlyMe) refuses teammates but allows owner; Chosen+Share allows chosen teammate and refuses unchosen.
	sharedOnlyAddr := crewTeamAgentAddress(project, idSharedOnly)
	if _, err := api.crewTeamBtw(priyaCtx, "u-priya", sharedOnlyAddr, map[string]any{"question": "Status?"}); err == nil || crewTeamBtwStatus(err) != http.StatusForbidden {
		t.Fatalf("shared-only: expected 403 refusal for teammate, got %v", err)
	}
	if _, _, _, err := admitTeammateBtw(ownerCtx, "owner", sharedOnlyAddr); err != nil {
		t.Fatalf("shared-only: owner should keep own access, got %v", err)
	}
	chosenAddr := crewTeamAgentAddress(project, idChosen)
	if _, _, _, err := admitTeammateBtw(priyaCtx, "u-priya", chosenAddr); err != nil {
		t.Fatalf("chosen teammate should be admitted for BTW, got %v", err)
	}
	if _, err := api.crewTeamBtw(charlieCtx, "u-charlie", chosenAddr, map[string]any{"question": "Status?"}); err == nil || crewTeamBtwStatus(err) != http.StatusForbidden {
		t.Fatalf("unchosen teammate on chosen+shared agent: expected 403 refusal, got %v", err)
	}
	// 3. Private, Only-me, and UI View/Pair-only: refused without running BTW.
	for _, id := range []string{idPrivate, idOnlyMe} {
		addr := crewTeamAgentAddress(project, id)
		if _, err := api.crewTeamBtw(priyaCtx, "u-priya", addr, map[string]any{"question": "Status?"}); err == nil || crewTeamBtwStatus(err) != http.StatusForbidden {
			t.Fatalf("%s: expected 403 refusal, got %v", id, err)
		}
	}

	// 4. Outsider (non-member): refused.
	if _, err := api.crewTeamBtw(outsiderCtx, "u-outsider", wholeAddr, map[string]any{"question": "Status?"}); err == nil || crewTeamBtwStatus(err) != http.StatusForbidden {
		t.Fatalf("outsider: expected 403 refusal, got %v", err)
	}
	if hookCalls != 1 {
		t.Fatalf("refused cases must never execute BTW; hookCalls=%d", hookCalls)
	}

	// 5. Downgraded from Whole Team to Share-only (Pair=OnlyMe) while BTW runs: answer is withheld before delivery!
	teammateBtwExecHook = func(_ context.Context, ownerID, projectID, tab, question, askerID, askerName, ownerGuidance string) (btwQuestion, error) {
		updated := team
		ag := updated.Agents[idWhole]
		ag.InTeam = false
		ag.Shared = true
		updated.Agents[idWhole] = ag
		if err := writeCrewTeamAgentFixture(updated); err != nil {
			t.Fatal(err)
		}
		return btwQuestion{Status: "done", Answer: "Sensitive answer that must be withheld"}, nil
	}
	res, err := api.crewTeamBtw(priyaCtx, "u-priya", wholeAddr, map[string]any{"question": "Check again"})
	if err == nil || crewTeamBtwStatus(err) != http.StatusForbidden || res != nil {
		t.Fatalf("expected 403 refusal after mid-flight downgrade, got res=%#v err=%v", res, err)
	}
}

// Protects #7215 PR 2 offline Mac rule:
// when a Whole-chat Mac agent's Mac is offline, teammate BTW returns an explicit 503 offline refusal
// and NEVER silently escalates to an interrupting live ask.
func TestTeammateBtwMacOfflineRefusesWithoutEscalation(t *testing.T) {
	f, _ := newExternalCrewCommandFixture(t)
	withMemoryUserDirectory(t, `{"users":[
		{"id":"owner","username":"owner","role":"member","products":["work"]},
		{"id":"u-priya","username":"priya","role":"member","products":["work"]}
	]}`)

	const project = "proj-btw-mac-offline"
	if err := defaultProjectOwners().Register(projectOwnerRecord{Product: "work", Folder: project, OwnerID: "owner", ProjectID: project}); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync(project, crewroot.SyncBinding{
		Mode:          "relay",
		Side:          "server",
		Editing:       "local",
		PairID:        "offline-mac-pair",
		PeerProjectID: "mac-local-proj",
	}); err != nil {
		t.Fatal(err)
	}
	const idMacWhole = "team-agent-66666666-6666-4666-8666-666666666666"
	team := crewTeam{
		RegistryVersion: 1,
		On:              true,
		ProjectID:       project,
		Name:            "Mac Team",
		OwnerID:         "owner",
		People:          []crewTeamPerson{{UserID: "u-priya"}},
		Agents: map[string]crewTeamRegisteredAgent{
			idMacWhole: {
				ID: idMacWhole, OwnerID: "owner", Name: "MacBuilder", Tab: "tab-mac",
				ChatKey: project + codeChatSideMarker + "tab-mac", Place: "mac", InTeam: true, Purpose: "Mac builds",
				Rule: crewTeamAgentRule{},
			},
		},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}

	api := f.api
	priyaCtx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "u-priya"})
	addr := crewTeamAgentAddress(project, idMacWhole)

	res, err := api.crewTeamBtw(priyaCtx, "u-priya", addr, map[string]any{"question": "Are tests green?"})
	if err == nil || res != nil {
		t.Fatalf("expected offline refusal, got res=%#v err=%v", res, err)
	}
	if crewTeamBtwStatus(err) != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 offline status, got %d (%v)", crewTeamBtwStatus(err), err)
	}
	if !strings.Contains(err.Error(), "offline") || !strings.Contains(err.Error(), "no live ask was sent") {
		t.Fatalf("expected explicit offline refusal with no-escalation note, got %q", err.Error())
	}
}

// Protects #7215 PR 2 owner visibility:
// hidden teammate BTW copies preserve AskedBy and AskedByName in btwQuestionState so the owner sees who asked.
func TestBtwQuestionIncludesAskedByForOwnerVisibility(t *testing.T) {
	api := &StreamingAPI{}
	tab := crewOwnerChat{
		OwnerID: "owner",
		Record: ProductConversationRecord{
			ConversationKey: "proj:chat:btw-123",
			SessionID:       "sess-btw-123",
			Provider:        "anthropic",
			ModelID:         "claude-sonnet",
		},
		Identity: ProductAgentIdentity{
			Name:        "btw: Did PR #42 merge?",
			ForkedFrom:  "proj:chat:tab-whole",
			AskedBy:     "u-priya",
			AskedByName: "Priya",
		},
	}
	item := api.btwQuestionState(context.Background(), tab, "btw")
	if item.AskedBy != "u-priya" || item.AskedByName != "Priya" {
		t.Fatalf("expected owner-visible asked_by metadata, got %+v", item)
	}
}
