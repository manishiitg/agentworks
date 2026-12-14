package server

import (
	"context"
	"fmt"
	"strings"

	todo_creation_human "github.com/manishiitg/coding-agent-loop/agent_go/pkg/orchestrator/agents/workflow/step_based_workflow"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

// buildSkillCallbacks creates SkillCallbacks that bridge the workshop tools
// to the workspace skills API. Returns nil-safe callbacks.
func (api *StreamingAPI) buildSkillCallbacks() *todo_creation_human.SkillCallbacks {
	return api.buildSkillCallbacksForProduct("")
}

func skillSelectionHintForContext(ctx context.Context, productID, skillNames string) string {
	if root, _ := ctx.Value(externalCrewMCPPlaceKey{}).(string); root != "" && productID == "work" {
		return "Use settings with this crew_id to inspect and select installed skills for future project turns, or use Setup > Skills in the app."
	}
	return skillSelectionHint(productID, skillNames)
}

func skillSelectionHint(productID, skillNames string) string {

	if strings.EqualFold(strings.TrimSpace(productID), "work") {
		return fmt.Sprintf("%s can be loaded immediately with read_skill. To attach it automatically on future project turns, call skills(action=\"select\", skill=\"<folder-name>\"); project persists that selection in workflow.json and also shows it in Setup > Skills.", skillNames)
	}
	return fmt.Sprintf("Use update_workflow_config to add %s to the workflow's selected skills.", skillNames)
}

// projectSkillCallbacks points install, import and uninstall at one project's
// skills folder; listing and uninstall use that same workspace inventory.
func projectSkillCallbacks(base *todo_creation_human.SkillCallbacks, projectSkillsDir, productID string) *todo_creation_human.SkillCallbacks {
	wsURL := getWorkspaceAPIURL()
	scoped := *base
	workspacePath := strings.TrimSuffix(projectSkillsDir, "/skills")
	scoped.ListSkills = func(ctx context.Context) (string, error) {
		actor := mySkillsPerson(ctx)
		if isOwnerOriginatedTurn(chatSessionIDFromContext(ctx), actor) {
			ctx = withCatalogReader(ctx, personalPluginActor(ctx, workspacePath), workspacePath)
		}
		inventory, err := skills.DiscoverSkillsFor(ctx, wsURL, workspacePath)
		if err != nil {
			return "", err
		}
		syncInstalledCompanySkills(ctx, companySkillActor(ctx), wsURL, workspacePath, inventory)
		person := mySkillsPerson(ctx)
		syncMySkills(ctx, person, wsURL, workspacePath, inventory)
		mine := placeMySkills(ctx, person, workspacePath, inventory)
		var sb strings.Builder
		fmt.Fprintf(&sb, "## Skills in this workspace (%d)\n", len(inventory.Skills))
		companyVersions := companySkillCurrentVersions(ctx, inventory.Skills)
		for _, skill := range inventory.Skills {
			fmt.Fprintf(&sb, "- **%s** (folder %s, path %s): %s", skill.Frontmatter.Name, skill.FolderName, skill.FilePath, skill.Frontmatter.Description)
			sb.WriteString(companySkillUpdateNote(skill, companyVersions))
			if skill.Everywhere {
				sb.WriteString(" [on all the person's computers]")
			}
			if len(skill.UsedBy) > 0 {
				fmt.Fprintf(&sb, " — %s", strings.Join(skill.UsedBy, ", "))
			}
			sb.WriteString("\n")
		}
		sb.WriteString(mySkillsNote(mine))
		return sb.String(), nil
	}
	scoped.InstallSkill = func(ctx context.Context, source string) (string, error) {
		if slug, fromCompany := companySkillSlug(source); fromCompany {
			return installCompanySkill(ctx, wsURL, workspacePath, slug, productID)
		}
		result, err := skills.ImportToWorkspaceDir(ctx, wsURL, source, projectSkillsDir)
		if err != nil {
			return "", fmt.Errorf("failed to install skill: %w", err)
		}
		if len(result.InstalledSkills) == 0 {
			return "", fmt.Errorf("no skills were installed; check the source")
		}
		autoSelectInstalledWorkspaceSkills(ctx, workspacePath, result.InstalledSkills...)
		return fmt.Sprintf("Installed and enabled in this project: %s (available in `/` and to the agent on the next turn).", strings.Join(result.InstalledSkills, ", ")), nil
	}
	scoped.ImportSkill = func(ctx context.Context, githubURL, token string) (string, error) {
		resp, err := skills.ImportGitHubSkillInto(wsURL, githubURL, token, projectSkillsDir)
		if err != nil {
			return "", fmt.Errorf("failed to import skill: %w", err)
		}
		if !resp.Success {
			return "", fmt.Errorf("failed to import skill: %s", resp.Error)
		}
		autoSelectInstalledWorkspaceSkills(ctx, workspacePath, resp.SkillName)
		return fmt.Sprintf("Installed and enabled skill **%s** in this project (available in `/` and to the agent on the next turn).", resp.SkillName), nil
	}
	scoped.DeleteSkill = func(ctx context.Context, folderName string) error {
		err := skills.UninstallSkillIn(ctx, wsURL, workspacePath, folderName)
		if err == nil {
			invalidateWorkspaceCompanySkillSync(workspacePath)
			autoDeselectUninstalledWorkspaceSkill(ctx, workspacePath, folderName)
		}
		return err
	}
	return &scoped
}

func (api *StreamingAPI) buildSkillCallbacksForProduct(productID string) *todo_creation_human.SkillCallbacks {
	return &todo_creation_human.SkillCallbacks{
		ListSkills: func(ctx context.Context) (string, error) { return "", fmt.Errorf("choose a workspace to list skills") },
		ImportSkill: func(ctx context.Context, githubURL, token string) (string, error) {
			return "", fmt.Errorf("choose a workspace to import skills")
		},
		DeleteSkill: func(ctx context.Context, folderName string) error {
			return fmt.Errorf("choose a workspace to uninstall skills")
		},
		SearchSkills: func(ctx context.Context, query string) (string, error) {
			// Company skills first, then the public registry.
			company := companySkillSearch(ctx, query)
			results, err := skills.FindSkills(ctx, query)
			if err != nil {
				if company != "" {
					return company, nil
				}
				return "", fmt.Errorf("failed to search skills: %w", err)
			}
			if len(results) == 0 {
				if company != "" {
					return company, nil
				}
				return "No skills found matching your query.", nil
			}
			var sb strings.Builder
			sb.WriteString(company)
			sb.WriteString(fmt.Sprintf("## Public registry results (%d found)\n\n", len(results)))
			sb.WriteString("Install with: `install_skill` tool using the source value.\n\n")
			for _, r := range results {
				sb.WriteString(fmt.Sprintf("- **%s** (%s) — %s\n", r.Skill, r.Source, r.Installs))
			}
			return sb.String(), nil
		},
		InstallSkill: func(ctx context.Context, source string) (string, error) {
			return "", fmt.Errorf("choose a workspace to install skills")
		},
	}
}

func (api *StreamingAPI) registerMultiAgentSkillTools(registrar interface {
	RegisterCustomTool(string, string, map[string]interface{}, func(context.Context, map[string]interface{}) (string, error), string) error
}, disabled func(string) bool, productID ...string) error {
	activeProductID := ""
	if len(productID) > 0 {
		activeProductID = productID[0]
	}
	return api.registerMultiAgentSkillToolsIn(registrar, disabled, activeProductID, "")
}

// registerMultiAgentSkillToolsIn registers the skill tools. A non-empty
// projectSkillsDir (a private Code's docs-relative skills folder) makes
// list, install, import and uninstall act on that workspace only.
func (api *StreamingAPI) registerMultiAgentSkillToolsIn(registrar interface {
	RegisterCustomTool(string, string, map[string]interface{}, func(context.Context, map[string]interface{}) (string, error), string) error
}, disabled func(string) bool, activeProductID, projectSkillsDir string) error {
	skillFuncs := api.buildSkillCallbacksForProduct(activeProductID)
	if skillFuncs == nil {
		return fmt.Errorf("skill callbacks unavailable")
	}
	if projectSkillsDir = strings.Trim(strings.TrimSpace(projectSkillsDir), "/"); projectSkillsDir != "" {
		skillFuncs = projectSkillCallbacks(skillFuncs, projectSkillsDir, activeProductID)
	}

	registerTool := func(name, description string, params map[string]interface{}, exec func(context.Context, map[string]interface{}) (string, error)) error {
		if disabled != nil && disabled(name) {
			return nil
		}
		return registrar.RegisterCustomTool(name, description, params, exec, "skill_tools")
	}

	if err := api.registerNativeSkillTools(registrar, disabled, activeProductID, projectSkillsDir); err != nil {
		return err
	}

	if err := registerTool(
		"list_skills",
		"List skills available in the workspace. Use this to inspect installed skills before selecting them in chat settings or reading their files directly.",
		map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
		func(ctx context.Context, args map[string]interface{}) (string, error) {
			return skillFuncs.ListSkills(ctx)
		},
	); err != nil {
		return err
	}

	if err := registerTool(
		"import_skill",
		"Import a skill from GitHub into the workspace. Imported skills become available for future chats and can also be read directly from the skills folder.",
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"github_url": map[string]interface{}{
					"type":        "string",
					"description": "GitHub URL of the skill to import, either a repo URL or a direct path to a skill folder.",
				},
				"token": map[string]interface{}{
					"type":        "string",
					"description": "Optional GitHub personal access token for private repositories.",
				},
			},
			"required": []string{"github_url"},
		},
		func(ctx context.Context, args map[string]interface{}) (string, error) {
			githubURL, _ := args["github_url"].(string)
			if strings.TrimSpace(githubURL) == "" {
				return "github_url is required.", nil
			}
			token, _ := args["token"].(string)
			return skillFuncs.ImportSkill(ctx, githubURL, token)
		},
	); err != nil {
		return err
	}

	if projectSkillsDir != "" {
		if err := registerTool(
			"set_skill_place",
			"Choose where the person can use one of their skills: all (all their computers; on a Mac), mac (this Mac only), add (put a skill that is on all their computers into this project) or remove (take it off all their computers; projects keep their copy).",
			map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"folder_name": map[string]interface{}{"type": "string", "description": "The skill folder name returned by list_skills."},
					"place":       map[string]interface{}{"type": "string", "enum": []string{"all", "mac", "add", "remove"}, "description": "Where the skill can be used."},
					"replace":     map[string]interface{}{"type": "boolean", "description": "With place=all: replace a different skill of the same name on all their computers. Only after the person agrees."},
				},
				"required": []string{"folder_name", "place"},
			},
			func(ctx context.Context, args map[string]interface{}) (string, error) {
				replace, _ := args["replace"].(bool)
				out, err := setSkillPlace(ctx, mySkillsPerson(ctx), strings.TrimSuffix(projectSkillsDir, "/skills"), externalArg(args, "folder_name"), externalArg(args, "place"), replace)
				if err != nil {
					return "", err
				}
				return out.Message, nil
			},
		); err != nil {
			return err
		}
	}

	if err := registerTool(
		"uninstall_skill",
		"Remove an installed skill from the workspace. Use list_skills first to confirm the folder name.",
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"folder_name": map[string]interface{}{
					"type":        "string",
					"description": "The skill folder name returned by list_skills.",
				},
			},
			"required": []string{"folder_name"},
		},
		func(ctx context.Context, args map[string]interface{}) (string, error) {
			folderName, _ := args["folder_name"].(string)
			if strings.TrimSpace(folderName) == "" {
				return "folder_name is required.", nil
			}
			if err := skillFuncs.DeleteSkill(ctx, folderName); err != nil {
				return "", fmt.Errorf("failed to uninstall skill %q: %w", folderName, err)
			}
			return fmt.Sprintf("Successfully uninstalled skill %q from workspace.", folderName), nil
		},
	); err != nil {
		return err
	}

	if err := registerTool(
		"search_skills",
		"Search the company skills registry and the public skills registry. Use install_skill with a returned source value (company:<slug> or public source) to install one into this workspace.",
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{
					"type":        "string",
					"description": "Search terms such as 'browser automation', 'social media', or 'data analysis'.",
				},
			},
			"required": []string{"query"},
		},
		func(ctx context.Context, args map[string]interface{}) (string, error) {
			query, _ := args["query"].(string)
			if strings.TrimSpace(query) == "" {
				return "query is required.", nil
			}
			return skillFuncs.SearchSkills(ctx, query)
		},
	); err != nil {
		return err
	}

	if err := registerTool(
		"install_skill",
		"Install one skill with owner/repo@skill-name or company:slug. For a project plugin inspect owner/repo first. Review the returned skills and scripts with the user before installing or updating. Pass the exact preview digest, chosen names and installed base digest for updates. Never run scripts during installation.",
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"plugin_scope":       map[string]any{"type": "string", "enum": []string{"project", "personal"}, "description": "Omit for inspection: new installs default to personal across eligible projects on this host; existing project pins stay project-only. Confirm in resolved_scope. Choose project explicitly for a new project-only install. Never retry unavailable personal access in another scope without asking. For personal changes use the base from personal, not installed. Project pins win."},
				"plugin_action":      map[string]any{"type": "string", "enum": []string{"list", "resolve", "used", "publish", "targets", "inspect", "install", "rollback", "remove", "hide", "show", "read_pull", "revoke_reads", "sync_list", "sync_save", "sync_restore", "sync_forget"}, "description": "With source=plugins and plugin_scope=personal: sync_list lists my saved pins; sync_save saves an installed selection; sync_restore reinstalls only matching content here; sync_forget removes only the saved pin. Changes require plugin_id, plugin_revision if saved, plugin_base if locally installed (except forget), and owner confirmation. Use targets for allowed people and teams. Use publish with source=plugins and plugin_publication for preview, then repeat with plugin_preview for owner confirmation. Inspect company-plugin:slug before installing a published bundle. Use used with source=plugins for confirmed server-side reads of installed organization guides in this chat, excluding unconfirmed native use. Use resolve with source=plugins to check accessible organization skill plugins without installing. Optional plugin_id=company:slug and plugin_digest compare a reference. Review version differences and local changes before installing. For an explicitly selected plugin with github.pull.read, read_pull with source=plugins, plugin_repo and plugin_pull asks the owner in chat. revoke_reads needs plugin_id. Hide/show a personal plugin in this project only using source=plugins, plugin_scope=personal, plugin_id and current plugin_base. Use source=plugins for list, rollback or remove."},
				"plugin_publication": map[string]any{"type": "string", "description": "JSON: access company or users, allowed_users and allowed_teams as ID arrays. Third-party: name (slug), description, github (prefer https://github.com/owner/repo/releases/tag/v1.2.3; a /tree/<40 lowercase commit SHA> also works; show the version, not hashes), optional choice from inspection; no files. Internal: files as path/content objects including plugin.json with name, description and files (array listing every other path), commands/<name>.md, skills/<name>/SKILL.md and all required support files. Scripts require admin. For legacy guides only, omit manifest files list. Do not include credentials, local settings or grants. Inspect the whole plugin and confirm audience before publishing."},
				"plugin_preview":     map[string]any{"type": "string", "description": "Exact reviewed plugin publication preview digest. Only after showing the audience and contents."},
				"plugin_repo":        map[string]any{"type": "string", "description": "Exact owner/repository for read_pull."},
				"plugin_pull":        map[string]any{"type": "string", "description": "Positive pull number for read_pull."},
				"plugin_id":          map[string]any{"type": "string", "description": "Exact package id returned by inspection."},
				"plugin_choice":      map[string]any{"type": "string", "description": "One entry from choices, if prompted."},
				"plugin_digest":      map[string]any{"type": "string", "description": "Reviewed preview digest for installation."},
				"plugin_revision":    map[string]any{"type": "string", "description": "Exact revision from sync_list. Omit for a new pin."},
				"plugin_base":        map[string]any{"type": "string", "description": "Current installed digest for update, rollback or removal."},
				"plugin_skills":      map[string]any{"type": "string", "description": "Comma-separated selected skill names from the preview."},
				"source": map[string]interface{}{
					"type":        "string",
					"description": "owner/repo@skill-name, company:slug, project plugin GitHub URL, plugin@owner/repo or plugins for management.",
				},
			},
			"required": []string{"source"},
		},
		func(ctx context.Context, args map[string]interface{}) (string, error) {
			source, _ := args["source"].(string)
			if strings.TrimSpace(source) == "" {
				return "source is required (e.g. 'owner/repo@skill-name').", nil
			}
			if stringToolArg(args, "plugin_action") != "" || strings.HasPrefix(projectSkillsDir, "Crew/") && (pluginbundle.IsPackageSource(source) || strings.HasPrefix(source, catalogBundlePrefix)) {
				return api.pluginTool(ctx, strings.TrimSuffix(projectSkillsDir, "/skills"), args)
			}
			return skillFuncs.InstallSkill(ctx, source)
		},
	); err != nil {
		return err
	}

	return nil
}
