package server

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Online project agents (#8197, owner 15 Dec, replacing #7878's "every agent is Team"): in a Team project
// (onlineProjectSpace) each agent starts Only me and has its own Pair and Share choices; in a person's own online
// space only they are there. Shared/paired online agents run in their maker's own conversation on the project's
// company AI account and never with anyone's personal keys.

// crewServerProjectMaker says whether user works in the online project (an owner, co-owner, User or linked Team's
// person): anyone who does makes agents there.
func crewServerProjectMaker(project, user string) bool {
	if IsLocalMode() || project == "" || user == "" || !crewLivesOnServer(project) {
		return false
	}
	return crewServerProjectBuilder(project, user) || crewServerProjectHasPerson(project, user)
}

// projectAgentAudience is everyone in an online project: the owner, co-owners, Users and linked Teams' people.
func projectAgentAudience(project string) []string {
	if !crewLivesOnServer(project) {
		return nil
	}
	ids := crewCoOwnerIDs(crewProjectRootByID(project))
	if owner := ownerOfCrewProjectID(project); crewTeamAccountActive(owner) {
		ids = append(ids, owner)
	}
	return ids
}

// projectAgentBinding is a Team agent's live conversation: its maker's own chat, stored under the maker.
type projectAgentBinding struct {
	ContinuedFromMac bool
	StorageUser      string
	Session          string
	Title            string
}

// projectTeamAgentsFor are a Team project's paired agents readable by viewer (Whole Team Pair or Chosen Pair
// including viewer, plus viewer's own paired agents), each on its maker's current chat in this project.
// Private and ask-only agents are never listed. A chat key held by two makers is left out rather than guessed.
func projectTeamAgentsFor(ctx context.Context, project, viewer string) map[string]projectAgentBinding {
	rows := map[string]projectAgentBinding{}
	if onlineProjectSpace(project) != onlineSpaceTeam {
		return rows
	}
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		return rows
	}
	seen := map[string]int{}
	for _, a := range t.Agents {
		if !strings.HasPrefix(a.ChatKey, project+codeChatSideMarker) {
			continue
		}
		if a.pairedWithAnyone() {
			seen[a.ChatKey]++
		}
	}
	for key, n := range seen {
		if n > 1 {
			logOnChange("shared_agent_skip|"+project+"|"+key, "[CREW_SHARED_AGENT] event=skipped project=%q chat=%q reason=same_chat_two_makers", project, key)
			continue
		}
		if a, reg, ok := projectPairedAgentFor(ctx, t, project, key); ok && (viewer == "" || viewer == reg.OwnerID || reg.canRead(viewer)) {
			rows[key] = a
		}
	}
	return rows
}

// projectPairedAgentFor resolves one chat key of t to its paired online agent's live conversation
// (Whole Team Pair or Chosen Pair, never Private or ask-only).
func projectPairedAgentFor(ctx context.Context, t crewTeam, project, key string) (projectAgentBinding, crewTeamRegisteredAgent, bool) {
	if onlineProjectSpace(project) != onlineSpaceTeam {
		return projectAgentBinding{}, crewTeamRegisteredAgent{}, false
	}
	var reg crewTeamRegisteredAgent
	found := 0
	for _, a := range t.Agents {
		if a.ChatKey == key && a.pairedWithAnyone() {
			reg = a
			found++
		}
	}
	reason := ""
	switch {
	case found == 0:
		return projectAgentBinding{}, crewTeamRegisteredAgent{}, false
	case found > 1:
		reason = "same_chat_two_makers"
	case reg.Kind == "terminal":
		reason = "terminal_agent"
	case !crewServerProjectMaker(project, reg.OwnerID):
		reason = "maker_not_in_project"
	}
	if reason != "" {
		logOnChange("shared_agent_skip|"+project+"|"+key, "[CREW_SHARED_AGENT] event=skipped project=%q chat=%q maker=%s reason=%s", project, key, logUsernameForUserID(reg.OwnerID), reason)
		return projectAgentBinding{}, crewTeamRegisteredAgent{}, false
	}
	rec, identity, ok, err := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, reg.OwnerID, crewProfileID, key)
	if err != nil || !ok || rec.SessionID == "" || canonicalCrewWorkspaceRoot(rec.WorkspacePath) != canonicalCrewWorkspaceRoot(crewProjectRootByID(project)) {
		logOnChange("shared_agent_skip|"+project+"|"+key, "[CREW_SHARED_AGENT] event=skipped project=%q chat=%q maker=%s reason=no_chat", project, key, logUsernameForUserID(reg.OwnerID))
		return projectAgentBinding{}, crewTeamRegisteredAgent{}, false
	}
	return projectAgentBinding{ContinuedFromMac: identity.ContinuedFromMac, StorageUser: reg.OwnerID, Session: rec.SessionID, Title: firstNonEmptyTrimmed(identity.Name, rec.Title, reg.Name, "Agent")}, reg, true
}

