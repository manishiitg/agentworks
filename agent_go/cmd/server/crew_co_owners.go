package server

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// Who builds a Crew. A Crew has ONE main owner (the creator, the registry's OwnerID: it never changes, and every turn,
// account and schedule runs in their server account) and builders besides them:
//   - a Crew that lives on the server (crewLivesOnServer) has co-owners, a list in the owner registry that only the main
//     owner changes (owner, 21 Nov: server Crews have co-owners and no Team; crew_owners.go);
//   - a Mac Crew's online copy has the joined members of its Team while the Team is on (6 Nov).
//
// Two questions are kept apart on purpose:
//   - PERMISSION ("may this person build here?"): crewProjectOwnedByCaller, crewAccessFor, resolveCrewProjectBinding.
//     True for the main owner and for co-owners.
//   - IDENTITY ("whose Crew, tree, accounts, browser, mailbox is this?"): crewProjectOwnerID, crewProjectOwnedByCallerStrict.
//     The main owner only.

const (
	crewRoleOwner   = "owner"
	crewRoleCoOwner = "co_owner"
	crewRoleUser    = "user"
	crewRoleReader  = "reader"
	crewRoleNone    = "none"
)

func crewOwnerRecordAt(root string) (projectOwnerRecord, bool) {
	id, ok := projectIdentityOf(root)
	if !ok || !isProjectProfileID(id.Product) {
		return projectOwnerRecord{}, false
	}
	return defaultProjectOwners().Lookup(id.Product, id.Folder)
}

// crewLivesOnServer: the Crew was made on this server, not a Mac Crew's online copy (that one keeps its Team). Such a
// Crew has co-owners and no Team (owner, 21 Nov).
func crewLivesOnServer(projectID string) bool {
	if IsLocalMode() || projectID == "" || crewRelayTwin(projectID) {
		return false
	}
	return ownerOfCrewProjectID(projectID) != ""
}

// crewRecordLivesOnServer is crewLivesOnServer for a project record the caller already read, without reading it again.
func crewRecordLivesOnServer(rec projectOwnerRecord) bool {
	if rec.OwnerID == "" {
		return crewLivesOnServer(rec.ProjectID) // a Remote Route's owner comes from the route (ownerOfCrewProjectID)
	}
	return !IsLocalMode() && rec.ProjectID != "" && !crewRelayTwin(rec.ProjectID)
}

// crewCoOwnerIDs are everyone with a seat in the Crew besides its main owner, for PERMISSION: a server Crew's
// co-owners and its Users (a User works in the project like a co-owner, with its setup locked: crew_setup_lock.go), or
// the joined, active members of a Mac Crew's Team while it is on (with its company Teams' members where company Teams
// are on); none on a Mac. Read on every call, so a removal takes
// effect at once. Lists of who builds the Crew use crewCoOwnersOnly instead.
func crewCoOwnerIDs(root string) []string {
	return crewCoOwnerIDsWithTeamSet(root, nil)
}

func crewCoOwnerIDsWithTeamSet(root string, teamSet *crewCallerTeamProjectSet) []string {
	if IsLocalMode() {
		return nil
	}
	rec, found := crewOwnerRecordAt(root)
	if !found || rec.ProjectID == "" {
		return nil
	}
	ids := []string{}
	if crewLivesOnServer(rec.ProjectID) {
		for _, id := range append(append(append([]string{}, rec.CoOwners...), rec.Users...), crewProjectTeamUserIDsWithTeamSet(rec, teamSet)...) {
			if id != rec.OwnerID && crewTeamAccountActive(id) && !containsID(ids, id) {
				ids = append(ids, id)
			}
		}
		return ids
	}
	t, err := readCrewTeamReadOnly(rec.ProjectID)
	if err != nil || !t.On || t.OwnerID != rec.OwnerID {
		return nil
	}
	// peopleRows: with company Teams on, a Mac project's People also hold its company Teams' members (#8127 Phase 4).
	for _, p := range t.peopleRows() {
		if !p.Invited && p.UserID != t.OwnerID && crewTeamAccountActive(p.UserID) && !containsID(ids, p.UserID) {
			ids = append(ids, p.UserID)
		}
	}
	return ids
}

