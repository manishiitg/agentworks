package server

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"
)

// Co-owners and Users of a server project, as the one People list changes them (crew_project_people.go, owner 14 Dec,
// #7981). Co-owners build the project like its main owner and change everything (owner, 21 Nov; crew_co_owners.go).
// Users (Members) work in it through chat with the setup the owners made and cannot change that setup (owner, 25 Nov;
// crew_setup_lock.go). The People list (team_sync people, the Team tab) is the only way in; these writers keep the
// Vault, running sessions and logs in step with the owner record.

const crewOwnersServerOnly = "Only a project on the server has co-owners and users. People work on a Mac project with you through its Team."

// changeCrewTeamUsers adds a Team the owner or a co-owner is in to the project's Users, or removes one (#4087). The Team record keeps
// it (changeCrewTeamProject), with the same checks the Team panel's Remove uses.
func (api *StreamingAPI) changeCrewTeamUsers(claims *UserClaims, root, ownerID, action, team string) (int, string, string) {
	rec, found := crewOwnerRecordAt(root)
	if !found || !crewLivesOnServer(rec.ProjectID) {
		return http.StatusConflict, "mac_crew", crewOwnersServerOnly
	}
	team = strings.TrimSpace(team)
	if team == "" {
		return http.StatusBadRequest, "invalid_arguments", "Pick the Team."
	}
	verb := strings.TrimPrefix(action, "team_")
	if _, status, code, refusal := changeCrewTeamProject(team, claims.UserID, verb, rec.ProjectID); refusal != "" {
		return status, code, refusal
	}
	if verb == "remove" {
		if t, err := readCrewTeam(team); err == nil {
			for _, id := range append([]string{t.OwnerID}, crewTeamJoinedPeople(t)...) {
				if !crewIsProjectUser(root, id) && !crewIsCoOwner(root, id) {
					api.stopRemovedOwnerSessions(id, root)
				}
			}
		}
	}
	log.Printf("[CREW_OWNERS] project=%s event=%s team=%s by=%s", rec.ProjectID, action, team, logUsernameForUserID(claims.UserID))
	return 0, "", ""
}

// resolveCrewPerson finds one active account by email or user id.
func resolveCrewPerson(value string) (runSharePerson, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return runSharePerson{}, false
	}
	dir, _ := readUserDirectoryFile()
	if people, _ := resolveShareEmails(dir, []string{value}); len(people) == 1 {
		return people[0], true
	}
	if dir != nil {
		if user := dir.byID(value); user != nil && !user.Disabled {
			return runSharePerson{ID: user.ID, Email: user.Email, Username: user.Username}, true
		}
	}
	return runSharePerson{}, false
}

// changeCrewUsers adds or removes a User, or sets a User's extra locked paths (who may: see the switch below).
func (api *StreamingAPI) changeCrewUsers(claims *UserClaims, root, ownerID, action, who string, lockedPaths []string) (int, string, string) {
	id, ok := projectIdentityOf(root)
	if !ok || !isProjectProfileID(id.Product) {
		return http.StatusConflict, "unsupported", crewOwnersServerOnly
	}
	rec, found := defaultProjectOwners().Lookup(id.Product, id.Folder)
	if !found || !crewLivesOnServer(rec.ProjectID) {
		return http.StatusConflict, "mac_crew", crewOwnersServerOnly
	}
	target, ok := resolveCrewPerson(who)
	if !ok {
		return http.StatusNotFound, "not_found", "That person hasn't signed in to this server yet. Ask them to sign in once, then add them."
	}
	// Who changes Members (owner, 14 Dec, #7981): everyone in the project adds and removes Members, as on a Mac, and
	// anyone leaves; only the owner turns a co-owner back into a Member; the owner and co-owners set locked files.
	owner := crewProjectOwnedByCallerStrict(claims.UserID, root)
	switch {
	case action == "user_files" && !owner && !crewIsCoOwnerOnly(root, claims.UserID):
		return http.StatusForbidden, "owner_only", "Only the project's owner and co-owners set the files a Member can't change. Ask " + crewOwnerDisplayName(ownerID) + "."
	case action == "user_add" && !owner && crewIsCoOwnerOnly(root, target.ID):
		return http.StatusForbidden, "owner_only", "Only the project's owner makes a co-owner a member again. Ask " + crewOwnerDisplayName(ownerID) + "."
	case !owner && sanitizeUserIDForPath(target.ID) != sanitizeUserIDForPath(claims.UserID) && !crewServerProjectMaker(rec.ProjectID, claims.UserID):
		return http.StatusForbidden, "not_in_project", "Only people who work in this project add or remove its Members. Ask " + crewOwnerDisplayName(ownerID) + "."
	}
	name := firstNonEmptyTrimmed(target.Username, target.Email)
	if sanitizeUserIDForPath(target.ID) == sanitizeUserIDForPath(ownerID) {
		return http.StatusConflict, "creator", "The project's owner builds it and cannot be a user."
	}
	if action == "user_add" && !crewTeamAccountActive(target.ID) {
		return http.StatusConflict, "inactive", name + " can't use projects on this server. Ask an admin to give them project access first."
	}
	storedID := target.ID
	for _, existing := range rec.Users {
		if sanitizeUserIDForPath(existing) == sanitizeUserIDForPath(target.ID) {
			storedID = existing
		}
	}
	var changed bool
	var err error
	switch action {
	case "user_add":
		changed, err = defaultProjectOwners().AddUser(id.Product, id.Folder, target.ID)
	case "user_remove":
		changed, err = defaultProjectOwners().RemoveUser(id.Product, id.Folder, storedID)
	case "user_files":
		if !crewIsProjectUser(root, target.ID) {
			return http.StatusNotFound, "not_user", name + " is not a user of this project. Add them as a user first."
		}
		changed, err = true, defaultProjectOwners().SetUserLockedPaths(id.Product, id.Folder, storedID, cleanCrewLockedPaths(lockedPaths))
	default:
		return http.StatusBadRequest, "invalid_arguments", "action must be user_add, user_remove or user_files."
	}
	if err != nil {
		log.Printf("[CREW_OWNERS] project=%s event=failed action=%s reason=%q", rec.ProjectID, action, err.Error())
		return http.StatusInternalServerError, "failed", "The change could not be saved. Try again."
	}
	log.Printf("[CREW_OWNERS] project=%s event=%s user=%s locked_paths=%d by=%s changed=%t", rec.ProjectID, action, logUsernameForUserID(target.ID), len(lockedPaths), logUsernameForUserID(claims.UserID), changed)
	if changed && action != "user_files" {
		if action == "user_remove" {
			api.stopRemovedOwnerSessions(target.ID, root)
		}
		// Moving someone from co-owner to user also takes them off the Crew vault's owners.
		if vaultConfigured() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			if _, err := api.ensureCrewVault(ctx, rec.ProjectID); err != nil {
				log.Printf("[CREW_VAULT] project=%s owners not updated after %s, queued: %v", rec.ProjectID, action, err)
				api.requestCrewVault(rec.ProjectID)
			}
			cancel()
		}
	}
	return 0, "", ""
}

