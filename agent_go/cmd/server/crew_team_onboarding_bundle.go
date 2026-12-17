package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/featureflags"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/fsutil"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/knowledgebase"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func unifiedTeamOnboardingEnabled() bool {
	return featureflags.On("unified_team_onboarding")
}

// teamOnboardingItem is one typed entry in a Team's unified onboarding bundle (#8688).
// Secret values are never stored here; secrets live strictly in Team Vault and are
// referenced by name only.
type teamOnboardingItem struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"` // plugin | skill | command | schedule | secret | app | mcp | step
	Name          string   `json:"name"`
	Description   string   `json:"description,omitempty"`
	Version       string   `json:"version,omitempty"`
	Digest        string   `json:"digest"`
	Audience      string   `json:"audience,omitempty"` // "" or "everyone" | "specific"
	Assignees     []string `json:"assignees,omitempty"`
	AudienceLabel string   `json:"audience_label,omitempty"`
	ForMe         bool     `json:"for_me,omitempty"`
	UpdatedBy     string   `json:"updated_by,omitempty"`
	UpdatedByName string   `json:"updated_by_name,omitempty"`
	UpdatedAt     string   `json:"updated_at,omitempty"`
	Source        string   `json:"source,omitempty"`
	HasScripts    bool     `json:"has_scripts,omitempty"`

	// Direct-sync command payload
	CommandName    string `json:"command_name,omitempty"`
	CommandContent string `json:"command_content,omitempty"`

	// Direct-sync per-member Chat schedule payload
	ScheduleName   string `json:"schedule_name,omitempty"`
	ScheduleCron   string `json:"schedule_cron,omitempty"`
	ScheduleTZ     string `json:"schedule_tz,omitempty"`
	SchedulePrompt string `json:"schedule_prompt,omitempty"`

	// Interactive (MCP / prose setup) payload
	Instructions string   `json:"instructions,omitempty"`
	Checklist    []string `json:"checklist,omitempty"`
}

type teamOnboardingBundle struct {
	Project   string               `json:"project"`
	Revision  int                  `json:"revision"`
	UpdatedAt string               `json:"updated_at,omitempty"`
	UpdatedBy string               `json:"updated_by,omitempty"`
	Items     []teamOnboardingItem `json:"items"`
}

type teamOnboardingPerson struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	You  bool   `json:"you,omitempty"`
}

type teamOnboardingBundleResponse struct {
	Enabled  bool                   `json:"enabled"`
	Project  string                 `json:"project"`
	Revision int                    `json:"revision"`
	Items    []teamOnboardingItem   `json:"items"`
	People   []teamOnboardingPerson `json:"people,omitempty"`
}

var teamOnboardingBundleMu sync.Mutex

func teamOnboardingBundlePath(project string) (string, error) {
	root, err := crewroot.StateRoot()
	if err != nil || root == "" {
		return "", errors.New("Could not open Team Onboarding storage")
	}
	return filepath.Join(root, "team-onboarding-bundles", sanitizeUserIDForPath(project)+".json"), nil
}

func readTeamOnboardingBundle(project string) (teamOnboardingBundle, error) {
	file, err := teamOnboardingBundlePath(project)
	if err != nil {
		return teamOnboardingBundle{}, err
	}
	teamOnboardingBundleMu.Lock()
	defer teamOnboardingBundleMu.Unlock()
	b := teamOnboardingBundle{Project: project, Items: []teamOnboardingItem{}}
	raw, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return b, nil
		}
		return teamOnboardingBundle{}, errors.New("Could not read Team Onboarding bundle")
	}
	if json.Unmarshal(raw, &b) != nil {
		return teamOnboardingBundle{}, errors.New("Could not decode Team Onboarding bundle")
	}
	if b.Items == nil {
		b.Items = []teamOnboardingItem{}
	}
	b.Project = project
	return b, nil
}