// crewCoOwnersOnly are the people who build the Crew besides its main owner and may change everything: crewCoOwnerIDs
// without the Users. The co-owner list, the side panel's names and the Crew vault's owners use it.
func crewCoOwnersOnly(root string) []string {
	if IsLocalMode() {
		return []string{}
	}
	rec, found := crewOwnerRecordAt(root)
	if !found || rec.ProjectID == "" {
		return []string{}
	}
	if crewLivesOnServer(rec.ProjectID) {
		// On a server Crew, crewProjectTeamUserIDs excludes rec.CoOwners and sits
		// in both crewCoOwnerIDs and crewUserIDs, so crewCoOwnerIDs \ crewUserIDs
		// depends only on rec.CoOwners minus active rec.Users — zero team-folders
		// scans (#6988).
		explicitUsers := []string{}
		for _, id := range rec.Users {
			if id != rec.OwnerID && crewTeamAccountActive(id) && !containsID(explicitUsers, id) {
				explicitUsers = append(explicitUsers, id)
			}
		}
		out := []string{}
		for _, id := range rec.CoOwners {
			if id != rec.OwnerID && crewTeamAccountActive(id) && !containsID(explicitUsers, id) && !containsID(out, id) {
				out = append(out, id)
			}
		}
		return out
	}
	out := []string{}
	for _, id := range crewCoOwnerIDs(root) {
		out = append(out, id)
	}
	return out
}

// crewUserIDs are a server Crew's active Users (crew_setup_lock.go).
func crewUserIDs(root string) []string {
	return crewUserIDsWithTeamSet(root, nil)
}

