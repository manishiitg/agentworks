package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

// One working copy per Team member (owner, 5 Nov): a member's own agents in a Crew work either on the website (the
// server runs them, in their server copy of the shared folder) or on their Mac (after "Add to my Mac": their Mac runs
// them, relayed through this online copy like the owner's Mac agents). The server records which, per person, and
// decides from it: a member on their Mac gets no server turns and no server copy in this Crew.

// crewTeamMemberMac is the member's Mac pair when their agents in this Crew work on their Mac.
func (t crewTeam) memberMac(user string) (string, bool) {
	if user == "" || user == t.OwnerID {
		return "", false
	}
	return t.recordedMacPair(user)
}

// recordedMacPair returns a person's recorded Mac pair from t.People (including a Company Team owner
// who joined from their Mac without a server relay twin).
func (t crewTeam) recordedMacPair(user string) (string, bool) {
	if user == "" || !t.member(user) {
		return "", false
	}
	at := slices.IndexFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == user })
	if at < 0 || t.People[at].Where != "mac" || t.People[at].MacPair == "" {
		return "", false
	}
	return t.People[at].MacPair, true
}

// crewTeamMemberOnMac: this member's agents in this Crew work on their Mac (from the server's record).
func crewTeamMemberOnMac(project, user string) bool {
	t, err := readCrewTeam(project)
	if err != nil || ownerOfCrewProjectID(project) != t.OwnerID {
		return false
	}
	_, ok := t.memberMac(user)
	return ok
}

// crewTeamRecordMemberLocalMac records a joined non-owner member's Mac place when their Mac calls from an active
// local copy (carrying X-AgentWorks-Mac-Pair) and the server has no Mac record for them yet (#7416).
// Never overwrites another recorded machine's MacPair (#6806).
func crewTeamRecordMemberLocalMac(ctx context.Context, r *http.Request, t crewTeam, user string) (crewTeam, bool) {
	if r == nil || user == "" || user == t.OwnerID || !t.member(user) {
		return t, false
	}
	if _, onMac := t.memberMac(user); onMac {
		return t, false
	}
	sentPair := strings.TrimSpace(r.Header.Get(crewMacPairHeader))
	if !crewTeamClientID(sentPair) {
		return t, false
	}
	at := slices.IndexFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == user })
	if at < 0 || t.People[at].MacPair != "" {
		return t, false
	}
	dir, err := crewTeamDir(t.ProjectID)
	if err != nil {
		return t, false
	}
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return t, false
	}
	defer unlock()
	current, err := readCrewTeam(t.ProjectID)
	if err != nil || current.OwnerID == user || !current.member(user) || ownerOfCrewProjectID(t.ProjectID) != current.OwnerID {
		return t, false
	}
	curAt := slices.IndexFunc(current.People, func(p crewTeamPerson) bool { return p.UserID == user })
	if curAt < 0 || current.People[curAt].MacPair != "" {
		return t, false
	}
	current.People[curAt].Where = "mac"
	current.People[curAt].MacPair = sentPair
	current.Revision++
	if err := writeCrewTeam(current); err != nil {
		return t, false
	}
	// Preserve caller's active-people slice filtering while reflecting the recorded Mac pair.
	updated := t
	updated.Revision = current.Revision
	updated.People = slices.Clone(t.People)
	updated.People[at].Where = "mac"
	updated.People[at].MacPair = sentPair
	return updated, true
}

