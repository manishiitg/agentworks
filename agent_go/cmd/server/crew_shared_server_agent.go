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

// A server agent is shared one way: its Team / Private switch (owner, 13 Dec, PLAT-746-2191). A Team agent is used
// by everyone in the project (owners, co-owners, Users and linked Teams) in its maker's own conversation, as if they
// were its maker, on the project's company AI account and never with anyone's personal keys. Private is its maker
// only. Anyone in the project shares their own agent this way, with no approval.

// crewServerAgentsStartInTeam is how a new online agent, and one never switched, starts. This is the one place to
// flip it (owner, 13 Dec, PLAT-746-2191: Private).
const crewServerAgentsStartInTeam = false

// crewServerNewAgentInTeam decides how maker's new agent in an online project starts: never Team for someone not in
// the project, else an explicit choice, else the maker's saved default for new agents, else the default.
func crewServerNewAgentInTeam(project, maker string, choice *bool, saved string) bool {
	if !crewServerProjectMaker(project, maker) {
		return false
	}
	if choice != nil {
		return *choice
	}
	switch saved {
	case crewShareOnlyMe:
		return false
	case crewTeamAudienceWholeTeam:
		return true
	}
	return crewServerAgentsStartInTeam
}

// crewServerProjectMaker says whether user works in the online project (an owner, co-owner, User or linked Team's
// person): anyone who does makes agents there and shares their own with its Team switch, with no approval (owner,
// 13 Dec, PLAT-746-2191).
func crewServerProjectMaker(project, user string) bool {
	if IsLocalMode() || project == "" || user == "" || !crewLivesOnServer(project) {
		return false
	}
	return crewServerProjectBuilder(project, user) || slices.Contains(projectAgentAudience(project), user)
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
	StorageUser string
	Session     string
	Title       string
}

// projectTeamAgents are the online project's Team agents by chat key, each on its maker's current chat in this
// project. A chat key held by two makers is left out rather than guessed.
func projectTeamAgents(ctx context.Context, project string) map[string]projectAgentBinding {
	rows := map[string]projectAgentBinding{}
	if IsLocalMode() || project == "" || !crewLivesOnServer(project) {
		return rows
	}
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		return rows
	}
	seen := map[string]int{}
	for _, a := range t.Agents {
		if a.InTeam && strings.HasPrefix(a.ChatKey, project+codeChatSideMarker) {
			seen[a.ChatKey]++
		}
	}
	for key, n := range seen {
		if n > 1 {
			logOnChange("shared_agent_skip|"+project+"|"+key, "[CREW_SHARED_AGENT] event=skipped project=%q chat=%q reason=same_chat_two_makers", project, key)
			continue
		}
		if a, ok := projectTeamAgentFor(ctx, t, project, key); ok {
			rows[key] = a
		}
	}
	return rows
}

// projectTeamAgentFor resolves one chat key of t to its Team agent's live conversation.
func projectTeamAgentFor(ctx context.Context, t crewTeam, project, key string) (projectAgentBinding, bool) {
	var reg crewTeamRegisteredAgent
	found := 0
	for _, a := range t.Agents {
		if a.ChatKey == key && a.InTeam {
			reg = a
			found++
		}
	}
	reason := ""
	switch {
	case found == 0:
		return projectAgentBinding{}, false
	case found > 1:
		reason = "same_chat_two_makers"
	case reg.Kind == "terminal":
		reason = "terminal_agent"
	case !crewServerProjectMaker(project, reg.OwnerID):
		reason = "maker_not_in_project"
	}
	if reason != "" {
		logOnChange("shared_agent_skip|"+project+"|"+key, "[CREW_SHARED_AGENT] event=skipped project=%q chat=%q maker=%s reason=%s", project, key, logUsernameForUserID(reg.OwnerID), reason)
		return projectAgentBinding{}, false
	}
	rec, identity, ok, err := defaultProductConversationRegistryStore().lookupEntryWithIdentity(ctx, reg.OwnerID, crewProfileID, key)
	if err != nil || !ok || rec.SessionID == "" || canonicalCrewWorkspaceRoot(rec.WorkspacePath) != canonicalCrewWorkspaceRoot(crewProjectRootByID(project)) {
		logOnChange("shared_agent_skip|"+project+"|"+key, "[CREW_SHARED_AGENT] event=skipped project=%q chat=%q maker=%s reason=no_chat", project, key, logUsernameForUserID(reg.OwnerID))
		return projectAgentBinding{}, false
	}
	return projectAgentBinding{StorageUser: reg.OwnerID, Session: rec.SessionID, Title: firstNonEmptyTrimmed(identity.Name, rec.Title, reg.Name, "Agent")}, true
}