func writeTeamOnboardingBundle(b teamOnboardingBundle) error {
	file, err := teamOnboardingBundlePath(b.Project)
	if err != nil {
		return err
	}
	teamOnboardingBundleMu.Lock()
	defer teamOnboardingBundleMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return errors.New("Could not save Team Onboarding bundle")
	}
	if err := fsutil.WriteJSONAtomic(file, b, 0600); err != nil {
		return errors.New("Could not save Team Onboarding bundle")
	}
	return nil
}

func computeOnboardingItemDigest(it teamOnboardingItem) string {
	payload, _ := json.Marshal([]any{
		"team-onboarding-v1",
		it.Kind,
		it.Name,
		it.Description,
		it.Version,
		it.Source,
		it.HasScripts,
		it.CommandName,
		it.CommandContent,
		it.ScheduleName,
		it.ScheduleCron,
		it.ScheduleTZ,
		it.SchedulePrompt,
		it.Instructions,
		it.Checklist,
	})
	sum := sha256.Sum256(payload)
	return "ob_" + hex.EncodeToString(sum[:12])
}

func onboardingItemHasCredential(it teamOnboardingItem) bool {
	fields := []string{
		it.ID, it.Name, it.Description, it.Source,
		it.CommandName, it.CommandContent,
		it.ScheduleName, it.ScheduleCron, it.ScheduleTZ, it.SchedulePrompt,
		it.Instructions,
	}
	fields = append(fields, it.Checklist...)
	for _, f := range fields {
		if f != "" && knowledgebase.ContainsCredential([]byte(f)) {
			return true
		}
	}
	return false
}

func onboardingItemAppliesTo(it teamOnboardingItem, person string) bool {
	if it.Audience != "specific" || len(it.Assignees) == 0 {
		return true
	}
	return slices.Contains(it.Assignees, person)
}

func onboardingAudienceLabel(it teamOnboardingItem, names map[string]string) string {
	if it.Audience != "specific" || len(it.Assignees) == 0 {
		return "Everyone"
	}
	labels := make([]string, 0, len(it.Assignees))
	for _, id := range it.Assignees {
		n := strings.TrimSpace(names[id])
		if n == "" {
			n = teamWayAdder(id)
		}
		if n == "" {
			n = "Teammate"
		}
		labels = append(labels, n)
	}
	return "Specific people (" + strings.Join(labels, ", ") + ")"
}

func teamOnboardingPeopleList(team crewTeam, viewer string) ([]teamOnboardingPerson, map[string]string) {
	ids := crewTeamPeopleIDs(team)
	people := make([]teamOnboardingPerson, 0, len(ids))
	names := make(map[string]string, len(ids))
	for _, id := range ids {
		name := strings.TrimSpace(teamWayAdder(id))
		if name == "" {
			name = id
		}
		names[id] = name
		people = append(people, teamOnboardingPerson{ID: id, Name: name, You: id == viewer})
	}
	return people, names
}

