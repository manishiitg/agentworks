package server

import (
	"fmt"
	"testing"
	"time"
)

func TestPlaceClaudeSessionTargetSSHDisambiguation(t *testing.T) {
	now := time.Now().UTC()
	macProj := claudePlaceProject{
		ID:     "proj-mac-app",
		Folder: "/workspace/app",
		Repo:   "github.com/example/shared-repo",
	}
	sshProjSameRepo := claudePlaceProject{
		ID:           "proj-ssh-app",
		Folder:       "/workspace/app",
		Repo:         "github.com/example/shared-repo",
		ConnectionID: "ssh-gpu",
		MachineName:  "gpu-box",
	}
	sshProjOtherDir := claudePlaceProject{
		ID:           "proj-ssh-api",
		Folder:       "/home/dev/work/api-service",
		Repo:         "github.com/example/api-service",
		ConnectionID: "ssh-gpu",
		MachineName:  "gpu-box",
	}
	sshProjDifferentRepo := claudePlaceProject{
		ID:           "proj-ssh-other",
		Folder:       "/workspace/app",
		Repo:         "github.com/example/gpu-app",
		ConnectionID: "ssh-gpu",
		MachineName:  "gpu-box",
	}

	// 1. Unique SSH folder matches SSH machine project directly.
	got, reason := placeClaudeSessionTarget("owner", claudeSessionRow{
		SessionID: "session_ssh_1",
		UpdatedAt: now,
		Dir:       "/home/dev/work/api-service/cmd",
	}, []claudePlaceProject{macProj, sshProjOtherDir})
	if got.ID != "proj-ssh-api" || got.ConnectionID != "ssh-gpu" || reason != "folder" {
		t.Fatalf("unique SSH folder = (%+v, %q), want proj-ssh-api on ssh-gpu (folder)", got, reason)
	}

	// 2. Same path on Mac and SSH machine with same repo and no host hint must not guess.
	got, reason = placeClaudeSessionTarget("owner", claudeSessionRow{
		SessionID: "session_ambig",
		UpdatedAt: now,
		Dir:       "/workspace/app",
		Repo:      "github.com/example/shared-repo",
	}, []claudePlaceProject{macProj, sshProjSameRepo})
	if got.ID != claudeSessionsFromClaudeCode || reason != "folder_ambiguous" {
		t.Fatalf("ambiguous cross-machine folder = (%+v, %q), want from_claude_code (folder_ambiguous)", got, reason)
	}

	// 3. Same path disambiguated by on-machine session ID host hint picks SSH project.
	got, reason = placeClaudeSessionTarget("owner", claudeSessionRow{
		SessionID:        "session_disambig_host",
		UpdatedAt:        now,
		Dir:              "/workspace/app",
		Repo:             "github.com/example/shared-repo",
		HostConnectionID: "ssh-gpu",
	}, []claudePlaceProject{macProj, sshProjSameRepo})
	if got.ID != "proj-ssh-app" || got.ConnectionID != "ssh-gpu" || reason != "folder" {
		t.Fatalf("host-disambiguated folder = (%+v, %q), want proj-ssh-app on ssh-gpu", got, reason)
	}

	// 4. Same path across Mac and SSH machine with distinct repos disambiguates by repo.
	got, reason = placeClaudeSessionTarget("owner", claudeSessionRow{
		SessionID: "session_disambig_repo",
		UpdatedAt: now,
		Dir:       "/workspace/app",
		Repo:      "git@github.com:example/gpu-app.git",
	}, []claudePlaceProject{macProj, sshProjDifferentRepo})
	if got.ID != "proj-ssh-other" || got.ConnectionID != "ssh-gpu" || reason != "folder" {
		t.Fatalf("repo-disambiguated folder = (%+v, %q), want proj-ssh-other on ssh-gpu", got, reason)
	}

	// 5. Never cross-match by basename alone.
	got, reason = placeClaudeSessionTarget("owner", claudeSessionRow{
		SessionID: "session_basename_only",
		UpdatedAt: now,
		Dir:       "/Users/alex/projects/api-service",
	}, []claudePlaceProject{sshProjOtherDir})
	if got.ID != claudeSessionsFromClaudeCode || reason != "no_match" {
		t.Fatalf("basename-only folder = (%+v, %q), want from_claude_code (no_match)", got, reason)
	}
}