// projectAgentSession says whether a turn's chat is a paired Team agent of an online project: it then runs on the
// project's company AI account, with no personal Slack, Google or Vault keys, whoever typed (its maker included).
func projectAgentSession(key, session string) bool {
	key, session = askThreadHome(key, session)
	if IsLocalMode() || session == "" || !strings.Contains(key, codeChatSideMarker) {
		return false
	}
	project := crewResourceProjectID(key)
	if !crewLivesOnServer(project) {
		return false
	}
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		return false
	}
	a, _, ok := projectPairedAgentFor(context.Background(), t, project, key)
	return ok && a.Session == session
}

// projectAgentCanType: sender may type into maker's Team agent chat on key now (#8602). The chat must still be the
// current paired agent bound to session and stored under maker, and sender must have Can type on it in the Team record
// (Pairing access, rechecked on every send and queued turn). Project seats, View only and asks never count as typing.
// reason is "maker", "can_type", or why not.
func projectAgentCanType(ctx context.Context, project, key, session, maker, sender string) (bool, string) {
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		return false, "no_team"
	}
	b, reg, ok := projectPairedAgentFor(ctx, t, project, key)
	if !ok || b.Session == "" || b.Session != session || b.StorageUser != maker {
		return false, "binding_changed"
	}
	if sender == maker {
		return true, "maker"
	}
	if reg.ID == "" {
		return false, "not_registered"
	}
	return projectAgentTypeAccess(t, project, reg.ID, sender)
}

// projectAgentTypeAccess is the one Can type rule for a teammate typing into agentID's chat, at send and when a queued
// message starts. Anyone who works in the project counts, a User added directly included (the Pair scope alone leaves
// direct Users out, but a Team agent is used by everyone in the project); the agent's own Pair choice then decides:
// Can type types, View only only reads, not shared neither.
func projectAgentTypeAccess(t crewTeam, project, agentID, sender string) (bool, string) {
	a, ok := t.sharedAgent(agentID)
	if !ok {
		return false, "not_registered"
	}
	now := crewPairNow()
	inProject := slices.Contains(projectAgentAudience(project), sender) || crewPairViewerInScopeFor(t, a, sender)
	if inProject && a.canPairTypeAt(sender, now) {
		return true, "can_type"
	}
	if inProject && a.canReadAt(sender, now) {
		return false, "view_only"
	}
	if inProject && a.hadTimedPairExpiredAt(now) {
		return false, "pair_expired"
	}
	return false, "not_shared"
}

// projectAgentChosenOutsider: sender is outside the project but chosen on the Pairing list of the agent on key
// (Online Agents v1, #9057), so a turn they type into that one chat passes the project gate.
func projectAgentChosenOutsider(project, key, sender string) bool {
	t, err := readCrewTeam(project)
	if err != nil {
		return false
	}
	for _, a := range t.Agents {
		if a.ID != "" && (a.ChatKey == key || a.ID == key) {
			return crewPairChosenOutsider(t, t.withProjectRecord(a), sender)
		}
	}
	return false
}

