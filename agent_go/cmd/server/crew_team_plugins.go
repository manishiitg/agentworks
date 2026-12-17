package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

type teamPluginRow struct {
	catalogPluginRef
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Notice  string `json:"notice,omitempty"`
}

// The account ledger records explicit shares and dismissed releases.
// Earlier shares are discovered on demand, without backfilling events.
var teamPluginMu sync.Mutex

func teamPluginNotices(person string, update func(map[string]string) bool) error {
	root, err := crewroot.StateRoot()
	if err != nil || root == "" {
		return fmt.Errorf("Could not open plugin notices")
	}
	dir := filepath.Join(root, "team-share-notices")
	file := filepath.Join(dir, sanitizeUserIDForPath(person)+".json")
	teamPluginMu.Lock()
	defer teamPluginMu.Unlock()
	pending := map[string]string{}
	raw, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(raw, &pending)
	}
	if pending == nil || err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("Could not read plugin notices")
	}
	if update(pending) {
		if os.MkdirAll(dir, 0700) != nil || fsutil.WriteJSONAtomic(file, pending, 0600) != nil {
			return fmt.Errorf("Could not save plugin notices")
		}
	}
	return nil
}

// Compare actual recipients across overlapping Team audiences. A fresh
// share after removal gets a new ID even if neither laptop polled in between.
func recordTeamPluginShare(before, after companyskills.SkillSummary) {
	wasCompany := before.Slug != "" && before.Access == companyskills.AccessCompany
	isCompany := after.Slug != "" && after.Access == companyskills.AccessCompany
	sameRecipients := wasCompany == isCompany && slices.Equal(before.AllowedTeams, after.AllowedTeams)
	if sameRecipients && before.IsPlugin() == after.IsPlugin() && slices.Equal(before.AllowedUsers, after.AllowedUsers) {
		// Still push a live Team update when a shared plugin/skill publishes a new version
		// so connected laptops immediately see "Update available" without manual refresh (#8688).
		if before.Version != "" && after.Version != "" && before.Version != after.Version && len(after.AllowedTeams) > 0 {
			pushed := 0
			for _, id := range after.AllowedTeams {
				if t, err := readCrewTeamRecord(id); err == nil && t.On {
					pushCrewTeamRecordChangedForce(t)
					pushed++
				}
			}
			if pushed > 0 {
				log.Printf("[TEAM_SETUP] event=plugin_version_pushed slug=%s version=%s teams=%d", after.Slug, after.Version, pushed)
			}
		}
		return
	}
	old, current := map[string]bool{}, map[string]bool{}
	if wasCompany || isCompany {
		directory, err := loadUserDirectory()
		if err != nil || directory == nil {
			log.Printf("[TEAM_SETUP] event=plugin_notice_failed reason=directory_unavailable")
			return
		}
		for _, u := range directory.Users {
			if u.Disabled || u.ID == "" {
				continue
			}
			if wasCompany {
				old[u.ID] = true
			}
			if isCompany {
				current[u.ID] = true
			}
		}
	}
	teams := map[string]crewTeam{}
	for _, id := range append(slices.Clone(before.AllowedTeams), after.AllowedTeams...) {
		if _, ok := teams[id]; ok {
			continue
		}
		t, err := readCrewTeamRecord(id)
		if err != nil || !t.On {
			continue
		}
		teams[id] = t
		for _, person := range crewTeamPeople(id) {
			if slices.Contains(before.AllowedTeams, id) {
				old[person] = true
			}
			if slices.Contains(after.AllowedTeams, id) {
				current[person] = true
			}
		}
	}
	slug := firstNonEmptyTrimmed(after.Slug, before.Slug)
	// Include direct grants in the recipient union without announcing
	// them as Team shares. Only committed losses create withdrawal events.
	for person := range current {
		if !old[person] {
			old[person] = false
		}
	}
	for _, person := range append(slices.Clone(before.AllowedUsers), after.AllowedUsers...) {
		if !old[person] {
			old[person] = false
		}
	}
	for person, had := range old {
		if person == "" {
			continue
		}
		hadAccess := before.IsPlugin() && person != before.PublishedBy && (had || slices.Contains(before.AllowedUsers, person))
		hasAccess := after.IsPlugin() && (current[person] || slices.Contains(after.AllowedUsers, person))
		if had == current[person] && hadAccess == hasAccess {
			continue
		}
		err := teamPluginNotices(person, func(pending map[string]string) bool {
			key := withdrawalPrefix(person) + slug
			changed := false
			eligible := "eligible:" + key
			if hadAccess && !hasAccess {
				delete(pending, eligible)
				if pending[key] == "" {
					pending[key] = uuid.NewString()
				}
				changed = true
			} else if hasAccess && person != after.PublishedBy {
				delete(pending, key)
				pending[eligible] = "1"
				changed = true
			}
			if had == current[person] {
				return changed
			}
			dismissed := "dismissed:" + slug
			hadDismissal := pending[dismissed] != ""
			delete(pending, dismissed)
			if !current[person] || person == after.PublishedBy || person == after.UpdatedBy {
				if pending[slug] == "" {
					return hadDismissal || changed
				}
				delete(pending, slug)
			} else {
				pending[slug] = uuid.NewString()
			}
			return true
		})
		if err != nil {
			log.Printf("[TEAM_SETUP] event=plugin_notice_failed person=%q reason=ledger_write", person)
		}
	}
	for _, team := range teams {
		pushCrewTeamRecordChangedForce(team)
	}
	log.Printf("[TEAM_SETUP] event=plugin_share teams=%d recipients=%d", len(teams), len(current))
}

