package server

import (
	"context"
	"log"
	"slices"
	"sort"
	"strings"
)

// mentionPickerItem is a single server-decided row in the composer's # picker (#7862).
type mentionPickerItem struct {
	ID          string `json:"id"`
	Target      string `json:"target"`
	Kind        string `json:"kind"` // "own_agent" | "team_member" | "team_agent" | "linked_agent" | "org_agent"
	Name        string `json:"name"`
	Purpose     string `json:"purpose,omitempty"`
	Owner       string `json:"owner,omitempty"`
	OwnerID     string `json:"owner_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	DeviceID    string `json:"device_id,omitempty"`
	MachineName string `json:"machine_name,omitempty"`
	// Place and MachineKind say where the agent runs ("server", "mac"), for the row's icon.
	Place        string `json:"place,omitempty"`
	MachineKind  string `json:"machine_kind,omitempty"`
	Icon         string `json:"icon,omitempty"`
	ChatID       string `json:"chat_id,omitempty"`
	AgentID      string `json:"agent_id,omitempty"`
	Online       bool   `json:"online,omitempty"`
	IsMain       bool   `json:"is_main,omitempty"`
	SharedAgents int    `json:"shared_agents,omitempty"`
	// Teams lists the Team names a person shares with the viewer (team_member rows only).
	Teams []string `json:"teams,omitempty"`
}

// mentionPickerLinkedGroup is a separate # picker group for one explicitly linked project.
// Linked groups contain specific agents only (Main first); never people from another project.
type mentionPickerLinkedGroup struct {
	ProjectID   string              `json:"project_id"`
	ProjectName string              `json:"project_name"`
	DeviceID    string              `json:"device_id,omitempty"`
	MachineName string              `json:"machine_name,omitempty"`
	Agents      []mentionPickerItem `json:"agents"`
}

// mentionPickerSearchHint is returned when a # search has no match in this
// project or its linked projects, but matches an agent in another project the
// caller can already open (#7892). Never exposes projects the viewer cannot open.
type mentionPickerSearchHint struct {
	AgentName     string `json:"agent_name"`
	ProjectID     string `json:"project_id"`
	ProjectName   string `json:"project_name"`
	WorkspacePath string `json:"workspace_path,omitempty"`
	CanLink       bool   `json:"can_link"`
	OwnerName     string `json:"owner_name,omitempty"`
}

// mentionPickerPayload is the server-decided ordered structure rendered verbatim by the # picker.
type mentionPickerPayload struct {
	ProjectID      string                     `json:"project_id"`
	CanLink        bool                       `json:"can_link"`
	OwnerName      string                     `json:"owner_name,omitempty"`
	FooterHint     string                     `json:"footer_hint"`
	OwnAgents      []mentionPickerItem        `json:"own_agents"`
	TeamMembers    []mentionPickerItem        `json:"team_members"`
	TeamAgents     []mentionPickerItem        `json:"team_agents"`
	OrgAgents      []mentionPickerItem        `json:"org_agents,omitempty"`
	LinkedProjects []mentionPickerLinkedGroup `json:"linked_projects"`
	SearchHint     *mentionPickerSearchHint   `json:"search_hint,omitempty"`
}

func isMentionableAgentRow(row map[string]interface{}) bool {
	if row == nil {
		return false
	}
	kind := stringField(row["kind"])
	if kind == "crew" || kind == "goal" || kind == "crew_agent" {
		return false
	}
	if row["hidden"] == true || row["function_agent"] == true {
		return false
	}
	return firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"])) != ""
}

// mentionRowMessageable reports whether the viewer can message this agent row.
// A teammate's Team agent is read only (#8179): it never appears in #, which
// lists only agents the viewer can actually hand work to (Shared, with a card).
func mentionRowMessageable(row map[string]interface{}) bool {
	if row["yours"] == true {
		return true
	}
	can, ok := row["can_message"].(bool)
	return !ok || can
}

func isMainChatMentionRow(row map[string]interface{}) bool {
	chatID := strings.ToLower(strings.TrimSpace(stringField(row["chat_id"])))
	if chatID == "main" || strings.HasSuffix(chatID, ":main") || chatID == "default" {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(firstNonEmptyTrimmed(stringField(row["name"]), stringField(row["label"]))))
	return name == "main" || strings.HasSuffix(name, " (default)") || strings.HasSuffix(name, " (main)")
}

func mentionRowToItem(row map[string]interface{}, kind, projectID, projectName, deviceID, machineName string) mentionPickerItem {
	target := firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"]))
	id := firstNonEmptyTrimmed(stringField(row["id"]), target)
	name := mentionRowDisplayName(row)
	online, _ := row["online"].(bool)
	return mentionPickerItem{
		ID:          id,
		Target:      target,
		Kind:        kind,
		Name:        name,
		Purpose:     stringField(row["purpose"]),
		Owner:       stringField(row["owner"]),
		OwnerID:     stringField(row["owner_id"]),
		ProjectID:   firstNonEmptyTrimmed(projectID, stringField(row["crew_id"]), stringField(row["team_project_id"])),
		ProjectName: firstNonEmptyTrimmed(projectName, stringField(row["crew_name"]), stringField(row["team_name"])),
		DeviceID:    firstNonEmptyTrimmed(deviceID, stringField(row["device_id"])),
		MachineName: firstNonEmptyTrimmed(machineName, stringField(row["machine_name"])),
		Place:       stringField(row["place"]),
		MachineKind: stringField(row["machine_kind"]),
		Icon:        stringField(row["icon"]),
		ChatID:      stringField(row["chat_id"]),
		AgentID:     stringField(row["agent_id"]),
		Online:      online,
		IsMain:      isMainChatMentionRow(row),
	}
}

// mentionRowDisplayName names a row for #. An untitled helper chat is
// registered under its project's name; show it as "<parent> · helper" instead,
// so several helpers never collapse into identical project-named rows.
func mentionRowDisplayName(row map[string]interface{}) string {
	name := firstNonEmptyTrimmed(stringField(row["name"]), stringField(row["label"]), stringField(row["agent_name"]), "Agent")
	parent := strings.TrimSpace(stringField(row["parent"]))
	project := strings.TrimSpace(stringField(row["crew_name"]))
	if parent == "" || project == "" {
		return name
	}
	bare := strings.TrimSpace(name)
	if i := strings.Index(bare, " ("); i > 0 && strings.HasSuffix(bare, ")") {
		bare = strings.TrimSpace(bare[:i]) // strip a clash suffix like " (app-…)"
	}
	if strings.EqualFold(bare, project) {
		return parent + " · helper"
	}
	return name
}

func sortMentionAgentItems(items []mentionPickerItem) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].IsMain != items[j].IsMain {
			return items[i].IsMain
		}
		if items[i].Online != items[j].Online {
			return items[i].Online
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
}

func mentionItemMatchesQuery(item mentionPickerItem, q string) bool {
	if q == "" {
		return true
	}
	hay := strings.ToLower(strings.Join([]string{
		item.Name,
		item.Purpose,
		item.Owner,
		item.ProjectName,
		item.MachineName,
		strings.Join(item.Teams, " "),
	}, " "))
	return strings.Contains(hay, q)
}

func mentionRowMatchesCurrentChat(row map[string]interface{}, currentChat string) bool {
	if currentChat == "" {
		return false
	}
	c := strings.ToLower(strings.TrimSpace(currentChat))
	if c == "" {
		return false
	}
	for _, field := range []string{
		stringField(row["chat_id"]),
		stringField(row["target"]),
		stringField(row["id"]),
		stringField(row["conversation_id"]),
	} {
		if strings.ToLower(strings.TrimSpace(field)) == c {
			return true
		}
	}
	return false
}

func mentionRowBelongsToProjectIDs(row map[string]interface{}, ids []string) bool {
	if len(ids) == 0 {
		return false
	}
	crewID := strings.TrimSpace(stringField(row["crew_id"]))
	teamID := strings.TrimSpace(stringField(row["team_project_id"]))
	return (crewID != "" && slices.Contains(ids, crewID)) || (teamID != "" && slices.Contains(ids, teamID))
}

func mentionRowMatchesMachineLink(row map[string]interface{}, saved savedLinkedMachineProject) bool {
	if !isMentionableAgentRow(row) {
		return false
	}
	target := firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"]))
	if saved.Side == linkedMachineSideSSH {
		connID, inner, ok := splitDesktopAgentNetworkAddress(target)
		if !ok || connID != saved.ConnectionID || stringField(row["crew_id"]) != saved.ProjectID {
			return false
		}
		if len(saved.Agents) == 0 {
			return true
		}
		allow := make(map[string]bool, len(saved.Agents))
		for _, a := range saved.Agents {
			if clean := strings.ToLower(strings.TrimSpace(a)); clean != "" {
				allow[clean] = true
			}
		}
		return machineSelectorMatchesAllowSet(allow, saved.ProjectID, append(directoryRowAgentCandidates(row), inner))
	}
	if saved.Side == linkedMachineSideDevice {
		if stringField(row["device_id"]) != saved.DeviceID || stringField(row["crew_id"]) != saved.ProjectID {
			return false
		}
		if len(saved.Agents) == 0 {
			return true
		}
		allow := make(map[string]bool, len(saved.Agents))
		for _, a := range saved.Agents {
			if clean := strings.ToLower(strings.TrimSpace(a)); clean != "" {
				allow[clean] = true
			}
		}
		extra := machineDeviceAgentCandidates(stringField(row["owner_id"]), saved.ProjectID, stringField(row["device_tab"]), stringField(row["conversation_id"]))
		if _, inner, ok := splitDesktopAgentNetworkAddress(target); ok {
			extra = append(extra, inner)
		}
		return machineSelectorMatchesAllowSet(allow, saved.ProjectID, append(directoryRowAgentCandidates(row), extra...))
	}
	return false
}

// buildMentionPickerPayload builds the server-decided, strictly scoped # picker payload (#7862):
//  1. Own agents in this project (chats + attached CLIs; excludes current chat and unattached/other-project CLIs).
//  2. Members of this project's Team by name (#person:<user_id>, excluding caller).
//  3. Teammates' shared agents in this project (flat).
//  4. One group per explicitly linked project (specific agents only, Main first, never people, filtered by viewer access).
//
// Other Teams and unlinked projects are completely excluded, even when query is non-empty.
func buildMentionPickerPayload(ctx context.Context, claims *UserClaims, api *StreamingAPI, projectID, projectRoot, currentChat, query string, directory map[string]interface{}) mentionPickerPayload {
	canLink := false
	ownerName := "the project owner"
	if claims != nil && strings.TrimSpace(projectRoot) != "" {
		canLink = crewProjectOwnedByCaller(claims.UserID, projectRoot)
		if ownerID, ok := crewProjectOwnerID(projectRoot); ok && strings.TrimSpace(ownerID) != "" {
			ownerName = firstNonEmptyTrimmed(crewPersonShortName(ownerID), crewOwnerDisplayName(ownerID), "the project owner")
		}
	}
	footerHint := "Ask the project owner to link a project"
	if canLink {
		footerHint = "Need an agent from another project? Link a project"
	}
	mp := mentionPickerPayload{
		ProjectID:      projectID,
		CanLink:        canLink,
		OwnerName:      ownerName,
		FooterHint:     footerHint,
		OwnAgents:      []mentionPickerItem{},
		TeamMembers:    []mentionPickerItem{},
		TeamAgents:     []mentionPickerItem{},
		LinkedProjects: []mentionPickerLinkedGroup{},
	}
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || strings.TrimSpace(projectID) == "" {
		return mp
	}

	thisProjectIDs := crewProjectMatchIDs(projectID)
	thisProjectName := readProjectDisplayName(ctx, projectRoot, projectID)
	rows, _ := directory["agents"].([]map[string]interface{})
	teamPeopleRows, _ := directory["team_people"].([]map[string]interface{})
	q := strings.ToLower(strings.TrimSpace(query))

	seenOwn := map[string]bool{}
	seenTeamAgents := map[string]bool{}
	teamAgentCountByOwner := map[string]int{}
	readOnlyHidden := 0

	for _, row := range rows {
		if !isMentionableAgentRow(row) {
			continue
		}
		if !mentionRowBelongsToProjectIDs(row, thisProjectIDs) {
			continue
		}
		// Never leak a remote device's chat into Group 1 on a local Mac/SSH machine.
		if devID := stringField(row["device_id"]); devID != "" && IsLocalMode() && devID != desktopMachineID() {
			continue
		}
		targetKey := strings.ToLower(firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"])))
		if row["yours"] == true {
			if mentionRowMatchesCurrentChat(row, currentChat) || seenOwn[targetKey] {
				continue
			}
			seenOwn[targetKey] = true
			item := mentionRowToItem(row, "own_agent", projectID, thisProjectName, "", "")
			if mentionItemMatchesQuery(item, q) {
				mp.OwnAgents = append(mp.OwnAgents, item)
			}
		} else {
			if seenTeamAgents[targetKey] {
				continue
			}
			seenTeamAgents[targetKey] = true
			if !mentionRowMessageable(row) {
				readOnlyHidden++
				continue
			}
			if oid := stringField(row["owner_id"]); oid != "" {
				teamAgentCountByOwner[oid]++
			}
			item := mentionRowToItem(row, "team_agent", projectID, thisProjectName, "", "")
			if mentionItemMatchesQuery(item, q) {
				mp.TeamAgents = append(mp.TeamAgents, item)
			}
		}
	}
	sortMentionAgentItems(mp.OwnAgents)
	sortMentionAgentItems(mp.TeamAgents)

	// Group 2: Current project's Team members only (never other Teams or linked projects).
	// Each row carries every Team the person shares with the viewer, so people in
	// several Teams are recognisable by name + Teams.
	teamsByPerson := map[string][]string{}
	addPersonTeam := func(userID, teamName string) {
		userID, teamName = strings.TrimSpace(userID), strings.TrimSpace(teamName)
		if userID == "" || teamName == "" || slices.Contains(teamsByPerson[userID], teamName) {
			return
		}
		teamsByPerson[userID] = append(teamsByPerson[userID], teamName)
	}
	for _, p := range teamPeopleRows {
		addPersonTeam(firstNonEmptyTrimmed(stringField(p["user_id"]), stringField(p["id"])), stringField(p["team_name"]))
	}
	seenMembers := map[string]bool{}
	addTeamMember := func(userID, name string, online bool) {
		userID = strings.TrimSpace(userID)
		if userID == "" || userID == claims.UserID || seenMembers[userID] {
			return
		}
		seenMembers[userID] = true
		display := firstNonEmptyTrimmed(strings.TrimSpace(name), crewOwnerDisplayName(userID), userID)
		item := mentionPickerItem{
			ID:           "person:" + userID,
			Target:       "person:" + userID,
			Kind:         "team_member",
			Name:         display,
			OwnerID:      userID,
			ProjectID:    projectID,
			ProjectName:  thisProjectName,
			Online:       online,
			SharedAgents: teamAgentCountByOwner[userID],
			Teams:        teamsByPerson[userID],
		}
		if mentionItemMatchesQuery(item, q) {
			mp.TeamMembers = append(mp.TeamMembers, item)
		}
	}

	for _, p := range teamPeopleRows {
		teamID := strings.TrimSpace(stringField(p["team_project_id"]))
		if teamID == "" || !slices.Contains(thisProjectIDs, teamID) {
			continue
		}
		uid := firstNonEmptyTrimmed(stringField(p["user_id"]), stringField(p["id"]))
		online, _ := p["online"].(bool)
		addTeamMember(uid, stringField(p["name"]), online)
	}
	if team, err := readCrewTeam(projectID); err == nil && team.On && crewTeamAgentsVisible(team, claims.UserID) {
		addPersonTeam(team.OwnerID, team.Name)
		for _, m := range team.peopleRows() {
			if !m.Invited {
				addPersonTeam(m.UserID, team.Name)
			}
		}
		if team.OwnerID != "" && team.OwnerID != claims.UserID {
			addTeamMember(team.OwnerID, firstNonEmptyTrimmed(crewPersonShortName(team.OwnerID), crewOwnerDisplayName(team.OwnerID)), false)
		}
		for _, m := range team.peopleRows() {
			if !m.Invited && m.UserID != "" && m.UserID != claims.UserID {
				addTeamMember(m.UserID, firstNonEmptyTrimmed(crewPersonShortName(m.UserID), crewOwnerDisplayName(m.UserID)), false)
			}
		}
	}
	sort.SliceStable(mp.TeamMembers, func(i, j int) bool {
		if mp.TeamMembers[i].Online != mp.TeamMembers[j].Online {
			return mp.TeamMembers[i].Online
		}
		return strings.ToLower(mp.TeamMembers[i].Name) < strings.ToLower(mp.TeamMembers[j].Name)
	})

	// Group 4+: Explicitly linked projects (specific agents only, Main first, never people, viewer access filtered).
	if strings.TrimSpace(projectRoot) != "" {
		seenLinkedGroup := map[string]bool{}

		// 4a. Same-server saved linked projects.
		savedLinks, _ := readSavedLinkedProjectConfigs(ctx, projectRoot)
		for _, cfg := range savedLinks {
			resolvedRoot, allowed, _ := savedLinkedProjectAccessible(ctx, projectRoot, cfg.Root)
			if !allowed {
				continue
			}
			linkedID := crewProjectIDOfRoot(resolvedRoot)
			if linkedID == "" || slices.Contains(thisProjectIDs, linkedID) || seenLinkedGroup["project:"+linkedID] {
				continue
			}
			seenLinkedGroup["project:"+linkedID] = true
			linkedMatchIDs := crewProjectMatchIDs(linkedID)
			linkedName := readProjectDisplayName(ctx, resolvedRoot, linkedID)
			var allow map[string]bool
			if len(cfg.Agents) > 0 {
				allow = make(map[string]bool, len(cfg.Agents))
				for _, a := range cfg.Agents {
					if clean := strings.ToLower(strings.TrimSpace(a)); clean != "" {
						allow[clean] = true
					}
				}
			}
			seenAgents := map[string]bool{}
			var groupAgents []mentionPickerItem
			for _, row := range rows {
				if !isMentionableAgentRow(row) {
					continue
				}
				if !mentionRowBelongsToProjectIDs(row, linkedMatchIDs) {
					continue
				}
				if len(allow) > 0 && !directoryRowMatchesAnyAgentID(row, allow) {
					continue
				}
				if !mentionRowMessageable(row) {
					readOnlyHidden++
					continue
				}
				targetKey := strings.ToLower(firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"])))
				if seenAgents[targetKey] {
					continue
				}
				seenAgents[targetKey] = true
				item := mentionRowToItem(row, "linked_agent", linkedID, linkedName, "", "")
				if mentionItemMatchesQuery(item, q) {
					groupAgents = append(groupAgents, item)
				}
			}
			sortMentionAgentItems(groupAgents)
			if len(groupAgents) > 0 {
				mp.LinkedProjects = append(mp.LinkedProjects, mentionPickerLinkedGroup{
					ProjectID:   linkedID,
					ProjectName: linkedName,
					Agents:      groupAgents,
				})
			}
		}

		// 4b. Cross-device saved & mirrored machine links (personal same-user, agents-only).
		savedMachines, _ := readSavedLinkedMachineProjects(ctx, projectRoot)
		if IsLocalMode() {
			if mirrored := mirroredUnifiedMachineLinksFor(ctx, claims.UserID, projectID); len(mirrored) > 0 {
				seenKeys := make(map[string]bool, len(savedMachines))
				for _, m := range savedMachines {
					seenKeys[m.reachKey()] = true
				}
				for _, m := range mirrored {
					if !seenKeys[m.reachKey()] {
						seenKeys[m.reachKey()] = true
						savedMachines = append(savedMachines, m)
					}
				}
			}
		}
		for _, saved := range savedMachines {
			if allowed, _ := savedLinkedMachineProjectAccessible(ctx, projectRoot, saved); !allowed {
				continue
			}
			groupKey := "machine:" + saved.reachKey()
			if seenLinkedGroup[groupKey] {
				continue
			}
			seenLinkedGroup[groupKey] = true
			linkedName := firstNonEmptyTrimmed(saved.ProjectName, saved.ProjectID)
			seenAgents := map[string]bool{}
			var groupAgents []mentionPickerItem
			for _, row := range rows {
				if !mentionRowMatchesMachineLink(row, saved) || !mentionRowMessageable(row) {
					continue
				}
				targetKey := strings.ToLower(firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"])))
				if seenAgents[targetKey] {
					continue
				}
				seenAgents[targetKey] = true
				item := mentionRowToItem(row, "linked_agent", saved.ProjectID, linkedName, saved.DeviceID, saved.MachineName)
				if mentionItemMatchesQuery(item, q) {
					groupAgents = append(groupAgents, item)
				}
			}
			sortMentionAgentItems(groupAgents)
			if len(groupAgents) > 0 {
				mp.LinkedProjects = append(mp.LinkedProjects, mentionPickerLinkedGroup{
					ProjectID:   saved.ProjectID,
					ProjectName: linkedName,
					DeviceID:    saved.DeviceID,
					MachineName: saved.MachineName,
					Agents:      groupAgents,
				})
			}
		}
	}

	linkedRows := 0
	for _, g := range mp.LinkedProjects {
		linkedRows += len(g.Agents)
	}
	if unifiedShareEnabled() {
		seenOrg := map[string]bool{}
		for _, item := range mp.OwnAgents {
			seenOrg[strings.ToLower(item.Target)] = true
		}
		for _, item := range mp.TeamAgents {
			seenOrg[strings.ToLower(item.Target)] = true
		}
		for _, g := range mp.LinkedProjects {
			for _, item := range g.Agents {
				seenOrg[strings.ToLower(item.Target)] = true
			}
		}
		for _, row := range rows {
			ownOnline := row["own_online"] == true && row["yours"] == true
			if (!ownOnline && stringField(row["scope"]) != "organization") || !isMentionableAgentRow(row) || !mentionRowMessageable(row) {
				continue
			}
			if (row["yours"] == true && !ownOnline) || mentionRowBelongsToProjectIDs(row, thisProjectIDs) {
				continue
			}
			targetKey := strings.ToLower(firstNonEmptyTrimmed(stringField(row["target"]), stringField(row["id"])))
			if targetKey == "" || seenOrg[targetKey] {
				continue
			}
			seenOrg[targetKey] = true
			kind := "org_agent"
			if ownOnline {
				// Own chats with one name in one project show once, as the latest (the directory lists those first).
				nameKey := "own\n" + stringField(row["connection_id"]) + "\n" + stringField(row["crew_id"]) + "\n" + strings.ToLower(stringField(row["name"]))
				if seenOrg[nameKey] {
					continue
				}
				seenOrg[nameKey] = true
				kind = "own_agent"
			}
			item := mentionRowToItem(row, kind, "", "", "", "")
			item.Place = "server" // both kinds are online agents
			if mentionItemMatchesQuery(item, q) {
				mp.OrgAgents = append(mp.OrgAgents, item)
			}
		}
		sortMentionAgentItems(mp.OrgAgents)
	}
	totalRows := len(mp.OwnAgents) + len(mp.TeamMembers) + len(mp.TeamAgents) + len(mp.OrgAgents) + linkedRows
	if q == "" {
		log.Printf("[MENTION_PICKER] event=hint kind=footer project=%s target= can_link=%t", projectID, canLink)
	} else if totalRows == 0 {
		if hint := findMentionPickerSearchHint(ctx, claims, api, projectID, projectRoot, thisProjectIDs, q, canLink, ownerName); hint != nil {
			mp.SearchHint = hint
			log.Printf("[MENTION_PICKER] event=hint kind=search_match project=%s target=%s can_link=%t", projectID, hint.ProjectID, canLink)
		}
	}
	log.Printf("[MENTION_PICKER] event=listed project=%s own=%d members=%d member_agents=%d org_agents=%d linked_projects=%d rows=%d read_only_hidden=%d",
		projectID, len(mp.OwnAgents), len(mp.TeamMembers), len(mp.TeamAgents), len(mp.OrgAgents), len(mp.LinkedProjects), totalRows, readOnlyHidden)
	return mp
}

func findMentionPickerSearchHint(ctx context.Context, claims *UserClaims, api *StreamingAPI, projectID, projectRoot string, thisProjectIDs []string, q string, canLink bool, ownerName string) *mentionPickerSearchHint {
	if claims == nil || strings.TrimSpace(claims.UserID) == "" || q == "" {
		return nil
	}
	crews, err := listAccessibleCrewProjects(ctx, claims.UserID, "")
	if err != nil || len(crews) == 0 {
		return nil
	}
	sourceCanonical := canonicalCrewWorkspaceRoot(projectRoot)
	savedRoots := map[string]bool{}
	if saved, err := readSavedLinkedProjects(ctx, projectRoot); err == nil {
		for _, r := range saved {
			savedRoots[canonicalCrewWorkspaceRoot(r)] = true
		}
	}
	for _, crew := range crews {
		candID, _ := crew["id"].(string)
		candID = strings.TrimSpace(candID)
		candRawPath, _ := crew["workspace_path"].(string)
		candCanonical := canonicalCrewWorkspaceRoot(candRawPath)
		if candID == "" || candCanonical == "" || candCanonical == sourceCanonical || slices.Contains(thisProjectIDs, candID) || savedRoots[candCanonical] {
			continue
		}
		ref, ok := resolveCrewPath(ctx, claims.UserID, candRawPath)
		if !ok || crewAccessFor(claims, ref) == crewAccessNone {
			continue
		}
		candRoot := ref.Root
		candName := firstNonEmptyTrimmed(stringField(crew["name"]), readProjectDisplayName(ctx, candRoot, candID), candID)
		candDir, err := listAgentDirectory(withDirectoryThisCrew(ctx, candRoot), claims, api)
		if err != nil {
			continue
		}
		candRows, _ := candDir["agents"].([]map[string]interface{})
		candMatchIDs := crewProjectMatchIDs(candID)
		for _, row := range candRows {
			if !isMentionableAgentRow(row) || !mentionRowBelongsToProjectIDs(row, candMatchIDs) || !mentionRowMessageable(row) {
				continue
			}
			agentName := firstNonEmptyTrimmed(stringField(row["name"]), stringField(row["label"]), stringField(row["agent_name"]))
			if agentName == "" {
				continue
			}
			hay := strings.ToLower(strings.Join([]string{agentName, stringField(row["purpose"]), candName}, " "))
			if strings.Contains(hay, q) {
				hint := &mentionPickerSearchHint{
					AgentName:   agentName,
					ProjectID:   candID,
					ProjectName: candName,
					CanLink:     canLink,
					OwnerName:   ownerName,
				}
				if canLink {
					hint.WorkspacePath = candRawPath
				}
				return hint
			}
		}
	}
	return nil
}