// projectAgentTypeRefusal is what a person who may not type in the chat is told.
func projectAgentTypeRefusal(reason string) (int, string, string) {
	switch reason {
	case "view_only":
		return 403, "view_only", "You can view this chat. Ask through your own agent or ask its owner to let you type."
	case "pair_expired":
		return 403, "pair_expired", "This shared session ended."
	case "binding_changed", "no_team", "not_registered":
		return 403, "agent_unavailable", "This agent is no longer shared with the Team. Refresh to see the project's agents."
	}
	return 403, "not_shared", "This chat isn't open for you to type in. Ask its owner to let you type."
}

// projectAgentForViewer is the paired agent on key, for someone in the project (or a chosen
// outsider on that one agent's Pairing list under online_agents_v1, #9057/#9151) who may read it.
func projectAgentForViewer(ctx context.Context, project, person, key string) (projectAgentBinding, bool) {
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		return projectAgentBinding{}, false
	}
	b, reg, ok := projectPairedAgentFor(ctx, t, project, key)
	if !ok {
		return projectAgentBinding{}, false
	}
	if person == reg.OwnerID {
		return b, true
	}
	if !crewServerProjectHasPerson(project, person) && !crewPairChosenOutsider(t, t.withProjectRecord(reg), person) {
		return projectAgentBinding{}, false
	}
	if !reg.canRead(person) {
		return projectAgentBinding{}, false
	}
	return b, true
}

var migrateProjectAgentsOnce sync.Once

// migrateProjectAgentsToTeam is the one-off migration (owner, 13 Dec, PLAT-746-2191; delete once every server has
// run it): each agent of the old project agents list (project-agents.json) becomes Team under the person its chat
// is stored under. Other online agents keep their saved value: in a Team project every agent is Team (#7878), so the
// 13 Dec reset to Private is gone. The old list is kept as a plain backup and the migration runs once per server.
func migrateProjectAgentsToTeam() {
	if IsLocalMode() {
		return
	}
	migrateProjectAgentsOnce.Do(func() {
		state, err := crewroot.StateRoot()
		if err != nil {
			return
		}
		marker := filepath.Join(state, "team-folders", ".shared-agents-team-v1")
		if _, err := os.Stat(marker); err == nil {
			return
		}
		entries, err := os.ReadDir(filepath.Join(state, "team-folders"))
		if err != nil {
			return
		}
		ctx := context.Background()
		for _, e := range entries {
			if !e.IsDir() || !crewLivesOnServer(e.Name()) {
				continue
			}
			migrateProjectAgentsOf(ctx, e.Name())
		}
		_ = os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0600)
	})
}

func migrateProjectAgentsOf(ctx context.Context, project string) {
	dir, err := crewTeamDir(project)
	if err != nil {
		return
	}
	file := filepath.Join(dir, "project-agents.json")
	listed := map[string]projectAgentBinding{}
	if raw, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(raw, &listed); err != nil {
			log.Printf("[CREW_SHARED_AGENT] event=migration_skipped project=%q reason=list_unreadable", project)
			return
		}
	}
	shared := 0
	for key, a := range listed {
		_, id, err := crewServerEnsureOwnAgent(ctx, project, a.StorageUser, key)
		if err == nil {
			err = updateCrewTeamRegisteredAgent(project, a.StorageUser, id, func(r *crewTeamRegisteredAgent) { r.InTeam = true })
		}
		if err != nil {
			log.Printf("[CREW_SHARED_AGENT] event=migration_agent_skipped project=%q chat=%q maker=%s reason=%q", project, key, logUsernameForUserID(a.StorageUser), err.Error())
			continue
		}
		shared++
		log.Printf("[CREW_SHARED_AGENT] event=migrated_team project=%q agent=%s owner=%s", project, id, logUsernameForUserID(a.StorageUser))
	}
	if len(listed) > 0 {
		backup := file + ".backup-" + time.Now().UTC().Format("20060102T150405Z")
		if err := os.Rename(file, backup); err != nil {
			log.Printf("[CREW_SHARED_AGENT] event=migration_backup_failed project=%q reason=%q", project, err.Error())
		}
	}
	if shared > 0 {
		publishCrewPanelChanged(project)
		crewServerNotifyLinkedTeams(project)
	}
	log.Printf("[CREW_SHARED_AGENT] event=migrated project=%q listed=%d made_team=%d", project, len(listed), shared)
}