// projectAgentSession says whether a turn's chat is a Team agent of an online project: it then runs on the
// project's company AI account, with no personal Slack, Google or Vault keys, whoever typed (its maker included).
func projectAgentSession(key, session string) bool {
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
	a, ok := projectTeamAgentFor(context.Background(), t, project, key)
	return ok && a.Session == session
}

// projectAgentForViewer is the Team agent on key, for someone in the project.
func projectAgentForViewer(ctx context.Context, project, person, key string) (projectAgentBinding, bool) {
	if !slices.Contains(projectAgentAudience(project), person) {
		return projectAgentBinding{}, false
	}
	t, ok := readCrewServerTeamCached(project)
	if !ok {
		return projectAgentBinding{}, false
	}
	return projectTeamAgentFor(ctx, t, project, key)
}

var migrateProjectAgentsOnce sync.Once

// migrateProjectAgentsToTeam is the one-off migration (owner, 13 Dec, PLAT-746-2191; delete once every server has
// run it): each agent of the old project agents list (project-agents.json) becomes Team under the person its chat
// is stored under, and, while online agents start Private, every other online agent becomes Private, since Team
// now shares the whole conversation. The old list is kept as a plain backup and the migration runs once per server.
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
	shared, private := 0, 0
	team := map[string]bool{}
	for key, a := range listed {
		_, id, err := crewServerEnsureOwnAgent(ctx, project, a.StorageUser, key)
		if err == nil {
			err = updateCrewTeamRegisteredAgent(project, a.StorageUser, id, func(r *crewTeamRegisteredAgent) { r.InTeam = true })
		}
		if err != nil {
			log.Printf("[CREW_SHARED_AGENT] event=migration_agent_skipped project=%q chat=%q maker=%s reason=%q", project, key, logUsernameForUserID(a.StorageUser), err.Error())
			continue
		}
		team[id] = true
		shared++
		log.Printf("[CREW_SHARED_AGENT] event=migrated_team project=%q agent=%s owner=%s", project, id, logUsernameForUserID(a.StorageUser))
	}
	if !crewServerAgentsStartInTeam {
		if t, err := readCrewTeam(project); err == nil {
			for id, a := range t.Agents {
				if !a.InTeam || team[id] || !strings.HasPrefix(a.ChatKey, project+codeChatSideMarker) {
					continue
				}
				if err := updateCrewTeamRegisteredAgent(project, a.OwnerID, id, func(r *crewTeamRegisteredAgent) { r.InTeam = false }); err != nil {
					log.Printf("[CREW_SHARED_AGENT] event=migration_agent_skipped project=%q agent=%s owner=%s reason=%q", project, id, logUsernameForUserID(a.OwnerID), err.Error())
					continue
				}
				private++
				log.Printf("[CREW_SHARED_AGENT] event=migrated_private project=%q agent=%s name=%q owner=%s", project, id, a.Name, logUsernameForUserID(a.OwnerID))
			}
		}
	}
	if len(listed) > 0 {
		backup := file + ".backup-" + time.Now().UTC().Format("20060102T150405Z")
		if err := os.Rename(file, backup); err != nil {
			log.Printf("[CREW_SHARED_AGENT] event=migration_backup_failed project=%q reason=%q", project, err.Error())
		}
	}
	if shared > 0 || private > 0 {
		publishCrewPanelChanged(project)
		crewServerNotifyLinkedTeams(project)
	}
	log.Printf("[CREW_SHARED_AGENT] event=migrated project=%q listed=%d made_team=%d made_private=%d", project, len(listed), shared, private)
}
