package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
)

// References are relative to the recipient's linked organization. Team
// callers keep the references server-side, never forwarding the sender's
// catalog, install marker, account, access list or package files.
type catalogPluginRef struct {
	ID     string `json:"id"`
	Digest string `json:"digest"`
}

type resolvedCatalogPlugin struct {
	catalogPluginRef
	Name           string `json:"name"`
	State          string `json:"state"`
	VersionDiffers bool   `json:"version_differs,omitempty"`
}

// nil refs is explicit discovery; an empty, non-nil set (including a
// note-only fork) must never expand into the catalog.
func resolveCatalogPlugins(ctx context.Context, root string, refs []catalogPluginRef) ([]resolvedCatalogPlugin, error) {
	person := personalPluginActor(ctx, root)
	u := GetUserFromContext(ctx)
	if person == "" || u == nil || u.ExecutionPrincipal != nil || u.Scope != "" || u.BotRouteGrant != "" || u.Provider == "bot_owner" || u.Provider == "bot_route" || u.Provider == slackDMProvider || !crewProjectOwnedByCallerStrict(person, root) || ctx.Value(pluginToolCallKey{}) != nil && !isOwnerOriginatedTurn(chatSessionIDFromContext(ctx), person) {
		log.Printf("[PLUGINS] event=catalog_refused reason=recipient_project_required")
		return nil, errors.New("open your own project to check published plugins")
	}
	if refs != nil && len(refs) == 0 {
		return []resolvedCatalogPlugin{}, nil
	}
	var items []companyskills.SkillSummary
	if IsLocalMode() {
		conn, ok, why := companySkillsRemoteServerFor(person, root)
		if !ok {
			return nil, remoteCompanySkillsNotLinkedError(why)
		}
		// A stale picker snapshot cannot establish current visibility.
		result, _, failure := remoteCompanySkillsListFresh(ctx, person, conn, "")
		if failure != nil {
			return nil, failure
		}
		items = result.Skills
	} else {
		store, err := companySkillsStore()
		if err != nil {
			return nil, errors.New("the plugin catalog is unavailable")
		}
		items, err = store.ListFor(companySkillActor(ctx), "")
		if err != nil {
			return nil, errors.New("the plugin catalog is unavailable")
		}
	}
	return joinCatalogPlugins(items, refs, func() (*skills.WorkspaceInventory, error) {
		return skills.DiscoverSkillsFor(skills.WithPluginActor(ctx, person), getWorkspaceAPIURL(), root)
	})
}

// Only iterate visible releases. Unpublished, restricted and nonexistent
// references all disappear, even when there is still a local copy.
func joinCatalogPlugins(visible []companyskills.SkillSummary, refs []catalogPluginRef, inventory func() (*skills.WorkspaceInventory, error)) ([]resolvedCatalogPlugin, error) {
	requested := make(map[string][]string, len(refs))
	for _, ref := range refs {
		requested[ref.ID] = append(requested[ref.ID], ref.Digest)
	}
	out := []resolvedCatalogPlugin{}
	for _, item := range visible {
		id := companySkillSourcePrefix + item.Slug
		pins, ok := requested[id]
		if refs != nil && !ok || item.Slug == "" || item.Version == "" {
			continue
		}
		row := resolvedCatalogPlugin{catalogPluginRef: catalogPluginRef{id, item.Version}, Name: item.Name, State: "available"}
		for _, pin := range pins {
			if pin != "" && pin != item.Version {
				row.VersionDiffers = true
			}
		}
		out = append(out, row)
	}
	if len(out) == 0 {
		return out, nil
	}
	inv, err := inventory()
	if err != nil || inv == nil {
		return nil, errors.New("could not verify installed plugins in this project")
	}
	byName := map[string]*skills.Skill{}
	for i := range inv.Skills {
		sk := &inv.Skills[i]
		name := strings.ToLower(sk.FolderName)
		if _, seen := byName[name]; seen {
			byName[name] = nil
		} else {
			byName[name] = sk
		}
	}
	for i := range out {
		row := &out[i]
		slug := strings.TrimPrefix(row.ID, companySkillSourcePrefix)
		sk, found := byName[slug]
		if !found {
			continue
		}
		var marker companySkillRecord
		switch {
		case sk == nil || sk.FolderName != slug || sk.SourceType == "plugin" || json.Unmarshal([]byte(sk.BrainSource), &marker) != nil || marker.resolvedSlug() != slug || marker.Version == "":
			row.State = "name_conflict"
		case sk.BrainEdited || sk.ValidationError != "":
			row.State = "local_changes"
		case marker.Version != row.Digest:
			row.State = "different_version"
		default:
			row.State = "installed"
		}
	}
	return out, nil
}