func TestBuildMachineChatsScanGroupingAndCaps(t *testing.T) {
	existing := []machineExistingProject{
		{ID: "proj-api", Name: "api-service", Folder: "/home/dev/work/api-service", Repo: "example/api-service"},
	}
	byFolder := map[string]machineExistingProject{
		"/home/dev/work/api-service": existing[0],
	}
	importedByFolder := map[string]map[string]bool{
		"/home/dev/work/api-service": {"chat-imported-1": true},
	}

	sessions := []localProjectNativeSession{
		{ID: "chat-imported-1", Provider: "claude-code", Title: "Already in AgentWorks", UpdatedAt: "2026-12-17T10:00:00Z", Folder: "/home/dev/work/api-service"},
		{ID: "chat-new-api", Provider: "claude-code", Title: "Fix retry race", UpdatedAt: "2026-12-17T09:00:00Z", Folder: "/home/dev/work/api-service"},
		{ID: "chat-new-ml", Provider: "codex-cli", Title: "Eval batch OOM", UpdatedAt: "2026-12-17T11:00:00Z", Folder: "/home/dev/work/ml-trainer"},
	}
	resp, byPath := buildMachineChatsScan(existing, byFolder, importedByFolder, sessions, map[string]string{"native-1": "/home/dev/work/api-service"}, 14)

	if resp.TotalChats != 2 || resp.AlreadyImported != 1 || resp.Truncated {
		t.Fatalf("unexpected totals: total=%d already=%d truncated=%t", resp.TotalChats, resp.AlreadyImported, resp.Truncated)
	}
	if len(resp.Folders) != 2 {
		t.Fatalf("folders = %d, want 2", len(resp.Folders))
	}
	// Existing project folder sorts before new folders even when new folder is newer.
	if !resp.Folders[0].ExistingProject || resp.Folders[0].ProjectID != "proj-api" || resp.Folders[0].AlreadyImported != 1 || len(resp.Folders[0].Chats) != 1 {
		t.Fatalf("first folder = %+v, want existing proj-api with 1 unimported and 1 already_imported", resp.Folders[0])
	}
	if resp.Folders[1].ExistingProject || resp.Folders[1].Name != "ml-trainer" || len(byPath["/home/dev/work/ml-trainer"]) != 1 {
		t.Fatalf("second folder = %+v, want new folder ml-trainer", resp.Folders[1])
	}

	// Verify 20-folder / 50-chat caps set Truncated=true.
	many := make([]localProjectNativeSession, 0, 60)
	for i := 0; i < 25; i++ {
		folder := fmt.Sprintf("/home/dev/work/proj-%02d", i)
		for j := 0; j < 3; j++ {
			many = append(many, localProjectNativeSession{
				ID:        fmt.Sprintf("s-%02d-%d", i, j),
				Provider:  "claude-code",
				Title:     "Chat",
				UpdatedAt: "2026-12-17T10:00:00Z",
				Folder:    folder,
			})
		}
	}
	capped, _ := buildMachineChatsScan(nil, map[string]machineExistingProject{}, map[string]map[string]bool{}, many, nil, 14)
	if !capped.Truncated || len(capped.Folders) > machineChatsMaxFolders || capped.TotalChats > machineChatsMaxChats {
		t.Fatalf("cap failed: folders=%d chats=%d truncated=%t", len(capped.Folders), capped.TotalChats, capped.Truncated)
	}
}

func TestRCSSHExternalConversationAndSideChats(t *testing.T) {
	t.Setenv("MULTI_USER_MODE", "false")
	t.Setenv("LOCAL_MODE", "true")
	owner := GetDefaultUserID()
	mgr := newRCDiscoveryManager(nil)

	entry := &rcLinkEntry{
		accountID:       "global:claude-code",
		claudeSessionID: "session_ssh_live",
		matchedBy:       rcMatchedByManual,
		isExternal:      true,
		projectID:       "proj-ssh-api",
		connectionID:    "ssh-gpu",
		machineName:     "gpu-box",
		workspacePath:   "Crew/rc-ssh/ssh-gpu/proj-ssh-api",
		conversationKey: "proj-ssh-api:side:rc-1234",
		tab:             "rc-1234",
		awSessionID:     "aw-sess-ssh-1",
		title:           "Fix billing retry race",
	}
	mgr.links["global:claude-code\x00session_ssh_live"] = entry
	mgr.byConvKey[entry.conversationKey] = entry
	mgr.byAW[entry.awSessionID] = entry

	rec, ok := mgr.resolveSSHExternalConversation(owner, entry.conversationKey)
	if !ok || rec.SessionID != "aw-sess-ssh-1" || rec.ResourceID != "proj-ssh-api" {
		t.Fatalf("resolveSSHExternalConversation(owner) = (%+v, %t), want aw-sess-ssh-1", rec, ok)
	}
	if _, ok := mgr.resolveSSHExternalConversation("other-user", entry.conversationKey); ok {
		t.Fatalf("expected non-owner resolveSSHExternalConversation to be refused")
	}

	chats := mgr.sshProjectSideChats(owner, "proj-ssh-api", "ssh-gpu")
	if len(chats) != 1 || chats[0].SessionID != "aw-sess-ssh-1" || chats[0].Source != rcSourceClaudeCode || chats[0].Provider != "claude-code" || !chats[0].CanWrite {
		t.Fatalf("sshProjectSideChats = %+v, want 1 live claude_code tab", chats)
	}
	if other := mgr.sshProjectSideChats(owner, "proj-ssh-api", "other-ssh"); len(other) != 0 {
		t.Fatalf("expected connection filter to exclude mismatched SSH machine, got %d", len(other))
	}
}