// handleCrewTeamWhere sets where the calling member's own agents work: {"where":"mac"} from their Mac (it gets a pair
// back, or keeps the one it sends), {"where":"web"} from anywhere.
func (api *StreamingAPI) handleCrewTeamWhere(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	project := mux.Vars(r)["project"]
	if !crewTeamClaims(claims, project, true) {
		externalError(w, 403, "team_forbidden", "Open this Team with your own account.")
		return
	}
	var in struct {
		Where       string `json:"where"`
		Pair        string `json:"pair,omitempty"`
		JoinID      string `json:"join_id,omitempty"`
		MachineName string `json:"machine_name,omitempty"`
		MachineKind string `json:"machine_kind,omitempty"`
		// OnlyMe: a linked project's existing agents, saved Only me (#5277).
		OnlyMe []crewTeamJoinAgent `json:"only_me,omitempty"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in) != nil || in.Where != "mac" && in.Where != "web" {
		externalError(w, 400, "invalid_where", "Choose your Mac or the web.")
		return
	}
	if in.JoinID != "" {
		if _, err := uuid.Parse(in.JoinID); err != nil {
			externalError(w, 400, "invalid_request", "Use this join's request ID.")
			return
		}
	}
	if in.Where == "mac" && !crewChatWebsiteClaims(claims) {
		externalError(w, 403, "mac_sign_in_required", "Add this project from the AgentWorks app on your Mac.")
		return
	}
	dir, err := crewTeamDir(project)
	if err != nil {
		externalError(w, 400, "invalid_team", err.Error())
		return
	}
	unlock, err := wf.LockWorkspace(r.Context(), dir)
	if err != nil {
		externalError(w, 409, "team_save_failed", err.Error())
		return
	}
	defer unlock()
	t, err := readCrewTeam(project)
	if err != nil || t.OwnerID == claims.UserID || !t.member(claims.UserID) || ownerOfCrewProjectID(project) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) {
		externalError(w, 403, "team_member_required", "Only a joined member chooses where their own agents work.")
		return
	}
	at := slices.IndexFunc(t.People, func(p crewTeamPerson) bool { return p.UserID == claims.UserID })
	person := &t.People[at]
	if len(in.OnlyMe) > 0 {
		seen := map[string]bool{}
		for _, a := range in.OnlyMe {
			if in.Where != "mac" || len(in.OnlyMe) > 200 || a.Tab != macDefaultTab && !crewMacTabID(a.Tab) || seen[a.Tab] || len(a.Name) > 200 {
				externalError(w, 400, "invalid_agents", "Choose each of your own agents on this Mac once.")
				return
			}
			seen[a.Tab] = true
		}
	}
	previousMachine, moveNotice := "", ""
	machineKind := normalizeMachineKind(in.MachineKind)
	machineName := sanitizeMachineName(in.MachineName)
	switch in.Where {
	case "mac":
		prevName := sanitizeMachineName(person.MachineName)
		prevKind := normalizeMachineKind(person.MachineKind)
		person.Where = "mac"
		// One working copy: the machine that already holds it keeps its pair; any other machine (or a new copy) gets a new
		// one, and the previous machine is no longer admitted for this Crew.
		if in.Pair == "" || in.Pair != person.MacPair {
			if previous := person.MacPair; previous != "" {
				// Another computer holds the place: it moves only on the person's own choice (a join or "Add to this
				// Mac instead"). An app signing in on a second computer moved it in every Team by itself (#6806).
				if in.Pair == "" && in.JoinID == "" {
					log.Printf("[CREW_TEAM] project=%s actor=%s event=where_refused reason=place_on_another_machine machine_kind=%s machine=%q", project, logUsernameForUserID(claims.UserID), firstNonEmptyTrimmed(machineKind, "none"), machineName)
					externalError(w, 409, "place_on_another_machine", "Your agents in this Team work on another computer of yours. To move them here, join the Team from this one.")
					return
				}
				if prevName == "" {
					if isLinuxMachineKind(prevKind) {
						prevName = "your other machine"
					} else {
						prevName = "your Mac"
					}
				}
				previousMachine = prevName
				moveNotice = crewTeamMoveNotice(t.Name, firstNonEmptyTrimmed(machineName, "this machine"), prevName)
				dropCrewMacPair(claims.UserID, project, previous)
				log.Printf("[CREW_TEAM] project=%s actor=%s event=where_replaced place=mac machine_kind=%s previous_machine=%q new_machine=%q previous_mac_refused=true", project, logUsernameForUserID(claims.UserID), firstNonEmptyTrimmed(machineKind, "mac"), prevName, machineName)
			}
			person.MacPair = uuid.NewString()
		}
		if machineName != "" {
			person.MachineName = machineName
		}
		if machineKind != "" {
			person.MachineKind = machineKind
		}
	default:
		if person.MacPair != "" {
			dropCrewMacPair(claims.UserID, project, person.MacPair)
		}
		person.Where, person.MacPair, person.MachineName, person.MachineKind = "", "", "", ""
	}
	t.Revision++
	saved := []crewTeamRegisteredAgent{}
	if err = writeCrewTeamWithAgents(t, func(agents map[string]crewTeamRegisteredAgent) {
		for _, choice := range in.OnlyMe {
			chat := crewMacTabRow(project, crewMacTeamTab{Person: claims.UserID, Tab: choice.Tab}).ConversationKey
			taken := false
			for _, a := range agents {
				taken = taken || a.OwnerID == claims.UserID && (a.Tab == choice.Tab || a.ChatKey == chat)
			}
			if taken {
				continue // an agent already on the Team keeps its saved choice
			}
			id := crewTeamAgentIDPrefix + uuid.NewString()
			agents[id] = crewTeamRegisteredAgent{ID: id, OwnerID: claims.UserID, Tab: choice.Tab, Name: choice.Name, ChatKey: chat, Place: "mac", InTeam: false, Rule: crewTeamDefaultRule()}
			saved = append(saved, agents[id])
		}
	}); err != nil {
		externalError(w, 409, "team_save_failed", err.Error())
		return
	}
	for _, a := range saved {
		log.Printf("[CREW_TEAM] event=share_default project=%s user=%s agent=%s tab=%s share=only_me reason=linked_existing_project", project, logUsernameForUserID(claims.UserID), a.ID, a.Tab)
	}
	log.Printf("[CREW_TEAM] project=%s actor=%s event=where where=%s place=%s machine_kind=%s revision=%d", project, logUsernameForUserID(claims.UserID), in.Where, in.Where, firstNonEmptyTrimmed(machineKind, "none"), t.Revision)
	if in.Where == "mac" {
		// Their server copy goes now: their agents here work on their machine, with its copy (crew_team_server_copy.go).
		go api.removeStaleCrewTeamServerCopies(context.WithoutCancel(r.Context()))
	}
	reply := map[string]any{"where": in.Where, "pair": person.MacPair, "team": t.viewLocked(claims.UserID)}
	if previousMachine != "" {
		reply["previous_machine"] = previousMachine
	}
	if moveNotice != "" {
		reply["move_notice"] = moveNotice
	}
	externalJSON(w, reply)
}

// crewRelayReadKey marks a relay request that only reads a Mac chat (its events, status or queue).
type crewRelayReadKey struct{}

// crewTeamMemberMacPair is the member's Mac pair when their own agents in this Crew work on their Mac and both the
// Crew owner and the member are active accounts. Used for the member's own Remote Control relay (chat, answer, cancel,
// read-only changes and agent groups) on web/phone (owner, 30 Nov, #4947).
func crewTeamMemberMacPair(project, user string) (string, bool) {
	if IsLocalMode() || user == "" {
		return "", false
	}
	t, err := readCrewTeam(project)
	if err != nil || ownerOfCrewProjectID(project) != t.OwnerID || !crewTeamAccountActive(t.OwnerID) || !crewTeamAccountActive(user) {
		return "", false
	}
	return t.memberMac(user)
}

// crewTeamMemberMacRead is the member's Mac pair for a read-only relay request of their own Mac chats.
func crewTeamMemberMacRead(r *http.Request, project, user string) (string, bool) {
	if read, _ := r.Context().Value(crewRelayReadKey{}).(bool); !read {
		return "", false
	}
	return crewTeamMemberMacPair(project, user)
}

// crewTeamMemberCopy finds this Mac's working copy of a Team's Crew (the online copy project), if it has one.
func crewTeamMemberCopy(project string) string {
	return crewLocalCrewPairedWith(project, func(id string) bool { return readCrewTeamState(id).MemberOf == project })
}

// crewLocalCopyOf is the Crew on this Mac paired with that online copy: the owner's Mac Crew or a member's copy.
func crewLocalCopyOf(project string) string {
	return crewLocalCrewPairedWith(project, func(string) bool { return true })
}

func crewLocalCrewPairedWith(project string, keep func(string) bool) string {
	state, err := workflowCLIStateRoot()
	if err != nil || project == "" {
		return ""
	}
	entries, _ := os.ReadDir(filepath.Join(state, "crew-sync"))
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if entry.IsDir() || !ok || strings.HasSuffix(id, "-files") {
			continue
		}
		if b, e := crewroot.ReadSync(id); e == nil && b != nil && b.Side == "local" && b.PeerProjectID == project && keep(id) {
			return id
		}
	}
	return ""
}

// addCrewTeamToMac makes this Mac the member's working copy of the Team's Crew: a Crew of theirs on this Mac in the
// team's folder (only their default agent to start; the Crew's own setup reaches it through the team folder), paired to the
// online copy as the member, and the server records that their agents here work on this Mac.
func (api *StreamingAPI) addCrewTeamToMac(ctx context.Context, claims *UserClaims, c desktopConnection, project string, team crewTeam, folder string) (string, error) {
	local, _, err := api.addCrewTeamToMacChosenWithNotice(ctx, claims, c, project, team, folder, nil)
	return local, err
}

// addCrewTeamToMacChosen with a target links that project of the person's instead (#5277); its existing agents are
// saved Only me on the Team.
func (api *StreamingAPI) addCrewTeamToMacChosen(ctx context.Context, claims *UserClaims, c desktopConnection, project string, team crewTeam, folder string, target *crewTeamJoinTarget) (string, error) {
	local, _, err := api.addCrewTeamToMacChosenWithNotice(ctx, claims, c, project, team, folder, target)
	return local, err
}

func (api *StreamingAPI) addCrewTeamToMacChosenWithNotice(ctx context.Context, claims *UserClaims, c desktopConnection, project string, team crewTeam, folder string, target *crewTeamJoinTarget) (string, string, error) {
	local := crewTeamMemberCopy(project)
	var onlyMe []crewTeamJoinAgent
	if target != nil {
		local, onlyMe = target.ProjectID, target.agents
	}
	if local == "" && folder != "" {
		local = crewTeamOrphanCopyAt(ctx, claims.UserID, c, folder, project)
	}
	joinedAt := time.Now().UTC().Format(time.RFC3339Nano)
	pair := ""
	if local != "" {
		if b, err := crewroot.ReadSync(local); err == nil && b != nil {
			pair = b.PairID
		}
	}
	machineName := desktopMacDisplayName()
	machineKind := currentMachineKind()
	var where struct {
		Pair       string `json:"pair"`
		MoveNotice string `json:"move_notice,omitempty"`
	}
	if err := crewTeamRemoteJSON(ctx, claims.UserID, c, http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/where", map[string]any{"where": "mac", "pair": pair, "machine_name": machineName, "machine_kind": machineKind, "only_me": onlyMe, "join_id": crewTeamJoinRequestID(ctx)}, &where); err != nil {
		return "", "", err
	}
	if where.Pair == "" {
		return "", "", fmt.Errorf("the server did not pair %s; update the server", machineDisplayLabel(machineKind, machineName))
	}
	if local == "" {
		if folder == "" {
			var err error
			if folder, err = crewTeamDefaultJoinFolder(team.Name); err != nil {
				return "", "", err
			}
		}
		if err := os.MkdirAll(folder, 0o700); err != nil {
			return "", "", err
		}
		name := []rune(firstNonEmptyTrimmed(team.Name, "Team"))
		if len(name) > 60 {
			name = name[:60]
		}
		id, err := api.createCrewFromSpec(ctx, claims, crewSpec{Name: string(name), RootPath: folder}, false)
		if err != nil {
			// The server already recorded this machine; without a copy here the member's agents would vanish from the
			// Team, so their agents go back to the website until a copy exists.
			_ = crewTeamRemoteJSON(ctx, claims.UserID, c, http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/where", map[string]string{"where": "web"}, nil)
			log.Printf("[CREW_TEAM_LOCAL] online_project=%s event=member_copy_failed where_reset=web place=mac machine_kind=%s", project, machineKind)
			return "", "", err
		}
		local = id
	}
	if err := writeCrewTeamState(local, func(s *crewTeamLocalState) {
		if s.MemberOf != project || pair == "" || s.JoinedAt == "" {
			s.JoinedAt = joinedAt
		}
		s.MemberOf, s.SharedBy, s.SharedFrom = project, strings.SplitN(team.OwnerName, "@", 2)[0], crewTeamNetworkName(c)
	}); err != nil {
		return "", "", err
	}
	if err := crewroot.WriteSync(local, crewroot.SyncBinding{Mode: "relay", PairID: where.Pair, Side: "local", Editing: "local", ConnectionID: c.ID,
		PeerProjectID: project, PeerServer: c.Server, MacName: machineName, MachineKind: machineKind}); err != nil {
		return "", "", err
	}
	log.Printf("[CREW_TEAM_LOCAL] project=%s event=member_copy_on_mac online_project=%s place=mac machine_kind=%s", local, project, machineKind)
	publishCrewPanelChanged(local)
	return local, where.MoveNotice, nil
}

// crewTeamOrphanCopyAt is a member copy on this Mac in this folder whose own Team is gone (deleted, or the person left
// it): that Crew and its agents become the working copy of this Team instead of a second Crew in another folder.
func crewTeamOrphanCopyAt(ctx context.Context, user string, c desktopConnection, folder, project string) string {
	roots, found, err := localCrewRoots(folder)
	if err != nil || !found || roots.ID == "" {
		return ""
	}
	old := readCrewTeamState(roots.ID).MemberOf
	if old == "" || old == project {
		return ""
	}
	var gone *crewRemoteHTTPError
	if err = crewTeamRemoteJSON(ctx, user, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(old), nil, &crewTeam{}); err == nil || !errors.As(err, &gone) || gone.Status != http.StatusNotFound && gone.Status != http.StatusForbidden {
		return ""
	}
	log.Printf("[CREW_TEAM_LOCAL] project=%s event=member_copy_reused previous_online_project=%s online_project=%s", roots.ID, old, project)
	return roots.ID
}

// crewTeamProjectDeleted is the server's answer for a Team whose project was deleted.
const crewTeamProjectDeleted = "project_deleted"

// dropDeletedCrewTeam: the server no longer takes this Mac's copy of a Team's project. When it says the project was
// deleted, the Team leaves this Mac too: the copy becomes the person's own project, with its folder, files and chats
// (owner, 10 Dec). Any other answer, or none, changes nothing.
func (api *StreamingAPI) dropDeletedCrewTeam(ctx context.Context, owner, connection, local, project string) {
	if project == "" || readCrewTeamState(local).MemberOf != project {
		return
	}
	if crewTeamRefusedRecently(project) {
		return
	}
	c, err := desktopConnectionFor(owner, connection)
	if err != nil {
		return
	}
	check, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	var refused *crewRemoteHTTPError
	err = crewTeamRemoteJSON(check, owner, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, nil)
	if !errors.As(err, &refused) || refused.Status != http.StatusNotFound || refused.Code != crewTeamProjectDeleted {
		noteCrewTeamRead(project, err)
		return
	}
	clearCrewTeamRefusal(project)
	if err = writeCrewTeamState(local, func(s *crewTeamLocalState) { *s = crewTeamLocalState{} }); err != nil {
		log.Printf("[CREW_TEAM_LOCAL] project=%s event=deleted_team_kept online_project=%s reason=%q", local, project, err)
		return
	}
	removed := removeCrewSyncFiles(local)
	log.Printf("[CREW_TEAM_LOCAL] project=%s event=deleted_team_removed online_project=%s sync_files_removed=%d", local, project, removed)
	publishCrewPanelChanged(local)
}

// handleDesktopCrewTeamRemoveFromMac moves the member's own agents of a Team's Crew back to the website: the server
// records web first, then this Mac stops offering its copy. The Crew and its folder stay on this Mac as they are.
func (api *StreamingAPI) handleDesktopCrewTeamRemoveFromMac(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	claims := GetUserFromContext(r.Context())
	connectionID, project := mux.Vars(r)["connection"], mux.Vars(r)["project"]
	if !crewTeamClientID(project) {
		externalError(w, 400, "invalid_team", "Choose a team.")
		return
	}
	c, err := desktopConnectionFor(claims.UserID, connectionID)
	if err != nil {
		externalError(w, 409, "team_connection_required", err.Error())
		return
	}
	if err = crewTeamRemoteJSON(r.Context(), claims.UserID, c, http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/where", map[string]string{"where": "web"}, nil); err != nil {
		externalError(w, 409, "where_failed", err.Error())
		return
	}
	// The copy stays paired by name only (Editing "server": this Mac no longer offers it), so adding it again later
	// reuses the same Crew and folder.
	local := crewTeamMemberCopy(project)
	if local != "" {
		if b, e := crewroot.ReadSync(local); e == nil && b != nil {
			b.Editing = "server"
			_ = crewroot.ReplaceSync(local, *b)
		}
	}
	log.Printf("[CREW_TEAM_LOCAL] project=%s event=member_copy_off_mac online_project=%s", local, project)
	if local != "" {
		publishCrewPanelChanged(local)
	}
	externalJSON(w, map[string]any{"where": "web", "project_id": local})
}

// dropCrewMacPair stops routing this Crew to the person's connection that offered the old pair; its next offer is
// refused (crewRelayAdmit).
func dropCrewMacPair(user, project, pair string) {
	crewMacSockets.Lock()
	defer crewMacSockets.Unlock()
	for _, sock := range crewMacSockets.byDevice {
		if sock.owner != user {
			continue
		}
		sock.mu.Lock()
		if sock.twins[project] == pair {
			delete(sock.twins, project)
			log.Printf("[CREW_RELAY] removed owner=%s device=%s project=%s reason=member_pair_replaced", sanitizeUserIDForPath(user), sock.device, project)
		}
		sock.mu.Unlock()
	}
	publishCrewPanelChanged(project)
}

// crewTeamWhereFor is where the caller's own agents in this Crew work, when they are a Team member: on the server
// from the Team record; on a Mac for its member copy, from whether this Mac still offers it.
func crewTeamWhereFor(project, user string) string {
	if IsLocalMode() {
		if readCrewTeamState(project).MemberOf == "" {
			return ""
		}
		if b, err := crewroot.ReadSync(project); err == nil && b != nil && b.Editing == "local" {
			return "mac"
		}
		return "web"
	}
	t, err := readCrewTeam(project)
	if err != nil || ownerOfCrewProjectID(project) != t.OwnerID {
		return ""
	}
	if t.member(user) && user != t.OwnerID {
		if _, onMac := t.memberMac(user); onMac {
			return "mac"
		}
		return "web"
	}
	return ""
}

// handleDesktopCrewTeamAddToMac moves the member's agents of a Team's Crew back to this Mac's existing copy ("Add to
// this Mac instead"); a Mac without one adds it from the Team invite.
func (api *StreamingAPI) handleDesktopCrewTeamAddToMac(w http.ResponseWriter, r *http.Request) {
	if desktopConnectionGate(w, r) {
		api.addCrewTeamBackToMac(w, r)
	}
}

// addCrewTeamBackToMac is called only by the desktop gate or the person's own chat (team_sync move_here).
func (api *StreamingAPI) addCrewTeamBackToMac(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	connectionID, project := mux.Vars(r)["connection"], mux.Vars(r)["project"]
	if !crewTeamClientID(project) {
		externalError(w, 400, "invalid_team", "Choose a team.")
		return
	}
	c, err := desktopConnectionFor(claims.UserID, connectionID)
	if err != nil {
		externalError(w, 409, "team_connection_required", err.Error())
		return
	}
	if crewTeamMemberCopy(project) == "" {
		externalError(w, 404, "no_mac_copy", "This Mac has no copy of this project yet. Use Add to my Mac on the Team invite.")
		return
	}
	var team crewTeam
	if err = crewTeamRemoteJSON(r.Context(), claims.UserID, c, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, &team); err != nil {
		externalError(w, 409, "team_unavailable", err.Error())
		return
	}
	// The person chose this, so the server may move their place from another computer.
	ctx := context.WithValue(r.Context(), crewTeamJoinLogKey{}, uuid.NewString())
	local, err := api.addCrewTeamToMac(ctx, claims, c, project, team, "")
	if err != nil {
		externalError(w, 409, "mac_copy_failed", err.Error())
		return
	}
	externalJSON(w, map[string]any{"where": "mac", "project_id": local})
}
