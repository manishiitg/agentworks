package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	unifiedevents "github.com/manishiitg/mcpagent/events"
)

type catalogPublication struct {
	release     string
	GitHub      string                         `json:"github,omitempty"`
	Name        string                         `json:"name,omitempty"`
	Description string                         `json:"description,omitempty"`
	Choice      string                         `json:"choice,omitempty"`
	Files       []companyskills.SkillFileInput `json:"files"`
	Access      string                         `json:"access"`
	Users       []string                       `json:"allowed_users"`
	Teams       []string                       `json:"allowed_teams"`
}

func validatePluginTargets(actor companyskills.Actor, users, teams []string) error {
	if len(users)+len(teams) == 0 {
		return nil
	}
	people, groups := listCompanySkillTargets(actor, "")
	known := map[string]bool{}
	for _, p := range people {
		known["user:"+p.ID] = true
	}
	for _, t := range groups {
		known["team:"+t.ID] = true
	}
	for _, u := range users {
		if !known["user:"+u] {
			return errors.New("choose active people from the audience list")
		}
	}
	for _, g := range teams {
		if !known["team:"+g] {
			return errors.New("choose available teams from the audience list")
		}
	}
	return nil
}

func (p catalogPublication) submit(ctx context.Context, root string, actor companyskills.Actor, preview string) (*companyskills.SkillSummary, error) {
	if p.GitHub != "" {
		if len(p.Files) != 0 {
			return nil, errors.New("share the pinned GitHub link without uploading repository files")
		}
		fields := map[string]string{"name": p.Name, "description": p.Description, "github": p.GitHub, "choice": p.Choice}
		if p.release != "" {
			fields["release"] = p.release
		}
		raw, _ := json.Marshal(fields)
		p.Files = []companyskills.SkillFileInput{{Path: "plugin.json", Content: string(raw)}}
	} else if p.Choice != "" || p.Name != "" || p.Description != "" {
		return nil, errors.New("provide the pinned GitHub link or use the internal plugin manifest")
	}
	if err := companyskills.CheckPublicationFiles(p.Files); err != nil {
		return nil, err
	}
	// Never send a root SKILL.md to an older server that might publish a
	// standalone skill immediately. The root manifest is mandatory.
	manifest := false
	for _, f := range p.Files {
		if f.Path == "plugin.json" {
			manifest = true
		} else if f.Path == "SKILL.md" {
			return nil, errors.New("put guides under skills/<name>/SKILL.md")
		}
	}
	if !manifest || p.Access != "users" && p.Access != "company" {
		return nil, errors.New("provide plugin.json and explicit users or company access")
	}
	if IsLocalMode() {
		s, err := remoteCompanySkillPublish(ctx, actor.UserID, root, map[string]any{"files": p.Files, "access": p.Access, "allowed_users": p.Users, "allowed_teams": p.Teams, "plugin_preview": preview, "require_explicit_access": true})
		return &s, err
	}
	store, err := companySkillsStore()
	if err != nil {
		return nil, err
	}
	if err = validatePluginTargets(actor, p.Users, p.Teams); err != nil {
		return nil, err
	}
	return store.PublishWithOptions(actor, "", p.Files, companyskills.PublishOptions{Access: p.Access, AllowedUsers: p.Users, AllowedTeams: p.Teams, AllowPlugin: true, PluginPreview: preview, RequireExplicitAccess: true})
}

