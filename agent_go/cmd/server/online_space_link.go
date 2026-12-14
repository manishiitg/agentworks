package server

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gorilla/mux"
	"log"
	"net/http"
	"slices"
)

type spaceLinkReview struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Space    string   `json:"space"`
	People   []string `json:"people"`
	Replaces []string `json:"replaces,omitempty"`
	Key      string   `json:"key,omitempty"`
	Owner    string   `json:"owner,omitempty"`
}

func reviewSpaceLink(t crewTeam, actor, id string) (spaceLinkReview, error) {
	rec, ok := crewOwnerRecord(id)
	if !ok || !t.On || !t.member(actor) || id == t.ProjectID || !crewLivesOnServer(id) || !crewServerProjectMaker(id, actor) || rec.MineFor != "" {
		return spaceLinkReview{}, errors.New("Choose a project you work in on this server.")
	}
	row := spaceLinkReview{ID: id, Name: crewTeamProjectName(id), Space: "mine"}
	if rec.OwnerID != actor {
		row.Owner = crewOwnerDisplayName(rec.OwnerID)
		return row, nil
	}
	links, complete := scanProjectTeamLinks(id, true)
	if !complete {
		return row, errors.New("Could not check Team links. Try again.")
	}
	ids := []string{actor}
	var previous []string
	if len(rec.CoOwners)+len(rec.Users)+len(links) > 0 {
		row.Space = "team"
		ids = append(projectAgentAudience(id), t.OwnerID)
		ids = append(ids, crewTeamJoinedPeople(t)...)
		for _, p := range t.Projects {
			previous = append(previous, p.ProjectID)
			if p.ProjectID != id {
				row.Replaces = append(row.Replaces, crewTeamProjectName(p.ProjectID))
			}
		}
	} else if !rec.Private || len(rec.RunPeople)+len(rec.SharedAgents)+len(rec.Bots) > 0 {
		return row, errors.New("Only a project with no other access can be Just me.")
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for _, person := range ids {
		row.People = append(row.People, crewOwnerDisplayName(person))
	}
	raw, _ := json.Marshal([]any{t.ProjectID, id, actor, row.Space, ids, previous})
	row.Key = fmt.Sprintf("%x", sha256.Sum256(raw))
	return row, nil
}

func bindExistingMine(t crewTeam, actor, id string) error {
	defer lockPublication("space-link:" + id)()
	key, _, why := mineSource(&UserClaims{UserID: actor}, t.ProjectID, "team")
	if why != "" || key == "" || key == id {
		return errors.New("Check this Team's online project first.")
	}
	rec, ok := crewOwnerRecord(id)
	if !ok {
		return errors.New("Project unavailable.")
	}
	return defaultProjectOwners().modify(func(records map[string]projectOwnerRecord) (bool, error) {
		k := projectOwnerKey(crewProfileID, rec.Folder)
		current := records[k]
		if current.ProjectID != id || current.OwnerID != actor || current.MineFor != "" {
			return false, errors.New("Project changed. Review again.")
		}
		current.MineFor = key
		records[k] = current
		return true, nil
	})
}

func (api *StreamingAPI) handleSpaceLink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c := GetUserFromContext(r.Context())
	team := mux.Vars(r)["project"]
	var in struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	actor := ""
	if c != nil {
		actor = c.UserID
	}
	fail := func(why, msg string) {
		log.Printf("[ONLINE_SPACE] event=refused team=%q actor=%q project=%q reason=%s", team, actor, in.ID, why)
		externalError(w, 409, why, msg)
	}
	if IsLocalMode() || !websiteDeviceClaims(c) || !crewTeamClaims(c, team, true) {
		fail("account_required", "Use your signed-in Team server.")
		return
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil {
		fail("invalid_request", "Choose a project.")
		return
	}
	t, err := readCrewTeam(team)
	if err != nil || !t.On || !t.member(actor) {
		fail("not_member", "Join the Team first.")
		return
	}
	if in.ID == "" {
		records, err := defaultProjectOwners().All()
		if err != nil {
			fail("registry_unavailable", "Try again.")
			return
		}
		rows := []spaceLinkReview{}
		for _, rec := range records {
			if rec.Product != crewProfileID || rec.ProjectID == "" || t.hasProject(rec.ProjectID) {
				continue
			}
			row, e := reviewSpaceLink(t, actor, rec.ProjectID)
			if e == nil {
				rows = append(rows, row)
			}
		}
		externalJSON(w, rows)
		return
	}
	row, err := reviewSpaceLink(t, actor, in.ID)
	if err != nil || row.Key == "" || row.Key != in.Key {
		fail("review_changed", "Only the main owner can link this project. Check access and review again.")
		return
	}
	if row.Space == "mine" {
		if err := bindExistingMine(t, actor, in.ID); err != nil {
			fail("mine_unavailable", "Check whether you already have a Just me project.")
			return
		}
	} else {
		_, status, code, msg := changeCrewTeamProjectReviewed(team, actor, "replace", in.ID, in.Key)
		if status != 0 {
			fail(code, msg)
			return
		}
	}
	log.Printf("[ONLINE_SPACE] event=linked team=%q actor=%q project=%q space=%s reason=reviewed", team, actor, in.ID, row.Space)
	externalJSON(w, row)
}