func crewUserIDsWithTeamSet(root string, teamSet *crewCallerTeamProjectSet) []string {
	if IsLocalMode() {
		return nil
	}
	rec, found := crewOwnerRecordAt(root)
	if !found || !crewLivesOnServer(rec.ProjectID) {
		return nil
	}
	ids := []string{}
	for _, id := range append(append([]string{}, rec.Users...), crewProjectTeamUserIDsWithTeamSet(rec, teamSet)...) {
		if id != rec.OwnerID && crewTeamAccountActive(id) && !containsID(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// crewProjectTeamUserIDs are the people of the Teams in a server project's Users (#4087): each Team's owner and joined
// members while it is on, read on every call so joining or leaving the Team takes effect at once. The project's owner
// and co-owners keep their own place and are left out.
func crewProjectTeamUserIDs(rec projectOwnerRecord) []string {
	return crewProjectTeamUserIDsWithTeamSet(rec, nil)
}

func crewProjectTeamUserIDsWithTeamSet(rec projectOwnerRecord, teamSet *crewCallerTeamProjectSet) []string {
	ids := []string{}
	if teamSet != nil {
		ids = teamSet.teamUserIDsForProject(rec)
	} else {
		for _, t := range crewTeamsJoinedByRecord(rec.ProjectID) {
			for _, id := range append([]string{t.OwnerID}, crewTeamJoinedPeople(t)...) {
				if id != "" && id != rec.OwnerID && !containsID(rec.CoOwners, id) && !containsID(ids, id) {
					ids = append(ids, id)
				}
			}
		}
	}
	// The project's company Teams (#8127): their people are Members the same way, read live from the Team.
	for _, id := range crewCompanyTeamUserIDs(rec) {
		if !containsID(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// crewCallerTeamProjectSet is a request-scoped snapshot (never cached across
// requests) built from ONE pass over team-folders (#6932, #6988).
// It maps each online project ID to:
//   - projects: the caller's raw UserIDs matched in active Teams (t.On == true),
//   - projectUsers: all active Team owners/joined members for that project
//     (excluding the project's own Team folder).
// Unreadable or corrupt Team records are skipped fail-closed.
type crewCallerTeamProjectSet struct {
	callerTarget  string
	projects      map[string][]string
	projectUsers  map[string][]string
	knownTeamDirs map[string]bool
	teamsScanned  int
	scanMS        int64
}

func buildCrewCallerTeamProjectSet(userID string) *crewCallerTeamProjectSet {
	started := time.Now()
	target := sanitizeUserIDForPath(strings.TrimSpace(userID))
	set := &crewCallerTeamProjectSet{
		callerTarget:  target,
		projects:      map[string][]string{},
		projectUsers:  map[string][]string{},
		knownTeamDirs: map[string]bool{},
	}
	if IsLocalMode() {
		return set
	}
	state, err := crewroot.StateRoot()
	if err != nil {
		return set
	}
	entries, err := os.ReadDir(filepath.Join(state, "team-folders"))
	if err != nil {
		return set
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		set.knownTeamDirs[entry.Name()] = true
		set.teamsScanned++
		file := filepath.Join(state, "team-folders", entry.Name(), "team.json")
		t, ok := readCrewTeamRecordUnchanged(file, entry.Name())
		if !ok {
			if _, statErr := os.Stat(file); statErr == nil {
				logOnChange("crew_team_membership_read_failed|"+entry.Name(), "[CREW_TEAM] project=%s event=membership_scan_skipped reason=team_read_failed", entry.Name())
			}
			continue
		}
		if !t.On || len(t.Projects) == 0 {
			continue
		}
		var allMembers []string
		var matched []string
		if t.OwnerID != "" {
			allMembers = append(allMembers, t.OwnerID)
			if target != "" && sanitizeUserIDForPath(t.OwnerID) == target {
				matched = append(matched, t.OwnerID)
			}
		}
		for _, p := range t.People {
			if !p.Invited && p.UserID != "" {
				if !containsID(allMembers, p.UserID) {
					allMembers = append(allMembers, p.UserID)
				}
				if target != "" && sanitizeUserIDForPath(p.UserID) == target && !containsID(matched, p.UserID) {
					matched = append(matched, p.UserID)
				}
			}
		}
		if len(allMembers) == 0 {
			continue
		}
		for _, p := range t.Projects {
			if p.ProjectID == "" || p.ProjectID == entry.Name() {
				continue
			}
			for _, id := range allMembers {
				if !containsID(set.projectUsers[p.ProjectID], id) {
					set.projectUsers[p.ProjectID] = append(set.projectUsers[p.ProjectID], id)
				}
			}
			for _, id := range matched {
				if !containsID(set.projects[p.ProjectID], id) {
					set.projects[p.ProjectID] = append(set.projects[p.ProjectID], id)
				}
			}
		}
	}
	set.scanMS = time.Since(started).Milliseconds()
	return set
}

// teamUserIDsForProject returns the Team-joined user IDs for rec matching
// crewProjectTeamUserIDs(rec) without re-scanning team-folders.
func (s *crewCallerTeamProjectSet) teamUserIDsForProject(rec projectOwnerRecord) []string {
	ids := []string{}
	if s == nil {
		return ids
	}
	for _, id := range s.projectUsers[rec.ProjectID] {
		if id != "" && id != rec.OwnerID && !containsID(rec.CoOwners, id) && !containsID(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// hasActiveTeamUser reports whether rec's Team-joined users include the set's
// caller with an active account, matching crewProjectTeamUserIDs + crewTeamAccountActive.
func (s *crewCallerTeamProjectSet) hasActiveTeamUser(rec projectOwnerRecord) bool {
	if s == nil {
		return false
	}
	if crewCompanyTeamHas(rec, s.callerTarget) {
		return true
	}
	for _, id := range s.projects[rec.ProjectID] {
		if id != "" && id != rec.OwnerID && !containsID(rec.CoOwners, id) && crewTeamAccountActive(id) {
			return true
		}
	}
	return false
}

// hasActiveTeamUserFor reports whether rec's Team-joined users include target
// (for any user, not only the request caller) with an active account.
func (s *crewCallerTeamProjectSet) hasActiveTeamUserFor(rec projectOwnerRecord, target string) bool {
	if s == nil || target == "" {
		return false
	}
	if crewCompanyTeamHas(rec, target) {
		return true
	}
	if s.callerTarget == target {
		return s.hasActiveTeamUser(rec)
	}
	for _, id := range s.projectUsers[rec.ProjectID] {
		if id != "" && id != rec.OwnerID && !containsID(rec.CoOwners, id) && sanitizeUserIDForPath(id) == target && crewTeamAccountActive(id) {
			return true
		}
	}
	return false
}

// crewTeamJoinedPeople are a Team's joined people (not open invites).
func crewTeamJoinedPeople(t crewTeam) []string {
	out := []string{}
	for _, p := range t.People {
		if !p.Invited && p.UserID != "" {
			out = append(out, p.UserID)
		}
	}
	return out
}

// crewIsCoOwner says whether userID builds the Crew at root besides its main owner (crewCoOwnerIDs).
func crewIsCoOwner(root, userID string) bool {
	return crewIsCoOwnerWithTeamSet(root, userID, nil)
}

func crewIsCoOwnerWithTeamSet(root, userID string, teamSet *crewCallerTeamProjectSet) bool {
	userID = strings.TrimSpace(userID)
	if userID == "" || IsLocalMode() {
		return false
	}
	target := sanitizeUserIDForPath(userID)
	rec, found := crewOwnerRecordAt(root)
	if !found || rec.ProjectID == "" {
		return false
	}
	if sanitizeUserIDForPath(rec.OwnerID) == target {
		return false
	}
	if crewLivesOnServer(rec.ProjectID) {
		// Fast path: check direct co-owners and explicit users before scanning all team folders via crewTeamsJoinedBy.
		for _, id := range rec.CoOwners {
			if sanitizeUserIDForPath(id) == target {
				return crewTeamAccountActive(id)
			}
		}
		for _, id := range rec.Users {
			if sanitizeUserIDForPath(id) == target {
				return crewTeamAccountActive(id)
			}
		}
		if teamSet != nil {
			return teamSet.hasActiveTeamUserFor(rec, target)
		}
		for _, id := range crewProjectTeamUserIDs(rec) {
			if sanitizeUserIDForPath(id) == target {
				return crewTeamAccountActive(id)
			}
		}
		return false
	}
	t, err := readCrewTeamReadOnly(rec.ProjectID)
	if err != nil || !t.On || t.OwnerID != rec.OwnerID {
		return false
	}
	// peopleRows: with company Teams on, a Mac project's People also hold its company Teams' members (#8127 Phase 4).
	for _, p := range t.peopleRows() {
		if !p.Invited && p.UserID != t.OwnerID && sanitizeUserIDForPath(p.UserID) == target {
			return crewTeamAccountActive(p.UserID)
		}
	}
	return false
}

// crewIsProjectUserWithTeamSet matches crewIsProjectUser using a request-scoped
// crewCallerTeamProjectSet when supplied, avoiding repeated team-folders scans (#6932).
func crewIsProjectUserWithTeamSet(root, userID string, teamSet *crewCallerTeamProjectSet) bool {
	userID = strings.TrimSpace(userID)
	if userID == "" || IsLocalMode() {
		return false
	}
	target := sanitizeUserIDForPath(userID)
	rec, found := crewOwnerRecordAt(root)
	if !found || !crewLivesOnServer(rec.ProjectID) {
		return false
	}
	for _, id := range rec.Users {
		if id != rec.OwnerID && sanitizeUserIDForPath(id) == target && crewTeamAccountActive(id) {
			return true
		}
	}
	if teamSet != nil {
		return teamSet.hasActiveTeamUserFor(rec, target)
	}
	for _, id := range crewProjectTeamUserIDs(rec) {
		if id != rec.OwnerID && sanitizeUserIDForPath(id) == target && crewTeamAccountActive(id) {
			return true
		}
	}
	return false
}

// crewIsCoOwnerOnly reports whether userID is an active co-owner (excluding Users) of the Crew at root.
func crewIsCoOwnerOnly(root, userID string) bool {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	for _, id := range crewCoOwnersOnly(root) {
		if sanitizeUserIDForPath(id) == sanitizeUserIDForPath(userID) {
			return true
		}
	}
	return false
}

// crewRoleOf is the caller's role in the Crew at root.
func crewRoleOf(root, userID string) string {
	return crewRoleOfWithTeamSet(root, userID, nil)
}

func crewRoleOfWithTeamSet(root, userID string, teamSet *crewCallerTeamProjectSet) string {
	if owner, ok := crewProjectOwnerID(root); ok && owner == sanitizeUserIDForPath(userID) {
		return crewRoleOwner
	}
	if crewIsProjectUserWithTeamSet(root, userID, teamSet) {
		return crewRoleUser
	}
	if crewIsCoOwnerWithTeamSet(root, userID, teamSet) {
		return crewRoleCoOwner
	}
	if crewSharedWithTeamSet(root, userID, teamSet) {
		return crewRoleReader
	}
	return crewRoleNone
}
