package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/agentworksclient"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/apicontract"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	wf "github.com/manishiitg/coding-agent-loop/workspace/workflowfiles"
)

var (
	errShareAmbiguousChange   = errors.New("send either access_changes or individual sharing fields, with each recipient listed once")
	errOrgAskOnly             = errors.New("external organization Teams and people can only be given Can ask")
	errShareTeamAccessApplies = errors.New("whole-Team full-chat access still applies; change Team access first")
	errCrewTeamNotActive      = errors.New("turn on this project's Team before sharing with the Team")
)

// crewAskPeopleView returns the live-filtered, sorted named Ask allowlist (AskPeople) for an agent's owner.
// Never call for non-owner views.
func crewAskPeopleView(t crewTeam, owner string, ids []string) []apicontract.TeamAudiencePerson {
	if len(ids) == 0 {
		return nil
	}
	labels := crewTeamPersonLabels(t)
	runsAs := crewTeamRowRunsAs(owner)
	seen := make(map[string]bool, len(ids))
	out := make([]apicontract.TeamAudiencePerson, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] || id == owner || id == runsAs || !crewTeamAccountActive(id) || !crewPairViewerInScope(t, id) {
			continue
		}
		seen[id] = true
		out = append(out, apicontract.TeamAudiencePerson{
			UserID: id,
			Name:   firstNonEmptyTrimmed(labels[id], crewPersonShortName(id)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !strings.EqualFold(out[i].Name, out[j].Name) {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return out[i].UserID < out[j].UserID
	})
	if len(out) == 0 {
		return nil
	}
	return out
}

// sanitizeAskPeople validates a named Ask allowlist against current Team/project membership and active accounts.
func sanitizeAskPeople(t crewTeam, owner string, people []string) ([]string, error) {
	if len(people) > crewTeamAudienceMaxPeople {
		return nil, errCrewTeamAudiencePerson
	}
	if len(people) == 0 {
		return nil, nil
	}
	runsAs := crewTeamRowRunsAs(owner)
	seen := make(map[string]bool, len(people))
	out := make([]string, 0, len(people))
	for _, raw := range people {
		id := strings.TrimSpace(raw)
		if id == "" || id == owner || id == runsAs {
			return nil, errCrewTeamAudiencePerson
		}
		if seen[id] {
			continue
		}
		if !crewTeamAccountActive(id) || !crewPairViewerInScope(t, id) {
			return nil, errCrewTeamAudiencePerson
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// validateCrewTeamAskPeoplePatch verifies raw ask_people before any mutation in applyCrewTeamAgentRule.
func validateCrewTeamAskPeoplePatch(ctx context.Context, project, person, key string, askPeople *[]string) error {
	if askPeople == nil {
		return nil
	}
	project, person, key = crewTeamProjectRecordTarget(ctx, project, person, key)
	if len(*askPeople) > 0 && onlineProjectSpace(project) == onlineSpaceMine {
		return errOnlineSpaceRule{space: onlineSpaceMine}
	}
	t, _, err := crewTeamOwnAgent(ctx, project, person, key)
	if err != nil {
		return err
	}
	_, err = sanitizeAskPeople(t, person, *askPeople)
	return err
}

// setCrewTeamAgentAskPeople saves the independent named Ask allowlist (AskPeople) for one of person's agents
// without modifying Shared, Pair, PairAccess, PairExpiresAt, or Org Ask audiences (#9008).
func setCrewTeamAgentAskPeople(ctx context.Context, project, person, key string, people []string) error {
	project, person, key = crewTeamProjectRecordTarget(ctx, project, person, key)
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	if err = agentworksclient.EnsurePrivateDirectory(dir); err != nil {
		return err
	}
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	unlocked := false
	releaseLock := func() {
		if !unlocked {
			unlocked = true
			unlock()
		}
	}
	defer releaseLock()
	t, stored, err := crewTeamOwnAgent(ctx, project, person, key)
	if err != nil {
		return err
	}
	if len(people) > 0 && onlineProjectSpace(project) == onlineSpaceMine {
		log.Printf("[CREW_TEAM] event=agent_access project=%s agent=%s viewer=%s what=ask_people outcome=refused reason=own_space", project, stored, logUsernameForUserID(person))
		return errOnlineSpaceRule{space: onlineSpaceMine}
	}
	clean, err := sanitizeAskPeople(t, person, people)
	if err != nil {
		return crewTeamAudienceRefusal(project, stored, person, "ask_people", "invalid_people", err)
	}
	before := t.withProjectRecord(t.Agents[stored])
	changed := !slices.Equal(before.AskPeople, clean)
	if err = updateCrewTeamRegisteredAgent(project, person, stored, func(a *crewTeamRegisteredAgent) {
		if len(clean) == 0 {
			a.AskPeople = nil
		} else {
			a.AskPeople = slices.Clone(clean)
		}
		a.AccessEdited = true
	}); err != nil {
		return err
	}
	releaseLock()
	if changed {
		noteCrewTeamAgentChangedFn(project, person, stored)
	}
	crewMacTeamTabsCache.Delete(project + "\x00" + person)
	log.Printf("[TEAM_SHARE] event=set_ask project=%s agent=%s actor=%s ask_people=%d", project, stored, teamLogID(person), len(clean))
	return nil
}

type validatedAccessChangesPlan struct {
	project     string
	stored      string
	targetOwner string
	before      crewTeamRegisteredAgent
	next        crewTeamRegisteredAgent
	wasPaired   bool
	changed     bool
}

func validateAccessChangesShape(changes []apicontract.TeamShareAccessChange) error {
	if len(changes) == 0 || len(changes) > crewTeamAudienceMaxPeople {
		return errShareAmbiguousChange
	}
	seen := make(map[string]bool, len(changes))
	for _, c := range changes {
		switch c.Level {
		case apicontract.TeamShareAccessNone, apicontract.TeamShareAccessAsk, apicontract.TeamShareAccessView, apicontract.TeamShareAccessCollaborate:
		default:
			return errShareAmbiguousChange
		}
		id := strings.TrimSpace(c.ID)
		switch c.Target {
		case apicontract.TeamShareTargetTeam:
			if id != "" {
				return errShareAmbiguousChange
			}
		case apicontract.TeamShareTargetOrg:
			if id != "" {
				return errShareAmbiguousChange
			}
			if c.Level != apicontract.TeamShareAccessNone && c.Level != apicontract.TeamShareAccessAsk {
				return errOrgAskOnly
			}
		case apicontract.TeamShareTargetPerson:
			if id == "" || id != c.ID {
				return errCrewTeamAudiencePerson
			}
		case apicontract.TeamShareTargetOrgTeam, apicontract.TeamShareTargetOrgPerson:
			if id == "" || id != c.ID {
				return errOrgAskInvalidAudience
			}
			if c.Level != apicontract.TeamShareAccessNone && c.Level != apicontract.TeamShareAccessAsk {
				return errOrgAskOnly
			}
		default:
			return errShareAmbiguousChange
		}
		dedupKey := string(c.Target) + "\x00" + id
		if seen[dedupKey] {
			return errShareAmbiguousChange
		}
		seen[dedupKey] = true
	}
	return nil
}

func accessChangesHasAskGrant(changes []apicontract.TeamShareAccessChange) bool {
	for _, c := range changes {
		if c.Level == apicontract.TeamShareAccessAsk {
			return true
		}
	}
	return false
}

// planCrewTeamAccessChanges validates an atomic recipient-first Share batch against live membership,
// ownership, space, terminal, online, and feature-flag rules without mutating disk state (#9008).
func planCrewTeamAccessChanges(ctx context.Context, project, person, key string, changes []apicontract.TeamShareAccessChange) (validatedAccessChangesPlan, error) {
	if err := validateAccessChangesShape(changes); err != nil {
		return validatedAccessChangesPlan{}, err
	}
	hasScopedOrg, hasOrg, hasTeamOrPerson, hasTeamOrPersonNonNone := false, false, false, false
	for _, c := range changes {
		switch c.Target {
		case apicontract.TeamShareTargetOrg:
			hasOrg = true
		case apicontract.TeamShareTargetOrgTeam, apicontract.TeamShareTargetOrgPerson:
			hasOrg = true
			hasScopedOrg = true
		case apicontract.TeamShareTargetTeam, apicontract.TeamShareTargetPerson:
			hasTeamOrPerson = true
			if c.Level != apicontract.TeamShareAccessNone {
				hasTeamOrPersonNonNone = true
			}
		}
	}
	if hasScopedOrg && !unifiedShareEnabled() {
		featureFlagRefused(unifiedShareFlag, "org_ask_audience")
		return validatedAccessChangesPlan{}, errOrgAskFeatureOff
	}
	project, person, key = crewTeamProjectRecordTarget(ctx, project, person, key)
	if hasOrg {
		if IsLocalMode() || !crewLivesOnServer(project) {
			log.Printf("[TEAM_SHARE] event=refused project=%s agent=%q actor=%s reason=not_online_agent", project, key, teamLogID(person))
			return validatedAccessChangesPlan{}, errOrgShareOnlineOnly
		}
		if !crewTeamAccountActive(person) || !crewServerProjectBuilder(project, person) {
			log.Printf("[TEAM_SHARE] event=refused project=%s agent=%q actor=%s reason=not_builder", project, key, teamLogID(person))
			return validatedAccessChangesPlan{}, errCrewTeamAgentNotYours
		}
	}
	t, stored, err := crewTeamOwnAgent(ctx, project, person, key)
	targetOwner := person
	if err != nil && hasOrg && !hasTeamOrPerson {
		t, stored, targetOwner, err = resolveOrgAskTargetAgent(ctx, project, person, key)
	}
	if err != nil {
		return validatedAccessChangesPlan{}, err
	}
	before := t.withProjectRecord(t.Agents[stored])
	// Online Agents v1 (#9057): people outside the Team chosen on this agent's Pairing list. They neither need a Team
	// nor open the Team's scope, so they are left out of the space and Team checks below.
	outsider := func(id string) bool {
		id = strings.TrimSpace(id)
		return id != "" && id != targetOwner && id != crewTeamRowRunsAs(targetOwner) && featureflags.On("online_agents_v1") &&
			!crewPairViewerInScope(t, id) && crewTeamAccountActive(id)
	}
	insiderNonNone := false
	for _, c := range changes {
		if c.Level == apicontract.TeamShareAccessNone {
			continue
		}
		if c.Target == apicontract.TeamShareTargetTeam || (c.Target == apicontract.TeamShareTargetPerson && !outsider(c.ID)) {
			insiderNonNone = true
		}
	}
	hasTeamOrPersonNonNone = insiderNonNone
	if hasTeamOrPersonNonNone && onlineProjectSpace(project) == onlineSpaceMine {
		return validatedAccessChangesPlan{}, errOnlineSpaceRule{space: onlineSpaceMine}
	}
	if hasOrg {
		if before.Kind == "terminal" || strings.EqualFold(strings.TrimSpace(before.Place), "mac") || hiddenFromTabStrip(before.ChatKey) || crewFunctionTabKey(before.ChatKey) {
			log.Printf("[TEAM_SHARE] event=refused project=%s agent=%s actor=%s reason=unsupported_agent", project, stored, teamLogID(person))
			return validatedAccessChangesPlan{}, errOrgShareOnlineOnly
		}
		if !crewTeamAccountActive(targetOwner) || !crewServerProjectBuilder(project, targetOwner) {
			log.Printf("[TEAM_SHARE] event=refused project=%s agent=%s actor=%s reason=maker_not_builder", project, stored, teamLogID(person))
			return validatedAccessChangesPlan{}, errCrewTeamAgentNotYours
		}
	}
	teamScopeOpen := t.On || (!IsLocalMode() && crewLivesOnServer(project) && onlineProjectSpace(project) == onlineSpaceTeam)
	if hasTeamOrPersonNonNone && !teamScopeOpen {
		return validatedAccessChangesPlan{}, errCrewTeamNotActive
	}

	now := crewPairNow()
	wasPaired := before.audienceAt(now) != crewTeamAudienceOnlyMe
	activeExpires := before.activePairExpiresAt(now)

	// Start from live non-expired Pair state so an already-expired legacy timer never resurrects.
	inTeam := false
	teamDefault := "type"
	teamExceptions := map[string]string{}
	chosenLevels := map[string]string{}
	if !before.pairExpiredAt(now) {
		if before.InTeam {
			inTeam = true
			if before.PairAccess != nil && before.PairAccess.Default == "view" {
				teamDefault = "view"
			}
			if before.PairAccess != nil {
				for id, lvl := range before.PairAccess.People {
					if (lvl == "view" || lvl == "type") && lvl != teamDefault && crewTeamAccountActive(id) && crewPairViewerInScope(t, id) {
						teamExceptions[id] = lvl
					}
				}
			}
		} else {
			for _, id := range before.People {
				if !crewTeamAccountActive(id) || !crewPairViewerInScope(t, id) {
					continue
				}
				if before.canPairTypeAt(id, now) {
					chosenLevels[id] = "type"
				} else {
					chosenLevels[id] = "view"
				}
			}
		}
	}
	outsiderLevels := map[string]string{}
	if !before.pairExpiredAt(now) {
		for _, id := range before.People {
			if outsider(id) {
				if before.canPairTypeAt(id, now) {
					outsiderLevels[id] = "type"
				} else {
					outsiderLevels[id] = "view"
				}
			}
		}
	}
	shared := before.Shared
	askPeople := make(map[string]bool, len(before.AskPeople))
	for _, id := range before.AskPeople {
		if id = strings.TrimSpace(id); id != "" {
			askPeople[id] = true
		}
	}
	orgShared := before.OrgShared
	orgTeams := make(map[string]bool, len(before.OrgAskTeams))
	for _, id := range before.OrgAskTeams {
		if id = strings.TrimSpace(id); id != "" {
			orgTeams[id] = true
		}
	}
	orgPeople := make(map[string]bool, len(before.OrgAskPeople))
	for _, id := range before.OrgAskPeople {
		if id = strings.TrimSpace(id); id != "" {
			orgPeople[id] = true
		}
	}

	// Pass 1: Team-wide changes first so atomic batch lowering team + setting a person works cleanly.
	for _, c := range changes {
		if c.Target != apicontract.TeamShareTargetTeam {
			continue
		}
		switch c.Level {
		case apicontract.TeamShareAccessNone:
			shared = false
			if inTeam {
				if teamDefault == "view" {
					for id, lvl := range teamExceptions {
						if lvl == "type" && crewTeamAccountActive(id) && crewPairViewerInScope(t, id) {
							chosenLevels[id] = "type"
						}
					}
				}
				inTeam = false
				teamDefault = "type"
				teamExceptions = map[string]string{}
			}
		case apicontract.TeamShareAccessAsk:
			shared = true
			if inTeam {
				if teamDefault == "view" {
					for id, lvl := range teamExceptions {
						if lvl == "type" && crewTeamAccountActive(id) && crewPairViewerInScope(t, id) {
							chosenLevels[id] = "type"
						}
					}
				}
				inTeam = false
				teamDefault = "type"
				teamExceptions = map[string]string{}
			}
		case apicontract.TeamShareAccessView:
			if before.Kind == "terminal" {
				inTeam = true
				teamDefault = "type"
				teamExceptions = map[string]string{}
				chosenLevels = map[string]string{}
				continue
			}
			if !crewPairAccessEnabled() {
				return validatedAccessChangesPlan{}, errPairAccess
			}
			nextExc := map[string]string{}
			if inTeam {
				if teamDefault == "view" {
					maps.Copy(nextExc, teamExceptions)
				}
			} else {
				for id, lvl := range chosenLevels {
					if lvl == "type" {
						nextExc[id] = "type"
					}
				}
			}
			inTeam = true
			teamDefault = "view"
			teamExceptions = nextExc
			chosenLevels = map[string]string{}
		case apicontract.TeamShareAccessCollaborate:
			if before.Kind == "terminal" {
				return validatedAccessChangesPlan{}, errCrewPairTerminal
			}
			nextExc := map[string]string{}
			if inTeam {
				if teamDefault == "type" {
					maps.Copy(nextExc, teamExceptions)
				}
			} else {
				for id, lvl := range chosenLevels {
					if lvl == "view" {
						nextExc[id] = "view"
					}
				}
			}
			inTeam = true
			teamDefault = "type"
			teamExceptions = nextExc
			chosenLevels = map[string]string{}
		}
	}

	// Pass 2: Individual Team/project member changes.
	runsAs := crewTeamRowRunsAs(targetOwner)
	for _, c := range changes {
		if c.Target != apicontract.TeamShareTargetPerson {
			continue
		}
		id := strings.TrimSpace(c.ID)
		if outsider(id) && c.Level != apicontract.TeamShareAccessAsk {
			if before.Kind == "terminal" && c.Level != apicontract.TeamShareAccessNone {
				return validatedAccessChangesPlan{}, errCrewPairTerminal
			}
			switch c.Level {
			case apicontract.TeamShareAccessView:
				outsiderLevels[id] = "view"
			case apicontract.TeamShareAccessCollaborate:
				outsiderLevels[id] = "type"
			case apicontract.TeamShareAccessNone:
				delete(outsiderLevels, id)
			}
			continue
		}
		if id == "" || id == targetOwner || id == runsAs || !crewTeamAccountActive(id) || !crewPairViewerInScope(t, id) {
			return validatedAccessChangesPlan{}, errCrewTeamAudiencePerson
		}
		if before.Kind == "terminal" && (c.Level == apicontract.TeamShareAccessView || c.Level == apicontract.TeamShareAccessCollaborate) {
			return validatedAccessChangesPlan{}, errCrewPairTerminal
		}
		if c.Level == apicontract.TeamShareAccessView && !crewPairAccessEnabled() {
			return validatedAccessChangesPlan{}, errPairAccess
		}
		switch c.Level {
		case apicontract.TeamShareAccessAsk:
			if inTeam {
				return validatedAccessChangesPlan{}, errShareTeamAccessApplies
			}
			delete(chosenLevels, id)
			askPeople[id] = true
		case apicontract.TeamShareAccessView:
			delete(askPeople, id)
			if inTeam {
				if teamDefault == "type" {
					teamExceptions[id] = "view"
				} else {
					delete(teamExceptions, id)
				}
			} else {
				chosenLevels[id] = "view"
			}
		case apicontract.TeamShareAccessCollaborate:
			delete(askPeople, id)
			if inTeam {
				if teamDefault == "view" {
					teamExceptions[id] = "type"
				} else {
					delete(teamExceptions, id)
				}
			} else {
				chosenLevels[id] = "type"
			}
		case apicontract.TeamShareAccessNone:
			hadAsk := askPeople[id]
			delete(askPeople, id)
			if inTeam {
				if exc, hasExc := teamExceptions[id]; hasExc {
					if teamDefault == "type" && exc == "view" {
						// Removing a view-only cap under whole-Team collaborate would silently broaden
						// this person to collaborate; refuse and require changing Team access or choosing collaborate explicitly.
						return validatedAccessChangesPlan{}, errShareTeamAccessApplies
					}
					delete(teamExceptions, id)
				} else if !hadAsk {
					return validatedAccessChangesPlan{}, errShareTeamAccessApplies
				}
			} else {
				delete(chosenLevels, id)
			}
		}
	}

	// Pass 3: External Organization Ask-only targets (read teams/users at most once per request, #9088).
	var orgLookup orgAudienceLookup
	for _, c := range changes {
		switch c.Target {
		case apicontract.TeamShareTargetOrg:
			orgShared = c.Level == apicontract.TeamShareAccessAsk
		case apicontract.TeamShareTargetOrgTeam:
			id := strings.TrimSpace(c.ID)
			if c.Level == apicontract.TeamShareAccessAsk {
				if _, err := orgLookup.sanitizeTeams([]string{id}); err != nil {
					return validatedAccessChangesPlan{}, err
				}
				orgTeams[id] = true
			} else {
				delete(orgTeams, id)
			}
		case apicontract.TeamShareTargetOrgPerson:
			id := strings.TrimSpace(c.ID)
			if c.Level == apicontract.TeamShareAccessAsk {
				if _, err := orgLookup.sanitizePeople([]string{id}, targetOwner); err != nil {
					return validatedAccessChangesPlan{}, err
				}
				orgPeople[id] = true
			} else {
				delete(orgPeople, id)
			}
		}
	}

	if len(chosenLevels) > crewTeamAudienceMaxPeople || len(teamExceptions) > crewTeamAudienceMaxPeople || len(askPeople) > crewTeamAudienceMaxPeople {
		return validatedAccessChangesPlan{}, errCrewTeamAudiencePerson
	}
	if len(orgTeams) > crewTeamAudienceMaxPeople || len(orgPeople) > crewTeamAudienceMaxPeople {
		return validatedAccessChangesPlan{}, errOrgAskInvalidAudience
	}

	next := before
	if inTeam {
		next.InTeam = true
		next.People = nil
		if before.Kind == "terminal" || (teamDefault == "type" && len(teamExceptions) == 0) {
			next.PairAccess = nil
		} else {
			p := &crewPairAccess{Default: teamDefault}
			if len(teamExceptions) > 0 {
				p.People = maps.Clone(teamExceptions)
			}
			next.PairAccess = p
		}
	} else {
		next.InTeam = false
		people := sortedStringMapKeys(chosenLevels)
		if len(people) == 0 {
			next.People = nil
			next.PairAccess = nil
		} else {
			next.People = people
			next.PairAccess = canonicalContinuedPairAccess(people, chosenLevels)
		}
	}
	if len(outsiderLevels) > crewTeamAudienceMaxPeople {
		return validatedAccessChangesPlan{}, errCrewTeamAudiencePerson
	}
	if len(outsiderLevels) > 0 {
		pa := cloneCrewPairAccess(next.PairAccess)
		if pa == nil {
			pa = &crewPairAccess{Default: "type"}
		}
		if pa.People == nil {
			pa.People = map[string]string{}
		}
		people := map[string]bool{}
		for _, id := range next.People {
			people[id] = true
		}
		for id, lvl := range outsiderLevels {
			pa.People[id] = lvl
			people[id] = true
		}
		next.People = sortedBoolMapKeys(people)
		next.PairAccess = pa
	}
	isPairedNow := next.InTeam || len(next.People) > 0
	if !isPairedNow {
		next.PairExpiresAt = ""
	} else if wasPaired {
		next.PairExpiresAt = activeExpires
	} else {
		next.PairExpiresAt = ""
	}
	next.Shared = shared
	next.AskPeople = sortedBoolMapKeys(askPeople)
	next.OrgShared = orgShared
	next.OrgAskTeams = sortedBoolMapKeys(orgTeams)
	next.OrgAskPeople = sortedBoolMapKeys(orgPeople)

	changed := next.InTeam != before.InTeam ||
		!slices.Equal(next.People, before.People) ||
		!equalPairAccess(next.PairAccess, before.PairAccess) ||
		next.PairExpiresAt != before.PairExpiresAt ||
		next.Shared != before.Shared ||
		!slices.Equal(next.AskPeople, before.AskPeople) ||
		next.OrgShared != before.OrgShared ||
		!slices.Equal(next.OrgAskTeams, before.OrgAskTeams) ||
		!slices.Equal(next.OrgAskPeople, before.OrgAskPeople)

	return validatedAccessChangesPlan{
		project:     project,
		stored:      stored,
		targetOwner: targetOwner,
		before:      before,
		next:        next,
		wasPaired:   wasPaired,
		changed:     changed,
	}, nil
}

// applyCrewTeamAccessChanges atomically validates and persists a recipient-first Share batch under one workspace lock (#9008).
func applyCrewTeamAccessChanges(ctx context.Context, project, person, key string, changes []apicontract.TeamShareAccessChange) error {
	if len(changes) == 0 {
		return nil
	}
	if err := validateAccessChangesShape(changes); err != nil {
		logTeamShareDecision("refused", project, key, person, "", "", "", crewTeamRuleErrorReason(err))
		return err
	}
	project, person, key = crewTeamProjectRecordTarget(ctx, project, person, key)
	dir, err := crewTeamDir(project)
	if err != nil {
		return err
	}
	if err = agentworksclient.EnsurePrivateDirectory(dir); err != nil {
		return err
	}
	unlock, err := wf.LockWorkspace(ctx, dir)
	if err != nil {
		return err
	}
	unlocked := false
	releaseLock := func() {
		if !unlocked {
			unlocked = true
			unlock()
		}
	}
	defer releaseLock()

	plan, err := planCrewTeamAccessChanges(ctx, project, person, key, changes)
	if err != nil {
		logTeamShareDecision("refused", project, key, person, "", "", "", crewTeamRuleErrorReason(err))
		return err
	}
	if err = updateCrewTeamRegisteredAgent(plan.project, plan.targetOwner, plan.stored, func(a *crewTeamRegisteredAgent) {
		a.InTeam = plan.next.InTeam
		a.People = slices.Clone(plan.next.People)
		a.PairAccess = cloneCrewPairAccess(plan.next.PairAccess)
		a.PairExpiresAt = plan.next.PairExpiresAt
		a.Shared = plan.next.Shared
		a.AskPeople = slices.Clone(plan.next.AskPeople)
		a.OrgShared = plan.next.OrgShared
		a.OrgAskTeams = slices.Clone(plan.next.OrgAskTeams)
		a.OrgAskPeople = slices.Clone(plan.next.OrgAskPeople)
		a.AccessEdited = true
	}); err != nil {
		return err
	}
	releaseLock()
	if plan.wasPaired && !(plan.next.InTeam || len(plan.next.People) > 0) {
		purgeExpiredHeldPairSendsFn(plan.project, plan.stored, "This agent didn't get your message because it isn't shared with you anymore. Ask its owner to share it again.")
	}
	if plan.changed {
		noteCrewTeamAgentChangedFn(plan.project, plan.targetOwner, plan.stored)
	}
	crewMacTeamTabsCache.Delete(plan.project + "\x00" + plan.targetOwner)
	expires := plan.next.PairExpiresAt
	if expires == "" {
		expires = "none"
	}
	for _, c := range changes {
		if c.Target == apicontract.TeamShareTargetTeam {
			continue
		}
		kind := "user"
		if c.Target == apicontract.TeamShareTargetOrgTeam {
			kind = "team"
		} else if c.Target == apicontract.TeamShareTargetOrg {
			kind = "org"
		}
		logOnlineAgent("access_saved", "project", plan.project, "agent", plan.stored, "subject_kind", kind, "subject", teamLogID(c.ID), "level", onlineAgentLevelLabel(c.Level), "outcome", "saved")
	}
	log.Printf("[TEAM_SHARE] event=set_access project=%s agent=%s actor=%s audience=%s pair_access=%s shared=%t ask_people=%d org_shared=%t org_teams=%d org_people=%d expires_at=%s",
		plan.project, plan.stored, teamLogID(person), plan.next.audience(), crewPairAccessLogLabel(plan.next.PairAccess),
		plan.next.Shared, len(plan.next.AskPeople), plan.next.OrgShared, len(plan.next.OrgAskTeams), len(plan.next.OrgAskPeople), expires)
	return nil
}

// onlineAgentLevelLabel is a Share level as the [ONLINE_AGENT] lines name it (spec §10).
func onlineAgentLevelLabel(level apicontract.TeamShareAccessLevel) string {
	switch level {
	case apicontract.TeamShareAccessView:
		return "pair_view"
	case apicontract.TeamShareAccessCollaborate:
		return "pair_reply"
	case apicontract.TeamShareAccessAsk:
		return "ask"
	}
	return "none"
}

func sortedStringMapKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedBoolMapKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k, ok := range m {
		if ok {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

func accessChangesToolArg(raw any) ([]apicontract.TeamShareAccessChange, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, true, errShareAmbiguousChange
	}
	var out []apicontract.TeamShareAccessChange
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, true, errShareAmbiguousChange
	}
	if err := validateAccessChangesShape(out); err != nil {
		return nil, true, err
	}
	return out, true, nil
}