// Bind a dismissal to one recipient, share and release, including when
// someone joins after publication and has no explicit share event.
func pluginNoticeID(person, slug, version, event string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(person+"\x00"+slug+"\x00"+version+"\x00"+event)).String()
}

func crewTeamPlugins(team crewTeam, person, dismiss string) (any, error) {
	project := team.ProjectID
	if !team.On || !team.member(person) {
		return nil, fmt.Errorf("Join this Team to see its plugins")
	}
	store, err := companySkillsStore()
	if err != nil {
		return nil, fmt.Errorf("Could not check shared plugins")
	}
	items, err := store.ListFor(companyskills.Actor{UserID: person, TeamIDs: []string{project}}, "")
	if err != nil {
		return nil, fmt.Errorf("Could not list shared plugins")
	}
	rows := []teamPluginRow{}
	err = teamPluginNotices(person, func(notices map[string]string) bool {
		changed := false
		for _, item := range items {
			if !slices.Contains(item.AllowedTeams, project) || item.Slug == "" || item.Version == "" {
				continue
			}

			event := notices[item.Slug]
			if event != "" {
				event = pluginNoticeID(person, item.Slug, item.Version, event)
			}
			if event != "" && event == dismiss {
				delete(notices, item.Slug)
				notices["dismissed:"+item.Slug] = item.Version
				event = ""
				changed = true
			}
			rows = append(rows, teamPluginRow{catalogReference(item), item.Name, item.CatalogVersion(), event})
		}
		return changed
	})
	if err != nil {
		return nil, err
	}
	pending := 0
	for _, row := range rows {
		if row.Notice != "" {
			pending++
		}
	}
	logOnChange("team_plugins|"+project+"|"+person, "[TEAM_SETUP] event=plugins project=%q person=%q count=%d pending=%d", project, person, len(rows), pending)
	return map[string]any{"plugins": rows}, nil
}

type pluginNoticeRequest struct {
	Workspace string `json:"workspace_path,omitempty"`
	Project   string `json:"project,omitempty"`
	Dismiss   string `json:"dismiss,omitempty"`
}

type chatPluginNotice struct {
	catalogPluginRef
	Name        string `json:"name"`
	Notice      string `json:"notice"`
	Audience    string `json:"audience"`
	Description string `json:"description,omitempty"`
	Publisher   string `json:"publisher,omitempty"`
}

