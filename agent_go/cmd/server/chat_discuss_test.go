package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiscussHiddenCopyAndAnonymizedPrompts(t *testing.T) {
	key := "proj" + codeChatSideMarker + discussChatPrefix + "disc-1234-p1-abcd"
	if !isDiscussConversationKey(key) || !hiddenFromTabStrip(key) {
		t.Fatalf("a discussion copy must be hidden from the tab strip: %q", key)
	}
	if isBtwConversationKey(key) || isReviewConversationKey(key) {
		t.Fatal("a discussion copy has its own prefix, distinct from btw and review copies")
	}

	// Debate Round 2 prompt must anonymize peers as Proposal A/B without leaking peer model/provider names.
	panelists := []discussPanelist{
		{
			ID: "p1", Alias: "Proposal A", Label: "Claude Opus", Engine: "claude-code", Provider: "claude-code",
			Rounds: []discussRoundEntry{{Round: 1, Answer: "Use unique index on payment_op_id."}},
		},
		{
			ID: "p2", Alias: "Proposal B", Label: "Codex GPT", Engine: "codex-cli", Provider: "codex-cli",
			Rounds: []discussRoundEntry{{Round: 1, Answer: "Add a short Redis lock around webhook retries."}},
		},
	}
	prompt := discussFollowupPrompt(discussModeDebate, 2, "Fix double charges", "p1", panelists, []discussSteeringNote{{Round: 1, Text: "Do not add latency to checkout"}})
	if !strings.Contains(prompt, "### Proposal B") || !strings.Contains(prompt, "Do not add latency to checkout") {
		t.Fatalf("debate followup prompt missing peer proposal or steering note: %s", prompt)
	}
	if strings.Contains(prompt, "Codex GPT") || strings.Contains(prompt, "codex-cli") {
		t.Fatalf("debate followup prompt leaked peer model/provider identity: %s", prompt)
	}

	// Status parser extracts stance/resolved/split and strips the fenced block cleanly.
	raw := "Agree on unique constraints; keep outbox as follow-up.\n```discuss-status\n{\"stance\":\"Converged\",\"resolved\":true,\"remaining_split\":\"\"}\n```"
	clean, stance, resolved, split := parseDiscussStatus(raw)
	if clean != "Agree on unique constraints; keep outbox as follow-up." || stance != "Converged" || resolved == nil || !*resolved || split != "" {
		t.Fatalf("parseDiscussStatus unexpected: clean=%q stance=%q resolved=%v split=%q", clean, stance, resolved, split)
	}

	// Adaptive early-stop: stops early after Round 2 when all active panelists resolved and no new steering arrived.
	yes := true
	d := &chatDiscussion{
		Mode:      discussModeDebate,
		MaxRounds: 3,
		Panelists: []discussPanelist{
			{ID: "p1", Status: "done", Rounds: []discussRoundEntry{{Round: 2, Answer: "ok", Resolved: &yes}}},
			{ID: "p2", Status: "done", Rounds: []discussRoundEntry{{Round: 2, Answer: "ok", Resolved: &yes}}},
		},
	}
	if stop, reason := shouldStopEarlyAfterRound(d, 2, 0); !stop || reason != "resolved_early" {
		t.Fatalf("expected early stop after converged round 2, got stop=%v reason=%q", stop, reason)
	}
	// Steering added during Round 2 prevents early stop so Round 3 applies the new constraint.
	d.SteeringNotes = []discussSteeringNote{{Round: 2, Text: "Keep single transaction"}}
	if stop, _ := shouldStopEarlyAfterRound(d, 2, 0); stop {
		t.Fatal("new steering note during round 2 must prevent early stop")
	}

	// Synthesis parser parses structured JSON and preserves minority view.
	synthRaw := "```discuss-synthesis\n{\"headline\":\"Use dual unique keys\",\"recommendation\":\"Enforce unique constraints in Postgres.\",\"agreed\":[\"Skip Redis locks\"],\"minority_view\":\"One model wants a receipt outbox now.\",\"next_action\":\"Implement unique keys\"}\n```"
	synth := parseDiscussSynthesis(synthRaw, d)
	if synth.Headline != "Use dual unique keys" || synth.MinorityView == "" || len(synth.Agreed) != 1 {
		t.Fatalf("unexpected parsed synthesis: %+v", synth)
	}

	// Review mode stops early after Round 1 if all active reviewers report clean, else runs Round 2 cross-check.
	no := false
	reviewClean := &chatDiscussion{
		Mode:      discussModeReview,
		MaxRounds: 2,
		Panelists: []discussPanelist{
			{ID: "p1", Status: "done", Rounds: []discussRoundEntry{{Round: 1, Answer: "Looks solid", Resolved: &yes}}},
			{ID: "p2", Status: "done", Rounds: []discussRoundEntry{{Round: 1, Answer: "No blockers", Resolved: &yes}}},
		},
	}
	if stop, reason := shouldStopEarlyAfterRound(reviewClean, 1, 0); !stop || reason != "clean_review" {
		t.Fatalf("expected clean_review early stop after round 1, got stop=%v reason=%q", stop, reason)
	}
	reviewClean.Panelists[1].Rounds[0].Resolved = &no
	if stop, _ := shouldStopEarlyAfterRound(reviewClean, 1, 0); stop {
		t.Fatal("review with flagged issues must proceed to round 2 cross-check")
	}

	// Auto-topic Round 1 prompts instruct panelists to read the chat history above directly.
	autoDebate := discussRound1Prompt(discussModeDebate, defaultDiscussQuestion(discussModeDebate), "", "", "", true)
	if !strings.Contains(autoDebate, "conversation above") || strings.Contains(autoDebate, "Problem:\n") {
		t.Fatalf("expected auto-topic debate prompt to rely on chat history, got: %s", autoDebate)
	}
	autoSolve := discussRound1Prompt(discussModeSolveTogether, defaultDiscussQuestion(discussModeSolveTogether), "Trace & investigate", "", "", true)
	if !strings.Contains(autoSolve, "conversation above") || !strings.Contains(autoSolve, "Trace & investigate") {
		t.Fatalf("expected auto-topic solve prompt to keep assigned track and rely on chat history, got: %s", autoSolve)
	}
}

