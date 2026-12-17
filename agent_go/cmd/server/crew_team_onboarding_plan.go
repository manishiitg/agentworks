package server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
)

// Team onboarding plan (#8644, design approved 16 Dec, project-people.md "Onboarding from both sides"): one plan per
// Team that a newcomer sees on the invitation, on joining and in Team › Onboarding. It holds the first task and the
// agents to introduce. Setup steps stay the Team's setups (checklists.json), so verified progress has one source.
// Featuring an agent is a recommendation only: it never pairs anyone or changes who may ask, view or type. Only agents
// the whole Team can already reach (asked, or paired with the whole Team) can be featured, so the plan never shows an
// agent's name to someone who could not see it in the Team panel.

const (
	crewOnboardingFile        = "onboarding.json"
	crewOnboardingTaskMax     = 240
	crewOnboardingFeaturedMax = 12
	crewOnboardingDraftAgents = 3
)

type crewOnboardingPlan struct {
	FirstTask string   `json:"first_task"`
	Featured  []string `json:"featured"`
	UpdatedBy string   `json:"updated_by,omitempty"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

// crewOnboardingAgent is an agent that may be introduced: name, owner and purpose only, never its chat.
type crewOnboardingAgent struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OwnerID   string `json:"owner_id"`
	OwnerName string `json:"owner_name"`
	Purpose   string `json:"purpose,omitempty"`
}

func crewOnboardingPath(project string) (string, error) {
	dir, err := crewTeamDir(project)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, crewOnboardingFile), nil
}

// readCrewOnboardingPlan returns the saved plan and whether one was saved.
func readCrewOnboardingPlan(project string) (crewOnboardingPlan, bool, error) {
	var plan crewOnboardingPlan
	path, err := crewOnboardingPath(project)
	if err != nil {
		return plan, false, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return plan, false, nil
	}
	if err != nil {
		return plan, false, err
	}
	if err = json.Unmarshal(data, &plan); err != nil {
		return crewOnboardingPlan{}, false, err
	}
	return plan, true, nil
}

// crewOnboardingCandidates are the agents the whole Team can reach: "Let the Team ask it" or paired with the whole
// Team. Sorted by owner (the Team owner first), then name, so the draft is stable.
func crewOnboardingCandidates(t crewTeam) []crewOnboardingAgent {
	out := []crewOnboardingAgent{}
	if !t.On {
		return out
	}
	for id, registered := range t.Agents {
		a := t.withProjectRecord(registered)
		if !a.Shared && crewTeamRowAudience(t, a) != crewTeamAudienceWholeTeam {
			continue
		}
		if a.OwnerID == "" || !crewTeamAccountActive(a.OwnerID) || a.OwnerID != t.OwnerID && !t.member(a.OwnerID) {
			continue
		}
		out = append(out, crewOnboardingAgent{ID: id, Name: firstNonEmptyTrimmed(a.Name, "Agent"), OwnerID: a.OwnerID, OwnerName: crewPersonShortName(a.OwnerID), Purpose: strings.TrimSpace(a.Purpose)})
	}
	sort.Slice(out, func(i, j int) bool {
		oi, oj := out[i].OwnerID == t.OwnerID, out[j].OwnerID == t.OwnerID
		if oi != oj {
			return oi
		}
		if out[i].OwnerName != out[j].OwnerName {
			return out[i].OwnerName < out[j].OwnerName
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// crewOnboardingDraft is the plan shown before anyone saves one: built from the Team's own agents, their purposes and
// example questions, so the inviter starts from something real instead of a blank form. The inviter's agent can
// rewrite it with team_sync action=onboarding_save.
func crewOnboardingDraft(t crewTeam, candidates []crewOnboardingAgent) crewOnboardingPlan {
	plan := crewOnboardingPlan{Featured: []string{}}
	for _, a := range candidates {
		if a.Purpose != "" && len(plan.Featured) < crewOnboardingDraftAgents {
			plan.Featured = append(plan.Featured, a.ID)
		}
	}
	for _, id := range plan.Featured {
		if examples := t.Agents[id].Examples; len(examples) > 0 && strings.TrimSpace(examples[0]) != "" {
			plan.FirstTask = crewOnboardingClip(fmt.Sprintf("Ask %s: %s", firstNonEmptyTrimmed(t.Agents[id].Name, "the agent"), strings.TrimSpace(examples[0])))
			return plan
		}
	}
	plan.FirstTask = crewOnboardingClip(fmt.Sprintf("Read the Team's setup, then ask %s what to start with.", crewPersonShortName(t.OwnerID)))
	return plan
}

func crewOnboardingClip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= crewOnboardingTaskMax {
		return s
	}
	return string([]rune(s)[:crewOnboardingTaskMax-1]) + "…"
}

// crewOnboardingFor is the plan as a person sees it: the saved one (or the draft), with featured agents that are no
// longer reachable by the whole Team left out.
func crewOnboardingFor(t crewTeam) (plan crewOnboardingPlan, saved bool, featured []crewOnboardingAgent, candidates []crewOnboardingAgent, err error) {
	candidates = crewOnboardingCandidates(t)
	plan, saved, err = readCrewOnboardingPlan(t.ProjectID)
	if err != nil {
		return
	}
	if !saved {
		plan = crewOnboardingDraft(t, candidates)
	}
	byID := map[string]crewOnboardingAgent{}
	for _, a := range candidates {
		byID[a.ID] = a
	}
	featured = []crewOnboardingAgent{}
	for _, id := range plan.Featured {
		if a, ok := byID[id]; ok {
			featured = append(featured, a)
		}
	}
	return
}

// crewOnboardingView is onboarding (read): the plan for the caller. Anyone in the Team may read it.
func crewOnboardingView(t crewTeam, viewer string) (map[string]any, error) {
	plan, saved, featured, candidates, err := crewOnboardingFor(t)
	if err != nil {
		return nil, fmt.Errorf("Couldn't read the onboarding plan. Try again")
	}
	ids := make([]string, 0, len(featured))
	for _, a := range featured {
		ids = append(ids, a.ID)
	}
	// A project User (online projects) works in the existing project through chat: no own copy, Git or Team setup
	// steps (owner, 16 Dec, #8644), so their onboarding is the plan alone.
	user := crewOnboardingProjectUser(t.ProjectID, viewer)
	canEdit := crewOnboardingCanEdit(t, viewer)
	logOnChange("team_onboarding_view|"+t.ProjectID+"|"+viewer, "[TEAM_ONBOARDING] project=%q person=%q event=plan_view saved=%t featured=%d candidates=%d first_task=%t owner=%t project_user=%t can_edit=%t", t.ProjectID, viewer, saved, len(featured), len(candidates), plan.FirstTask != "", viewer == t.OwnerID, user, canEdit)
	out := map[string]any{"first_task": plan.FirstTask, "featured": ids, "agents": featured, "saved": saved, "can_edit": canEdit, "setup": !user, "welcome": viewer != t.OwnerID}
	if canEdit {
		out["candidates"] = candidates
	}
	if saved {
		out["updated_by"], out["updated_at"] = crewPersonShortName(plan.UpdatedBy), plan.UpdatedAt
	}
	return out, nil
}

// saveCrewOnboardingPlan is onboarding_save: first_task and featured replace the saved plan. An agent the whole Team
// can't reach is refused by name, never featured silently: featuring must not show a private agent.
func saveCrewOnboardingPlan(t crewTeam, person string, args map[string]any) (map[string]any, error) {
	if !crewOnboardingCanEdit(t, person) {
		log.Printf("[TEAM_ONBOARDING] project=%q person=%q event=plan_save outcome=refused reason=cannot_edit", t.ProjectID, person)
		return nil, crewChecklistRefusal{"cannot_edit", "Only Team members can edit the onboarding plan"}
	}
	plan, saved, _, candidates, err := crewOnboardingFor(t)
	if err != nil {
		return nil, fmt.Errorf("Couldn't read the onboarding plan. Try again")
	}
	if !saved {
		plan = crewOnboardingPlan{FirstTask: plan.FirstTask, Featured: plan.Featured}
	}
	if raw, ok := args["first_task"]; ok {
		task, ok := raw.(string)
		task = strings.Join(strings.Fields(task), " ")
		if !ok || task == "" {
			return nil, fmt.Errorf("Write the first task in a sentence")
		}
		if utf8.RuneCountInString(task) > crewOnboardingTaskMax {
			return nil, fmt.Errorf("Keep the first task under %d characters", crewOnboardingTaskMax)
		}
		plan.FirstTask = task
	}
	if raw, ok := args["featured"]; ok {
		list, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("Give featured as a list of agent IDs from onboarding candidates")
		}
		reach := map[string]bool{}
		for _, a := range candidates {
			reach[a.ID] = true
		}
		featured := []string{}
		for _, item := range list {
			id, _ := item.(string)
			if !reach[id] {
				log.Printf("[TEAM_ONBOARDING] project=%q person=%q event=plan_save outcome=refused reason=agent_not_team_wide agent=%q", t.ProjectID, person, id)
				return nil, fmt.Errorf("Only agents the whole Team can ask or open can be introduced. Pick one from onboarding candidates, or share that agent with the Team first")
			}
			if !slices.Contains(featured, id) {
				featured = append(featured, id)
			}
		}
		if len(featured) > crewOnboardingFeaturedMax {
			return nil, fmt.Errorf("Introduce at most %d agents", crewOnboardingFeaturedMax)
		}
		plan.Featured = featured
	}
	plan.UpdatedBy, plan.UpdatedAt = person, time.Now().UTC().Format(time.RFC3339)
	path, err := crewOnboardingPath(t.ProjectID)
	if err != nil {
		return nil, err
	}
	data, _ := json.MarshalIndent(plan, "", "  ")
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		err = writeFileAtomic(path, data)
	}
	if err != nil {
		log.Printf("[TEAM_ONBOARDING] project=%q person=%q event=plan_save outcome=failed reason=write", t.ProjectID, person)
		return nil, fmt.Errorf("Couldn't save the onboarding plan. Try again")
	}
	log.Printf("[TEAM_ONBOARDING] project=%q person=%q event=plan_save outcome=done featured=%d first_task_runes=%d", t.ProjectID, person, len(plan.Featured), utf8.RuneCountInString(plan.FirstTask))
	publishCrewPanelChanged(t.ProjectID)
	return crewOnboardingView(t, person)
}

// crewOnboardingInvitePreview is what an invited person sees before joining: the first task and the featured agents'
// names, owners and purposes. No chat, no setup content.
func crewOnboardingInvitePreview(t crewTeam) *crewTeamInvitePlan {
	plan, _, featured, _, err := crewOnboardingFor(t)
	if err != nil || plan.FirstTask == "" && len(featured) == 0 {
		return nil
	}
	return &crewTeamInvitePlan{FirstTask: plan.FirstTask, Agents: featured}
}

// crewTeamInvitePlan is the onboarding preview on an invitation (#8644).
type crewTeamInvitePlan struct {
	FirstTask string                `json:"first_task,omitempty"`
	Agents    []crewOnboardingAgent `json:"agents"`
}

func crewTeamInviteOnboarding(t crewTeam) *crewTeamInvitePlan {
	if !featureflags.On("team_onboarding") {
		return nil
	}
	return crewOnboardingInvitePreview(t)
}

// crewTeamTabAccess sets each row's Access from the same rechecked facts the row already carries: typing access
// first, then reading the chat, then asking. Logged per row when it changes, so "why can't I type here" has an answer.
func crewTeamTabAccess(project, viewer string, rows []crewTeamTabAgent) {
	for i := range rows {
		row := &rows[i]
		switch {
		case row.Mine:
			row.Access = ""
		case row.CanPairWrite:
			row.Access = "type"
		case row.ChatInvited:
			row.Access = "view"
		case row.CanMessage:
			row.Access = "ask"
		default:
			row.Access = ""
		}
		if !row.Mine {
			logOnChangeEvery("team_agent_access|"+project+"|"+viewer+"|"+row.ID, 0, "[TEAM_ONBOARDING] project=%q person=%q agent=%q event=agent_access access=%q chat_invited=%t can_pair_write=%t can_message=%t", teamLogID(project), teamLogID(viewer), teamLogID(row.ID), row.Access, row.ChatInvited, row.CanPairWrite, row.CanMessage)
		}
	}
}

// crewOnboardingProjectUser: the viewer is a User of this online project (not its owner or a co-owner).
// Note: crewIsCoOwner includes project Users for seat access, so exclude builders via crewServerProjectBuilder.
func crewOnboardingProjectUser(project, viewer string) bool {
	if !crewLivesOnServer(project) {
		return false
	}
	root := crewProjectRootByID(project)
	return root != "" && crewIsProjectUser(root, viewer) && !crewServerProjectBuilder(project, viewer) && ownerOfCrewProjectID(project) != viewer
}

// crewOnboardingCanEdit is the single rule for editing the Team's onboarding plan: Team members and online project
// builders (owner or co-owners) may edit; project Users only read it.
func crewOnboardingCanEdit(t crewTeam, viewer string) bool {
	if viewer == "" || crewOnboardingProjectUser(t.ProjectID, viewer) {
		return false
	}
	return t.member(viewer) || crewServerProjectBuilder(t.ProjectID, viewer)
}