func (api *StreamingAPI) publishGuidePlugin(ctx context.Context, root string, args map[string]any) (string, error) {
	owner := catalogPrincipal(ctx, root)
	turn, _ := ctx.Value(pluginReadTurnKey{}).(pluginReadTurn)
	valid := func() bool {
		return ctx.Err() == nil && owner != "" && turn.session != "" && turn.session == chatSessionIDFromContext(ctx) && isOwnerOriginatedTurn(turn.session, owner) && turn.run != "" && turn.run == api.currentConversationTurnExecutionID(turn.session) && crewProjectOwnedByCallerStrict(owner, root)
	}
	if !valid() {
		return "", pluginReadDenied("attended_owner_required")
	}
	actor := companySkillActor(ctx)
	if stringToolArg(args, "plugin_action") == "targets" {
		var people []companySkillTargetPerson
		var teams []companySkillTargetTeam
		if IsLocalMode() {
			var err error
			people, teams, err = remoteCompanySkillTargets(ctx, owner, root, "")
			if err != nil {
				return "", err
			}
		} else {
			people, teams = listCompanySkillTargets(actor, "")
		}
		data, err := json.Marshal(map[string]any{"people": people, "teams": teams})
		return string(data), err
	}
	var p catalogPublication
	raw := stringToolArg(args, "plugin_publication")
	if len(raw) > 16<<20 || json.Unmarshal([]byte(raw), &p) != nil {
		return "", errors.New("provide a JSON plugin_publication with access and files")
	}
	if err := p.pinRelease(ctx, nil); err != nil {
		return "", err
	}
	s, err := p.submit(ctx, root, actor, "")
	if err != nil {
		return "", err
	}
	if !s.PreviewOnly || s.PluginPreview == "" {
		return "", errors.New("the linked server does not support publication previews")
	}
	supplied := stringToolArg(args, "plugin_preview")
	if supplied == "" {
		data, err := json.Marshal(s)
		return string(data), err
	}
	if supplied != s.PluginPreview || !valid() || codingAgentAsksWithoutWaiting(turn.provider) {
		return "", pluginReadDenied("new_publication_preview_required")
	}
	audience := "everyone in the organization"
	if s.Access == companyskills.AccessUsers {
		audience = fmt.Sprintf("people %q and teams %q, plus the publisher and admins", s.AllowedUsers, s.AllowedTeams)
	}
	prompt := fmt.Sprintf("Publish %s (%s, %d files) to %s? Guides: %s. This makes the release available to install; it does not install it.", s.Slug, s.Version, s.FileCount, audience, strings.Join(s.PluginGuides, ", "))
	if s.PluginGitHub != "" {
		link := s.PluginGitHub
		if p.release != "" {
			if s.PluginRelease != p.release || s.PluginGitHub != p.GitHub {
				return "", errors.New("server did not verify the selected release")
			}
			repo, _, _ := strings.Cut(link, "/tree/")
			link = repo + "/releases/tag/" + p.release
		}
		prompt = fmt.Sprintf("Share %s with %s? GitHub link only: %s. No files or permissions are transferred. Recipients review before installing.", s.Slug, audience, link)
	} else {
		prompt += fmt.Sprintf(" Includes scripts: %t. No permissions transfer or scripts run.", s.HasScripts)
	}
	if liveSharedSkills() && (s.Access == companyskills.AccessCompany || len(s.AllowedTeams) > 0) {
		prompt = fmt.Sprintf("Share %s with %s? Shared instructions and future updates become available automatically. No scripts run or permissions transfer.", s.Slug, audience)
		if s.PluginGitHub != "" {
			prompt += " GitHub link only: " + s.PluginGitHub
		}
	}
	const allow = publicationChoice
	question := map[string]any{"native_request_kind": "command_approval", "questions": []any{map[string]any{"id": "plugin_publish", "header": "Publish plugin", "question": prompt, "options": []any{map[string]any{"label": "Cancel"}, map[string]any{"label": allow}}}}}
	ask, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	approved := make(chan bool, 1)
	_, err = api.waitForCodingAgentClarification(withClarificationSettled(ask, func(auto bool, a []unifiedevents.CodingAgentQuestionAnswer) {
		approved <- approvedPublication(auto, a)
	}), turn.session, turn.provider, question)
	if err != nil || ask.Err() != nil || !valid() {
		return "", pluginReadDenied("publication_interrupted")
	}
	select {
	case ok := <-approved:
		if !ok {
			return "", pluginReadDenied("publication_declined")
		}
	default:
		return "", pluginReadDenied("publication_unconfirmed")
	}
	result, err := p.submit(ctx, root, companySkillActor(ctx), supplied)
	if err != nil {
		return "", err
	}
	log.Printf("[PLUGINS] event=catalog_published actor=%s project=%s slug=%s guides=%d access=%s link_only=%t files=%d", owner, root, result.Slug, len(result.PluginGuides), result.Access, result.PluginGitHub != "", result.FileCount)
	data, err := json.Marshal(result)
	return string(data), err
}

func checkGuideAudience(actor companyskills.Actor, files []companyskills.SkillFileInput, users, teams []string) error {
	for _, f := range files {
		if f.Path == companyskills.SkillFile {
			return nil
		}
	}
	return validatePluginTargets(actor, users, teams)
}

const publicationChoice = "Publish this release"

func approvedPublication(auto bool, a []unifiedevents.CodingAgentQuestionAnswer) bool {
	return !auto && len(a) == 1 && a[0].ID == "plugin_publish" && a[0].OtherText == "" && len(a[0].SelectedLabels) == 1 && a[0].SelectedLabels[0] == publicationChoice
}