func TestDiscussHTTPValidationAndOwnerAccess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SUPPORTED_LLM_PROVIDERS", "claude-code")
	f, _ := newExternalCrewCommandFixture(t)

	ownerCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "owner"})
	profile, err := f.api.agentProfiles.Resolve("work", 0, "owner")
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := resolveConversationBindingForUser(ownerCtx, "owner", profile, "team:chat:source")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := defaultProductConversationRegistryStore().resolveOrCreate(ownerCtx, "owner", profile, binding, "")
	if err != nil {
		t.Fatal(err)
	}
	if private, ok := resolveLocalWorkflowDir(parent.WorkspacePath); ok {
		historyFile := filepath.Join(private, "builder", "conversation", time.Now().Format("2006-01-02"), chatHistoryConversationFileName(parent.SessionID))
		if err := os.MkdirAll(filepath.Dir(historyFile), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(historyFile, []byte(`{"session_id":"`+parent.SessionID+`","conversation_history":[{"Role":"human","Parts":[{"Text":"Fix retries"}]}]}`), 0600); err != nil {
			t.Fatal(err)
		}
	}

	ownerReq := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ownerCtx)
	vars := map[string]string{"id": "work"}

	// A stale client must not launch the old panel or a regular discussion.
	for _, name := range []string{"grill-me", "simplify"} {
		status, body := scheduleHandler(ownerReq, f.api.handleChatDiscussions, http.MethodPost, "/api/agent-profiles/work/conversation/discuss", vars, nil, map[string]any{
			"conversation_key": parent.ConversationKey, "plugin": name, "question": "A draft", "models": []map[string]any{{"engine": "codex-cli", "connection_id": "sample"}},
		})
		if status != 400 || !strings.Contains(string(body), "invalid_panel") {
			t.Fatalf("retired panel %s: %d %s", name, status, body)
		}
	}
	// 1. Refuse invalid mode.
	status, body := scheduleHandler(ownerReq, f.api.handleChatDiscussions, http.MethodPost, "/api/agent-profiles/work/conversation/discuss", vars, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"mode":             "unknown_mode",
		"question":         "Fix double charges",
		"models":           []map[string]any{{"engine": "claude-code"}, {"engine": "claude-code"}},
	})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "invalid_mode") {
		t.Fatalf("expected 400 invalid_mode, got %d %s", status, body)
	}

	// 2. Refuse fewer than 2 models.
	status, body = scheduleHandler(ownerReq, f.api.handleChatDiscussions, http.MethodPost, "/api/agent-profiles/work/conversation/discuss", vars, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"mode":             "debate",
		"question":         "Fix double charges",
		"models":           []map[string]any{{"engine": "claude-code"}},
	})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "invalid_models") {
		t.Fatalf("expected 400 invalid_models for 1 model, got %d %s", status, body)
	}

	// 3. Refuse unknown engine with 422 model_unavailable — also proves empty question is allowed in debate/solve_together when chat has history.
	status, body = scheduleHandler(ownerReq, f.api.handleChatDiscussions, http.MethodPost, "/api/agent-profiles/work/conversation/discuss", vars, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"mode":             "solve_together",
		"question":         "",
		"models":           []map[string]any{{"engine": "nonexistent-engine"}, {"engine": "claude-code"}},
	})
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "model_unavailable") {
		t.Fatalf("expected 422 model_unavailable (empty question allowed), got %d %s", status, body)
	}

	// 4. Seed a discussion and verify steer, stop, round-cap refusal, list, and delete work for owner while refusing non-owner mutations.
	seeded := &chatDiscussion{
		ID:                    "disc-test-1",
		SourceConversationKey: parent.ConversationKey,
		SourceSessionID:       parent.SessionID,
		ProjectID:             crewResourceProjectID(parent.ConversationKey),
		WorkspacePath:         parent.WorkspacePath,
		OwnerID:               "owner",
		Mode:                  discussModeDebate,
		Question:              "Fix double charges",
		MaxRounds:             3,
		CurrentRound:          4,
		PhaseLabel:            "Complete",
		Status:                "done",
		Panelists:             []discussPanelist{{ID: "p1", Label: "Claude", Status: "done"}, {ID: "p2", Label: "Codex", Status: "done"}},
		CreatedAt:             time.Now().UTC(),
		UpdatedAt:             time.Now().UTC(),
	}
	defaultDiscussStore.put(seeded)
	defer defaultDiscussStore.remove(seeded.ID)

	// Steer succeeds for owner.
	status, body = scheduleHandler(ownerReq, f.api.handleChatDiscussionAction, http.MethodPost, "/api/agent-profiles/work/conversation/discuss/disc-test-1/steer",
		map[string]string{"id": "work", "discussion_id": seeded.ID, "action": "steer"}, nil, map[string]any{"text": "Keep checkout latency flat"})
	if status != http.StatusOK || !strings.Contains(string(body), "Keep checkout latency flat") {
		t.Fatalf("expected 200 steer, got %d %s", status, body)
	}

	// Next-round refuses when already at hard cap (4 rounds).
	status, body = scheduleHandler(ownerReq, f.api.handleChatDiscussionAction, http.MethodPost, "/api/agent-profiles/work/conversation/discuss/disc-test-1/next-round",
		map[string]string{"id": "work", "discussion_id": seeded.ID, "action": "next-round"}, nil, map[string]any{})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "round_cap_reached") {
		t.Fatalf("expected 400 round_cap_reached, got %d %s", status, body)
	}

	// List returns seeded discussion with can_start=true for owner.
	status, body = scheduleHandler(ownerReq, f.api.handleChatDiscussions, http.MethodGet, "/api/agent-profiles/work/conversation/discuss",
		vars, url.Values{"conversation_key": {parent.ConversationKey}}, nil)
	if status != http.StatusOK {
		t.Fatalf("expected 200 list, got %d %s", status, body)
	}
	var listResp struct {
		Items           []chatDiscussion        `json:"items"`
		CanStart        bool                    `json:"can_start"`
		PreferredModels []discussPreferredModel `json:"preferred_models"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil || !listResp.CanStart || len(listResp.Items) == 0 {
		t.Fatalf("unexpected list response: err=%v resp=%+v", err, listResp)
	}

	// Verify preferred_models picks the user's most-used providers and last-used model per provider (ignoring hidden copies).
	if _, err := defaultProductConversationRegistryStore().setAgentModel(ownerCtx, "owner", "work", parent.ConversationKey, "claude-code", "claude-opus-4-8", "", "", "owner"); err != nil {
		t.Fatal(err)
	}
	pref := preferredDiscussModelsForUser(ownerCtx, "owner", profile.Runtime.ProviderOptions)
	if len(pref) == 0 || pref[0].Provider != "claude-code" || pref[0].ModelID != "claude-opus-4-8" {
		t.Fatalf("expected preferred_models to pick claude-code / claude-opus-4-8, got %+v", pref)
	}

	// #7464: review list endpoint returns preferred_models (including recent review picks).
	status, body = scheduleHandler(ownerReq, f.api.handleListBtwQuestions, http.MethodGet, "/api/agent-profiles/work/conversation/btw",
		vars, url.Values{"conversation_key": {parent.ConversationKey}, "kind": {"review"}}, nil)
	if status != http.StatusOK {
		t.Fatalf("expected 200 review list, got %d %s", status, body)
	}
	var reviewListResp struct {
		PreferredModels []discussPreferredModel `json:"preferred_models"`
	}
	if err := json.Unmarshal(body, &reviewListResp); err != nil || len(reviewListResp.PreferredModels) == 0 || reviewListResp.PreferredModels[0].ModelID != "claude-opus-4-8" {
		t.Fatalf("expected review list preferred_models to include claude-opus-4-8, got err=%v resp=%+v", err, reviewListResp)
	}

	// Non-owner is refused on POST start.
	otherCtx := context.WithValue(t.Context(), UserContextKey, &UserClaims{UserID: "teammate"})
	otherReq := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(otherCtx)
	status, _ = scheduleHandler(otherReq, f.api.handleChatDiscussions, http.MethodPost, "/api/agent-profiles/work/conversation/discuss", vars, nil, map[string]any{
		"conversation_key": parent.ConversationKey,
		"mode":             "debate",
		"question":         "Fix double charges",
		"models":           []map[string]any{{"engine": "claude-code"}, {"engine": "claude-code"}},
	})
	if status != http.StatusForbidden && status != http.StatusUnprocessableEntity {
		t.Fatalf("expected non-owner start refused (403/422), got %d", status)
	}

	// Delete removes the discussion cleanly.
	status, _ = scheduleHandler(ownerReq, f.api.handleChatDiscussionItem, http.MethodDelete, "/api/agent-profiles/work/conversation/discuss/disc-test-1",
		map[string]string{"id": "work", "discussion_id": seeded.ID}, nil, nil)
	if status != http.StatusOK || defaultDiscussStore.get(seeded.ID) != nil {
		t.Fatalf("expected 200 delete and store cleared, got %d", status)
	}
}