func (api *StreamingAPI) crewTeamOnboardingBundleView(ctx context.Context, team crewTeam, person string) (teamOnboardingBundleResponse, error) {
	project := team.ProjectID
	if !team.On || !team.member(person) {
		return teamOnboardingBundleResponse{}, errors.New("Join this Team to see its onboarding")
	}
	if !unifiedTeamOnboardingEnabled() {
		return teamOnboardingBundleResponse{Enabled: false, Project: project, Items: []teamOnboardingItem{}}, nil
	}
	people, names := teamOnboardingPeopleList(team, person)
	bundle, err := readTeamOnboardingBundle(project)
	if err != nil {
		return teamOnboardingBundleResponse{}, err
	}

	byID := map[string]teamOnboardingItem{}
	order := []string{}
	addItem := func(it teamOnboardingItem) {
		if _, exists := byID[it.ID]; !exists {
			order = append(order, it.ID)
		}
		byID[it.ID] = it
	}

	// 1. Auto-merge Team-shared plugins & standalone skills from Company Skills so existing Teams get unified onboarding with zero migration.
	if store, err := companySkillsStore(); err == nil {
		if shared, err := store.ListFor(companyskills.Actor{UserID: person, TeamIDs: []string{project}}, ""); err == nil {
			for _, sk := range shared {
				if !slices.Contains(sk.AllowedTeams, project) || sk.Slug == "" || sk.Version == "" {
					continue
				}
				kind := "skill"
				source := "company:" + sk.Slug
				id := "skill:" + sk.Slug
				if sk.IsPlugin() {
					kind = "plugin"
					source = catalogBundlePrefix + sk.Slug
					id = "plugin:" + sk.Slug
				}
				desc := strings.TrimSpace(sk.Description)
				if sk.IsPlugin() && len(sk.PluginGuides) > 0 && desc == "" {
					desc = fmt.Sprintf("%d guides: %s", len(sk.PluginGuides), strings.Join(sk.PluginGuides, ", "))
				}
				addItem(teamOnboardingItem{
					ID:            id,
					Kind:          kind,
					Name:          firstNonEmptyTrimmed(sk.Name, sk.Slug),
					Description:   desc,
					Version:       firstNonEmptyTrimmed(sk.CatalogVersion(), sk.DisplayVersion, "1.0"),
					Digest:        sk.Version,
					Audience:      "everyone",
					UpdatedBy:     firstNonEmptyTrimmed(sk.UpdatedBy, sk.PublishedBy),
					UpdatedByName: firstNonEmptyTrimmed(sk.UpdatedByName, sk.PublishedByName),
					UpdatedAt:     sk.UpdatedAt,
					Source:        source,
					HasScripts:    sk.HasScripts,
				})
			}
		}
	}

	// 2. Auto-merge Team Vault secrets and Team-shared MCP apps (names only, never values).
	if rec, err := readTeamWay(project); err == nil {
		secretNames := []string{}
		for key := range rec.AddedBy {
			if name, ok := strings.CutPrefix(key, "secret:"); ok && strings.TrimSpace(name) != "" {
				secretNames = append(secretNames, name)
			}
		}
		sort.Strings(secretNames)
		for _, name := range secretNames {
			adder := rec.AddedBy["secret:"+name]
			addItem(teamOnboardingItem{
				ID:            "secret:" + name,
				Kind:          "secret",
				Name:          name,
				Description:   "Shared in Team Vault · Ready automatically (value hidden)",
				Version:       "Vault",
				Digest:        "vault:secret:" + name,
				Audience:      "everyone",
				UpdatedBy:     adder,
				UpdatedByName: teamWayAdder(adder),
			})
		}
		appIDs := []string{}
		for _, appID := range rec.Apps {
			if strings.TrimSpace(appID) != "" {
				appIDs = append(appIDs, appID)
			}
		}
		sort.Strings(appIDs)
		for _, appID := range appIDs {
			adder := rec.AddedBy["app:"+appID]
			addItem(teamOnboardingItem{
				ID:            "app:" + appID,
				Kind:          "app",
				Name:          appID,
				Description:   "Shared in Team Vault · Ready automatically",
				Version:       "Vault",
				Digest:        "vault:app:" + appID,
				Audience:      "everyone",
				UpdatedBy:     adder,
				UpdatedByName: teamWayAdder(adder),
			})
		}
	}

	// 3. Overlay explicitly published bundle items (commands, schedules, MCPs, steps, and any plugin/skill audience overrides).
	for _, it := range bundle.Items {
		if existing, ok := byID[it.ID]; ok && (it.Kind == "plugin" || it.Kind == "skill") {
			// Keep live catalog digest/version/scripts while honoring explicit audience/assignees overrides.
			if it.Audience != "" {
				existing.Audience = it.Audience
				existing.Assignees = slices.Clone(it.Assignees)
			}
			if it.Description != "" {
				existing.Description = it.Description
			}
			byID[it.ID] = existing
			continue
		}
		addItem(it)
	}

	// Finalize audience labels and filter to items visible to caller (specific-audience items only visible to assignees or their publisher).
	out := make([]teamOnboardingItem, 0, len(order))
	for _, id := range order {
		it := byID[id]
		it.ForMe = onboardingItemAppliesTo(it, person)
		if !it.ForMe && it.UpdatedBy != person {
			continue
		}
		it.AudienceLabel = onboardingAudienceLabel(it, names)
		if it.Digest == "" {
			it.Digest = computeOnboardingItemDigest(it)
		}
		out = append(out, it)
	}

	rev := bundle.Revision
	if rev == 0 && len(out) > 0 {
		rev = 1
	}
	return teamOnboardingBundleResponse{
		Enabled:  true,
		Project:  project,
		Revision: rev,
		Items:    out,
		People:   people,
	}, nil
}

func normalizeOnboardingSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "/")
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func (api *StreamingAPI) crewTeamOnboardingBundlePublish(ctx context.Context, team crewTeam, actor string, args map[string]any) (any, error) {
	project := team.ProjectID
	if !team.On || !team.member(actor) {
		log.Printf("[TEAM_ONBOARDING] event=publish_refused project=%s actor=%s reason=not_team_member", project, actor)
		return nil, errors.New("Join this Team to publish onboarding items")
	}
	if !unifiedTeamOnboardingEnabled() {
		log.Printf("[TEAM_ONBOARDING] event=publish_refused project=%s actor=%s reason=flag_disabled", project, actor)
		return nil, errors.New("Unified Team Onboarding is not enabled on this server")
	}

	// Decode bulk items & remove_ids from args.
	var incoming []teamOnboardingItem
	if rawItems, ok := args["bundle_items"]; ok && rawItems != nil {
		encoded, err := json.Marshal(rawItems)
		if err != nil || json.Unmarshal(encoded, &incoming) != nil {
			log.Printf("[TEAM_ONBOARDING] event=publish_refused project=%s actor=%s reason=invalid_items", project, actor)
			return nil, errors.New("Provide valid onboarding bundle items")
		}
	}
	removeIDs := parseStringSliceArg(args["remove_ids"])
	if len(incoming) == 0 && len(removeIDs) == 0 {
		return nil, errors.New("Add, update, or remove at least one onboarding item")
	}
	if len(incoming) > 64 {
		return nil, errors.New("Publish at most 64 items at once")
	}

	validMembers := map[string]bool{}
	for _, id := range crewTeamPeopleIDs(team) {
		validMembers[id] = true
	}

	now := time.Now().UTC().Format(time.RFC3339)
	actorName := firstNonEmptyTrimmed(teamWayAdder(actor), actor)

	bundle, err := readTeamOnboardingBundle(project)
	if err != nil {
		return nil, err
	}
	existingIndex := map[string]int{}
	for i, it := range bundle.Items {
		existingIndex[it.ID] = i
	}

	added, updated, removed := 0, 0, 0
	for _, item := range incoming {
		item.Kind = strings.ToLower(strings.TrimSpace(item.Kind))
		item.Name = strings.TrimSpace(item.Name)
		item.Description = strings.TrimSpace(item.Description)
		switch item.Kind {
		case "plugin", "skill", "command", "schedule", "secret", "app", "mcp", "step":
		default:
			log.Printf("[TEAM_ONBOARDING] event=publish_refused project=%s actor=%s reason=invalid_kind kind=%q", project, actor, item.Kind)
			return nil, fmt.Errorf("Unsupported onboarding item kind %q", item.Kind)
		}
		if item.Name == "" {
			return nil, errors.New("Every onboarding item needs a name")
		}
		if onboardingItemHasCredential(item) {
			log.Printf("[TEAM_ONBOARDING] event=publish_refused project=%s actor=%s reason=secret_detected kind=%s", project, actor, item.Kind)
			return nil, errors.New("Secret values can't be added to Team Onboarding. Save the key in your Vault first, then share its name with the Team.")
		}
		if item.Kind == "command" {
			item.CommandName = normalizeOnboardingSlug(firstNonEmptyTrimmed(item.CommandName, item.Name))
			if item.CommandName == "" || strings.TrimSpace(item.CommandContent) == "" {
				return nil, fmt.Errorf("Slash command %q needs a name and prompt content", item.Name)
			}
			if !strings.HasPrefix(item.Name, "/") {
				item.Name = "/" + item.CommandName
			}
		}
		if item.Kind == "schedule" {
			item.ScheduleName = firstNonEmptyTrimmed(item.ScheduleName, item.Name)
			item.ScheduleCron = strings.TrimSpace(item.ScheduleCron)
			item.ScheduleTZ = strings.TrimSpace(item.ScheduleTZ)
			item.SchedulePrompt = strings.TrimSpace(item.SchedulePrompt)
			if item.ScheduleCron == "" || item.SchedulePrompt == "" {
				return nil, fmt.Errorf("Schedule %q needs a cron expression and prompt", item.Name)
			}
		}
		if item.Kind == "plugin" && item.Source == "" {
			item.Source = catalogBundlePrefix + normalizeOnboardingSlug(item.Name)
		}
		if item.Kind == "skill" && item.Source == "" {
			item.Source = "company:" + normalizeOnboardingSlug(item.Name)
		}
		if strings.TrimSpace(item.ID) == "" {
			slug := normalizeOnboardingSlug(firstNonEmptyTrimmed(item.CommandName, item.ScheduleName, item.Name))
			if slug == "" {
				return nil, errors.New("Every onboarding item needs a valid name")
			}
			item.ID = item.Kind + ":" + slug
		}

		// Audience: default "everyone"; optional "specific" with validated Team members.
		item.Audience = strings.ToLower(strings.TrimSpace(item.Audience))
		if item.Audience == "specific" && len(item.Assignees) > 0 {
			clean := make([]string, 0, len(item.Assignees))
			for _, u := range item.Assignees {
				u = strings.TrimSpace(u)
				if !validMembers[u] {
					log.Printf("[TEAM_ONBOARDING] event=publish_refused project=%s actor=%s reason=invalid_assignee", project, actor)
					return nil, errors.New("Choose specific people from this Team's members")
				}
				if !slices.Contains(clean, u) {
					clean = append(clean, u)
				}
			}
			sort.Strings(clean)
			item.Assignees = clean
		} else {
			item.Audience = "everyone"
			item.Assignees = nil
		}

		item.UpdatedBy = actor
		item.UpdatedByName = actorName
		item.UpdatedAt = now
		if item.Version == "" {
			item.Version = "v1.0"
		}
		item.Digest = computeOnboardingItemDigest(item)

		if idx, exists := existingIndex[item.ID]; exists {
			bundle.Items[idx] = item
			updated++
		} else {
			existingIndex[item.ID] = len(bundle.Items)
			bundle.Items = append(bundle.Items, item)
			added++
		}
	}

	if len(removeIDs) > 0 {
		drop := map[string]bool{}
		for _, id := range removeIDs {
			drop[strings.TrimSpace(id)] = true
		}
		kept := make([]teamOnboardingItem, 0, len(bundle.Items))
		for _, it := range bundle.Items {
			if drop[it.ID] {
				removed++
				continue
			}
			kept = append(kept, it)
		}
		bundle.Items = kept
	}

	bundle.Revision++
	bundle.UpdatedAt = now
	bundle.UpdatedBy = actor
	if err := writeTeamOnboardingBundle(bundle); err != nil {
		return nil, err
	}

	// Instant push on every add, upgrade, or removal (#8688).
	pushCrewTeamRecordChangedForce(team)
	signalSharedGuidance()
	log.Printf("[TEAM_ONBOARDING] event=published project=%s actor=%s revision=%d added=%d updated=%d removed=%d", project, actor, bundle.Revision, added, updated, removed)
	log.Printf("[TEAM_ONBOARDING] event=pushed project=%s revision=%d", project, bundle.Revision)

	view, err := api.crewTeamOnboardingBundleView(ctx, team, actor)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"bundle":  view,
		"added":   added,
		"updated": updated,
		"removed": removed,
		"notice":  fmt.Sprintf("Published Team Onboarding rev %d (%d added, %d updated, %d removed).", bundle.Revision, added, updated, removed),
	}, nil
}