// changeCrewOwners adds or removes a co-owner (the owner; a co-owner may leave). It returns 0, or a refusal (status,
// code, plain message).
func (api *StreamingAPI) changeCrewOwners(claims *UserClaims, root, ownerID, action, email string) (int, string, string) {
	id, ok := projectIdentityOf(root)
	if !ok || !isProjectProfileID(id.Product) {
		return http.StatusConflict, "unsupported", crewOwnersServerOnly
	}
	rec, found := defaultProjectOwners().Lookup(id.Product, id.Folder)
	if !found || !crewLivesOnServer(rec.ProjectID) {
		return http.StatusConflict, "mac_crew", crewOwnersServerOnly
	}
	if email == "" {
		return http.StatusBadRequest, "invalid_arguments", "Give the person's email."
	}
	target, found := resolveCrewPerson(email)
	if !found {
		return http.StatusNotFound, "not_found", "That person hasn't signed in to this server yet. Ask them to sign in once, then add them."
	}
	// Only the owner adds or removes co-owners; a co-owner may leave (#7981).
	leaving := action == "remove" && sanitizeUserIDForPath(target.ID) == sanitizeUserIDForPath(claims.UserID)
	if !leaving && !crewProjectOwnedByCallerStrict(claims.UserID, root) {
		return http.StatusForbidden, "owner_only", "Only the project's owner adds or removes co-owners. Ask " + crewOwnerDisplayName(ownerID) + "."
	}
	if action == "add" && !crewTeamAccountActive(target.ID) {
		return http.StatusConflict, "inactive", firstNonEmptyTrimmed(target.Username, target.Email) + " can't use projects on this server, so they can't be a co-owner. Ask an admin to give them project access first."
	}
	if sanitizeUserIDForPath(target.ID) == sanitizeUserIDForPath(ownerID) {
		if action == "remove" {
			return http.StatusConflict, "creator", "The project's owner cannot be removed."
		}
		return 0, "", ""
	}
	var changed bool
	var err error
	if action == "add" {
		changed, err = defaultProjectOwners().AddCoOwner(id.Product, id.Folder, target.ID)
	} else {
		changed, err = defaultProjectOwners().RemoveCoOwner(id.Product, id.Folder, target.ID)
	}
	if err != nil {
		log.Printf("[CREW_OWNERS] project=%s event=failed action=%s reason=%q", rec.ProjectID, action, err.Error())
		return http.StatusInternalServerError, "failed", "The co-owners could not be changed. Try again."
	}
	log.Printf("[CREW_OWNERS] project=%s event=%s co_owner=%s by=%s changed=%t", rec.ProjectID, action, logUsernameForUserID(target.ID), logUsernameForUserID(claims.UserID), changed)
	if action == "remove" && changed {
		api.stopRemovedOwnerSessions(target.ID, root)
	}
	if changed && vaultConfigured() {
		// The Crew vault's owners follow at once, so a removed co-owner cannot change its keys afterwards. One Vault write
		// for one person's action; on failure the background queue tries again.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		if _, err := api.ensureCrewVault(ctx, rec.ProjectID); err != nil {
			log.Printf("[CREW_VAULT] project=%s owners not updated after %s, queued: %v", rec.ProjectID, action, err)
			api.requestCrewVault(rec.ProjectID)
		}
		cancel()
	}
	return 0, "", ""
}

// crewOwnerNamesFor names a server Crew's owner and co-owners (not its Users) other than the viewer, for the side panel's line.
func crewOwnerNamesFor(projectID, viewer string) []string {
	root := crewProjectRootByID(projectID)
	if root == "" {
		return nil
	}
	names := []string{}
	owner := ownerOfCrewProjectID(projectID)
	for _, id := range append([]string{owner}, crewCoOwnersOnly(root)...) {
		if id == "" || sanitizeUserIDForPath(id) == sanitizeUserIDForPath(viewer) {
			continue
		}
		names = append(names, crewOwnerDisplayName(id))
	}
	return names
}
