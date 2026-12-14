package server

import (
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// App groups in the left menu (#8041, owner-approved mockup 14 Dec): each app shows the agent, workflows and tables it
// uses, read from its saved links (dashboard_app_links.go). The server decides what an app uses; the menu lists those
// parts under the app and leaves linked workflows out of the Workflows section.

type crewAppUse struct {
	Agents    []appChoice `json:"agents"`
	Workflows []string    `json:"workflows"`
	Tables    int         `json:"tables"`
}

const crewAppUsesMax = 200

var crewAppUseID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// GET /api/crew-app-uses?crew_id=<project>&apps=<id,id,...>
func (api *StreamingAPI) handleCrewAppUses(w http.ResponseWriter, r *http.Request) {
	if api.projectActions == nil || api.projectActions.registry == nil {
		http.Error(w, "Project services are unavailable", 503)
		return
	}
	caller := GetUserIDFromContext(r.Context())
	claims := GetUserFromContext(r.Context())
	if caller == "" || claims == nil || userAccessForClaims(claims).Disabled {
		http.Error(w, "Sign in to open this project.", 401)
		return
	}
	profile, err := api.projectActions.registry.Resolve("work", 0, caller)
	if err != nil {
		http.Error(w, "Project is unavailable", 404)
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("crew_id"))
	project, err := resolveCrewProjectBinding(r.Context(), caller, profile, projectID, "")
	if err != nil {
		logOnChange("app_uses_refused:"+caller+":"+projectID, "[SIDEBAR] event=app_uses_refused project=%s user=%s reason=project_unavailable", projectID, caller)
		http.Error(w, "This project is unavailable. Open a project shared with you.", 403)
		return
	}
	root := project.Binding.WorkspacePath
	if isExternalCrewDirectCall(r.Context()) && !api.externalCrewReferenceAllowed(r.Context(), claims, root, false) {
		http.Error(w, "This project is outside the connection's access.", 403)
		return
	}
	// Behind the app_groups flag (#8043): off, there are no groups and the menu lists apps and workflows as before.
	if !featureflags.On("app_groups") {
		featureFlagRefused("app_groups", "app_uses")
		writeAIJSON(w, map[string]any{"apps": map[string]crewAppUse{}})
		return
	}
	var ids []string
	for _, id := range strings.Split(r.URL.Query().Get("apps"), ",") {
		if id = strings.TrimSpace(id); crewAppUseID.MatchString(id) && !appSelected(ids, id) && len(ids) < crewAppUsesMax {
			ids = append(ids, id)
		}
	}
	apps := map[string]crewAppUse{}
	var agentNames map[string]string
	for _, id := range ids {
		links, _, e := readAppLinks(projectID, id)
		if e != nil {
			logOnChange("app_uses_unreadable:"+projectID+":"+id, "[SIDEBAR] event=app_group project=%s app=%s reason=links_unreadable", projectID, id)
			continue
		}
		use := crewAppUse{Agents: []appChoice{}, Workflows: append([]string{}, links.Workflows...), Tables: len(links.Tables)}
		if len(links.Agents) > 0 && agentNames == nil {
			agentNames = map[string]string{}
			choices, e := appAgents(r.Context(), caller, dashboardTarget{Root: root, Kind: "crew", ID: projectID})
			if e != nil {
				logOnChange("app_uses_agents:"+projectID, "[SIDEBAR] event=app_group project=%s reason=agents_unavailable", projectID)
			}
			for _, c := range choices {
				agentNames[c.ID] = c.Name
			}
		}
		missing := 0
		for _, tab := range links.Agents {
			if name, ok := agentNames[tab]; ok {
				use.Agents = append(use.Agents, appChoice{tab, name})
			} else {
				missing++ // a linked chat that was deleted or is not visible to this person is left out
			}
		}
		sort.Strings(use.Workflows)
		apps[id] = use
		logOnChange("app_group:"+projectID+":"+id, "[SIDEBAR] event=app_group project=%s app=%s agents=%d agents_missing=%d workflows=%d tables=%d", projectID, id, len(use.Agents), missing, len(use.Workflows), use.Tables)
	}
	writeAIJSON(w, map[string]any{"apps": apps})
}