// Resolve the workspace's actual company and Team on every read and dismissal.
// A Team grant in a different project or a direct grant isn't a chat notice.
func (api *StreamingAPI) handlePluginNotices(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(200)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	claims := GetUserFromContext(r.Context())
	var in pluginNoticeRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in) != nil {
		externalError(w, 400, "invalid_request", "Choose a project")
		return
	}
	if claims == nil || claims.UserID == "" || !crewTeamClaims(claims, in.Project, in.Dismiss != "") {
		externalError(w, 403, "login_required", "Open your own project")
		return
	}
	if IsLocalMode() {
		conn, ok, _ := companySkillsRemoteServerFor(claims.UserID, in.Workspace)
		if !ok {
			externalJSON(w, map[string]any{"notices": []chatPluginNotice{}})
			return
		}
		paired, found, err := pairedServerCrewFor(claims.UserID, in.Workspace)
		in.Project = ""
		if err == nil && found && paired.conn.ID == conn.ID {
			in.Project = paired.crewID
		}
		in.Workspace = ""
		code, body, err := remoteCompanySkillsDo(r.Context(), claims.UserID, conn, http.MethodPost, "/api/company-skills/notices", in, remoteCompanySkillsTimeout)
		var out struct {
			Notices []chatPluginNotice `json:"notices"`
		}
		if err != nil || code != 200 || json.Unmarshal(body, &out) != nil {
			externalError(w, 502, "company_unavailable", "Reconnect and try again")
			return
		}
		externalJSON(w, out)
		return
	}
	actor := companySkillActor(r.Context(), false)
	// Company visibility is not a reason to advertise in a personal chat.
	// Resolve membership once for both Team and Company cards.
	var teams []string
	if in.Project != "" {
		for _, id := range actor.TeamIDs {
			t, e := readCrewTeamRecord(id)
			if e == nil && t.On && t.member(actor.UserID) && (id == in.Project || t.hasProject(in.Project)) {
				teams = append(teams, id)
			}
		}
	}
	if len(teams) == 0 {
		logOnChange("plugin_chat|"+actor.UserID+"|"+in.Project, "[TEAM_SETUP] event=chat_notices person=%q project=%q count=0 reason=no_active_team", actor.UserID, in.Project)
		externalJSON(w, map[string]any{"notices": []chatPluginNotice{}})
		return
	}
	store, err := companySkillsStore()
	if err != nil {
		externalError(w, 503, "catalog_unavailable", "Try again later")
		return
	}
	items, err := store.ListFor(actor, "")
	if err != nil {
		externalError(w, 503, "catalog_unavailable", "Try again later")
		return
	}
	rows := []chatPluginNotice{}
	err = teamPluginNotices(actor.UserID, func(pending map[string]string) bool {
		changed := false
		for _, item := range items {
			if item.Slug == "" || item.Version == "" || item.PublishedBy == actor.UserID || pending["dismissed:"+item.Slug] == item.Version {
				continue
			}
			audience := "Company"
			if item.Access != companyskills.AccessCompany {
				if !slices.ContainsFunc(item.AllowedTeams, func(id string) bool { return slices.Contains(teams, id) }) {
					continue
				}
				audience = "Team"
			}
			event := pluginNoticeID(actor.UserID, item.Slug, item.Version, pending[item.Slug])
			if event == in.Dismiss {
				pending["dismissed:"+item.Slug] = item.Version
				delete(pending, item.Slug)
				changed = true
				continue
			}

			rows = append(rows, chatPluginNotice{catalogReference(item), item.Name, event, audience, item.Description, item.PublishedByName})
		}
		return changed
	})
	if err != nil {
		externalError(w, 503, "notice_unavailable", "Try again later")
		return
	}
	logOnChange("plugin_chat|"+actor.UserID+"|"+in.Project, "[TEAM_SETUP] event=chat_notices person=%q project=%q count=%d", actor.UserID, in.Project, len(rows))
	externalJSON(w, map[string]any{"notices": rows})
}
