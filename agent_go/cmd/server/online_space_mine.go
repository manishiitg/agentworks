package server

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
)

// Called under the registry write lock, including for audience and owner edits.
func validateMineSpaces(records map[string]projectOwnerRecord) error {
	seen := make(map[[2]string]bool)
	for _, rec := range records {
		if rec.MineFor == "" {
			continue
		}
		key := [2]string{rec.OwnerID, rec.MineFor}
		reason := ""
		switch {
		case rec.Product != crewProfileID || rec.OwnerID == "" || rec.ProjectID == "" || !validDirectRemoteProjectID(rec.MineFor):
			reason = "invalid_binding"
		case !rec.Private || len(rec.CoOwners)+len(rec.Users)+len(rec.RunPeople)+len(rec.SharedAgents) > 0:
			reason = "mine_only"
		case seen[key]:
			reason = "duplicate_binding"
		}
		if reason != "" {
			log.Printf("[ONLINE_SPACE] event=refused project=%q actor=%q reason=%s", rec.ProjectID, rec.OwnerID, reason)
			return errors.New("Keep one Just me project per person and project. Move shared items to Team instead.")
		}
		seen[key] = true
	}
	return nil
}

type mineSpaceView struct {
	Account string `json:"account,omitempty"`
	Project string `json:"project"`
	Name    string `json:"name"`
	Created bool   `json:"created"`
}

// Resolve both entry points to the server project's identity. A Mac relay
// is a Team directory, never the online workspace. Never pick the first of
// several legacy links, or mistake a failed lookup for an unlinked project.
func mineSource(c *UserClaims, source, via string) (key, own, reason string) {
	switch via {
	case "mac":
		return "mac:" + source, "", ""
	case "team":
		// A bound Mac without a running Team still has an owner. Never
		// follow dormant Team links or use a former member's access.
		t, err := readCrewTeamOrNew(source, c.UserID)
		if err != nil || !t.member(c.UserID) {
			return "", "", "team_unavailable"
		}
		if !t.On || len(t.Projects) == 0 {
			return "team:" + source, "", ""
		}
		if len(t.Projects) != 1 {
			return "", "", "multiple_links"
		}
		source = t.Projects[0].ProjectID
		if why := teamSpaceRefusal(t, c, source); why != "" {
			return "", "", why
		}
		return source, "", ""
	case "online":
		rec, ok := crewOwnerRecord(source)
		if !ok || !crewServerProjectMaker(source, c.UserID) {
			return "", "", "project_unavailable"
		}
		if rec.OwnerID == c.UserID && len(rec.CoOwners) == 0 && len(rec.Users) == 0 {
			links, complete := scanProjectTeamLinks(source, true)
			if !complete {
				return "", "", "links_unavailable"
			}
			if len(links) == 0 {
				return "", source, ""
			}
		}
		return source, "", ""
	default:
		return "", "", "unknown_source"
	}
}

func mineSpaceName(sourceTitle string) string {
	return strings.TrimSpace(sourceTitle) + " · Just me"
}

func (api *StreamingAPI) handleMineSpace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	source := strings.TrimSpace(mux.Vars(r)["project"])
	c := GetUserFromContext(r.Context())
	create := r.Method == http.MethodPost
	actor := ""
	if c != nil {
		actor = c.UserID
	}
	refuse := func(status int, reason, msg string) {
		logOnChange("mine_refusal|"+actor+"|"+source, "[ONLINE_SPACE] event=refused actor=%q source=%q reason=%s", actor, source, reason)
		externalError(w, status, reason, msg)
	}
	if IsLocalMode() || !websiteDeviceClaims(c) || !validDirectRemoteProjectID(source) || !crewTeamClaims(c, source, create) {
		refuse(403, "account_required", "Use your own signed-in server account and project.")
		return
	}
	macSource, account := source, ""
	if r.URL.Query().Get("via") == "mac" {
		account = actor
		if expected := r.URL.Query().Get("account"); expected != "" && expected != actor {
			refuse(403, "account_changed", "Check your server sign-in and try again.")
			return
		}
	}
	key, own, why := mineSource(c, source, r.URL.Query().Get("via"))
	if why != "" {
		if why == "multiple_links" {
			refuse(409, why, "Ask the Team owner to keep one linked online project.")
			return
		}
		refuse(403, why, "Check your project access and server connection.")
		return
	}
	if own != "" {
		logOnChange("mine_native|"+actor+"|"+own, "[ONLINE_SPACE] event=linked actor=%q project=%q reason=owner_only", actor, own)
		externalJSON(w, mineSpaceView{Project: own, Name: crewTeamProjectName(own)})
		return
	}
	source = key
	if create {
		defer lockPublication("mine:" + actor + ":" + source)()
	}
	records, err := defaultProjectOwners().All()
	if err != nil {
		refuse(503, "registry_unavailable", "Could not check your online projects. Try again.")
		return
	}
	for _, rec := range records {
		if rec.OwnerID != actor || rec.MineFor != source || rec.Product != crewProfileID {
			continue
		}
		if account != "" && !macMineTarget(actor, macSource, rec.ProjectID) {
			refuseMacMine(w)
			return
		}
		if create {
			log.Printf("[ONLINE_SPACE] event=linked actor=%q source=%q project=%q reason=existing_mine", actor, source, rec.ProjectID)
		}
		externalJSON(w, mineSpaceView{Account: account, Project: rec.ProjectID, Name: crewTeamProjectName(rec.ProjectID)})
		return
	}
	// Both a joined Team and a direct online request refer to the same project.
	// Only an unlinked Mac needs to supply its local project title.
	var name string
	if !strings.HasPrefix(source, "mac:") && !strings.HasPrefix(source, "team:") {
		_, title := crewOwnerAndTitle(source)
		name = mineSpaceName(title)
	}
	if !create {
		externalJSON(w, mineSpaceView{Account: account, Name: name})
		return
	}
	var input struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil {
		refuse(400, "invalid_name", "Give the project a name.")
		return
	}
	if name == "" {
		if strings.TrimSpace(input.Name) == "" {
			refuse(400, "missing_source_title", "Open the Mac project and try again.")
			return
		}
		name = mineSpaceName(input.Name)
	}
	if status, msg := projectCreationGate(c, crewProfileID); status != 0 {
		refuse(status, "creation_denied", msg)
		return
	}
	id, err := api.createWorkspace(r.Context(), c, crewProfileID, crewSpec{Name: name}, false, workspaceCreation{MineFor: source})
	if err != nil {
		refuse(409, "creation_failed", "Could not create your Just me project. Check the project name and try again.")
		return
	}
	if account != "" && !macMineTarget(actor, macSource, id) {
		refuseMacMine(w)
		return
	}
	log.Printf("[ONLINE_SPACE] event=created actor=%q source=%q project=%q reason=first_mine title_source=source_project", actor, source, id)
	externalJSON(w, mineSpaceView{Account: account, Project: id, Name: name, Created: true})
}
