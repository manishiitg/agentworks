package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

// References are relative to the recipient's linked organization. Team
// callers keep the references server-side, never forwarding the sender's
// catalog, install marker, account, access list or package files.
type catalogPluginRef struct {
	ID     string `json:"id"`
	Digest string `json:"digest"`
}

// Setup, notifications and installation must agree even when a linked
// GitHub release has no inline guides. Never resolve a bundle as a skill.
func catalogReference(item companyskills.SkillSummary) catalogPluginRef {
	prefix := companySkillSourcePrefix
	if item.IsPlugin() {
		prefix = catalogBundlePrefix
	}
	return catalogPluginRef{prefix + item.Slug, item.Version}
}

type resolvedCatalogPlugin struct {
	Release string `json:"release,omitempty"`
	catalogPluginRef
	GitHub         string   `json:"github,omitempty"`
	Guides         []string `json:"guides,omitempty"`
	Name           string   `json:"name"`
	State          string   `json:"state"`
	VersionDiffers bool     `json:"version_differs,omitempty"`
}

// nil refs is explicit discovery; an empty, non-nil set (including a
// note-only fork) must never expand into the catalog.
func resolveCatalogPlugins(ctx context.Context, root string, refs []catalogPluginRef) ([]resolvedCatalogPlugin, error) {
	person, reason := catalogCaller(ctx, root)
	if reason != "" {
		return nil, catalogCallerError("resolve", reason)
	}
	if refs != nil && len(refs) == 0 {
		return []resolvedCatalogPlugin{}, nil
	}
	items, policy, err := visiblePluginCatalog(ctx, person, root)
	if err != nil {
		return nil, err
	}
	rows, err := joinCatalogPlugins(items, refs, func() (*skills.WorkspaceInventory, error) {
		return skills.DiscoverSkillsFor(skills.WithPluginActor(ctx, person), getWorkspaceAPIURL(), root)
	})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.GitHub == "" && len(row.Guides) == 0 {
			continue
		}
		inventory, err := workspacePluginRequest(ctx, root, pluginbundle.Request{Action: "list"})
		if err != nil {
			return nil, err
		}
		if err := matchCatalogBundles(rows, inventory, policy.binding); err != nil {
			return nil, err
		}
		break
	}
	return rows, nil
}

// Only iterate visible releases. Unpublished, restricted and nonexistent
// references all disappear, even when there is still a local copy.
func joinCatalogPlugins(visible []companyskills.SkillSummary, refs []catalogPluginRef, inventory func() (*skills.WorkspaceInventory, error)) ([]resolvedCatalogPlugin, error) {
	requested := make(map[string][]string, len(refs))
	for _, ref := range refs {
		requested[ref.ID] = append(requested[ref.ID], ref.Digest)
	}
	out := []resolvedCatalogPlugin{}
	needsStandalone := false
	for _, item := range visible {
		ref := catalogReference(item)
		pins, ok := requested[ref.ID]
		if refs != nil && !ok || item.Slug == "" || item.Version == "" {
			continue
		}
		row := resolvedCatalogPlugin{catalogPluginRef: ref, Name: item.Name, GitHub: item.PluginGitHub, Release: item.PluginRelease, Guides: item.PluginGuides, State: "available"}
		for _, pin := range pins {
			if pin != "" && pin != item.Version {
				row.VersionDiffers = true
			}
		}
		out = append(out, row)
		if row.GitHub == "" && len(row.Guides) == 0 {
			needsStandalone = true
		}
	}
	if !needsStandalone {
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
		if row.GitHub != "" || len(row.Guides) > 0 {
			continue
		}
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

const catalogBundlePrefix = "company-plugin:"

func requestCatalogBundle(ctx context.Context, root string, input pluginbundle.Request) (map[string]any, error) {
	owner, reason := catalogCaller(ctx, root)
	if reason != "" {
		return nil, catalogCallerError(input.Action, reason)
	}
	slug := strings.TrimPrefix(input.Source, catalogBundlePrefix)
	if len(input.Archive) != 0 || input.Choice != "" || slug == "" || companyskills.NormalizeSlug(slug) != slug || (input.Action != "inspect" && input.Action != "install") {
		log.Printf("[PLUGINS] event=catalog_refused reason=invalid_source")
		return nil, errors.New("inspect a published plugin from your own project")
	}
	// Resolve on BOTH preview and install. Package bytes and the reviewed
	// selection digest cannot be supplied as evidence of current access.
	var pkg *companyskills.SkillPackage
	var err error
	if IsLocalMode() {
		conn, ok, why := companySkillsRemoteServerFor(owner, root)
		if !ok {
			return nil, remoteCompanySkillsNotLinkedError(why)
		}
		policy, visible, checkErr := linkedPluginCatalog(ctx, owner, conn)
		if checkErr != nil {
			return nil, checkErr
		}
		input.CatalogBinding = policy.binding
		pkg, err = remoteCompanySkillGetFrom(ctx, owner, conn, slug)
		if pkg != nil && !slices.ContainsFunc(visible, func(item companyskills.SkillSummary) bool {
			return item.IsPlugin() && item.Slug == slug && item.Version == pkg.Version
		}) {
			log.Printf("[PLUGINS] event=catalog_refused reason=release_changed actor=%s", owner)
			return nil, errors.New("the published release changed; refresh and review it again")
		}
	} else {
		pkg, err = fetchCompanySkillPackage(ctx, companySkillActor(ctx), root, slug)
	}
	if err != nil || pkg == nil || pkg.Slug != slug || !pkg.IsPlugin() {
		log.Printf("[PLUGINS] event=catalog_refused reason=release_unavailable actor=%s", owner)
		return nil, errors.New("this published plugin is unavailable")
	}
	input.Archive, err = companyskills.PluginArchive(pkg)
	if err != nil {
		return nil, err
	}
	return projectPluginRequest(withCatalogReader(ctx, owner, root), root, input)
}

func matchCatalogBundles(rows []resolvedCatalogPlugin, inventory map[string]any, binding string) error {
	type installed struct {
		Binding       string `json:"catalog_binding"`
		PolicyBlocked bool   `json:"policy_blocked"`
		Current       struct {
			Source         string `json:"source"`
			Version        string `json:"version"`
			UpstreamSkills int    `json:"upstream_skills"`
			Skills         []struct {
				Name string `json:"name"`
			} `json:"skills"`
		} `json:"current"`
		Hidden bool `json:"hidden"`
	}
	bySource := map[string]installed{}
	for _, scope := range []string{"personal", "installed"} {
		raw, err := json.Marshal(inventory[scope])
		var packages []installed
		if err != nil || json.Unmarshal(raw, &packages) != nil {
			return errors.New("could not verify installed plugin releases")
		}
		for _, pkg := range packages {
			bySource[pkg.Current.Source] = pkg
		}
	}
	for i := range rows {
		row := &rows[i]
		if row.GitHub == "" && len(row.Guides) == 0 {
			continue
		}
		pkg, ok := bySource[row.ID]
		if !ok {
			continue
		}
		switch {
		case pkg.PolicyBlocked || pkg.Binding != binding:
			row.State = "policy_blocked"
		case pkg.Hidden:
			row.State = "hidden"
		case pkg.Current.Version != row.Digest:
			row.State = "different_version"
		case row.GitHub != "" && len(pkg.Current.Skills) != pkg.Current.UpstreamSkills, row.GitHub == "" && len(pkg.Current.Skills) != len(row.Guides):
			row.State = "partial"
		default:
			row.State = "installed"
		}
	}
	return nil
}

func linkedPluginCatalog(ctx context.Context, owner string, c desktopConnection) (pluginSharePolicy, []companyskills.SkillSummary, error) {
	result, _, failure := remoteCompanySkillsListFresh(ctx, owner, c, "")
	if failure != nil {
		return pluginSharePolicy{}, nil, failure
	}
	binding := pluginCatalogBinding(c)
	if binding == "" || result.CurrentUserID != c.User.ID {
		logOnChange("plugin_account|"+owner+"|"+c.ID, "[PLUGINS] event=catalog_refused actor=%s reason=account_changed", owner)
		return pluginSharePolicy{}, nil, errors.New("sign in again to check your company plugins")
	}
	return pluginSharePolicy{binding: binding, withdrawals: result.Withdrawals, complete: result.PluginCatalogComplete, allow: result.AllowWithdrawnPluginCopy}, result.Skills, nil
}

func visiblePluginCatalog(ctx context.Context, person, root string) ([]companyskills.SkillSummary, pluginSharePolicy, error) {
	var items []companyskills.SkillSummary
	var err error
	var policy pluginSharePolicy
	if IsLocalMode() {
		conn, ok, why := companySkillsRemoteServerFor(person, root)
		if !ok {
			return nil, policy, remoteCompanySkillsNotLinkedError(why)
		}
		policy, items, err = linkedPluginCatalog(ctx, person, conn)
	} else {
		store, e := companySkillsStore()
		if e != nil {
			return nil, policy, errors.New("the plugin catalog is unavailable")
		}
		actor, complete := companyCatalogActor(ctx)
		items, err = store.ListFor(actor, "")
		policy.complete = complete && actor.UserID == person
		if err == nil && policy.complete && ctx.Value(pluginWithdrawalListKey{}) == true {
			policy.withdrawals = pluginWithdrawals(person, items)
		}
	}
	if err != nil {
		return nil, pluginSharePolicy{}, errors.New("the plugin catalog is unavailable")
	}
	policy.versions = map[string]string{}
	policy.previous = map[string]string{}
	for _, item := range items {
		if item.IsPlugin() {
			source := catalogBundlePrefix + item.Slug
			if _, duplicate := policy.versions[source]; duplicate {
				return nil, pluginSharePolicy{}, errors.New("duplicate plugin release; refresh the catalog")
			}
			policy.versions[source] = item.Version
			policy.previous[source] = item.PluginPreviousVersion
		}
	}
	return items, policy, nil
}

// One fresh lookup per inventory/read operation, only when it actually
// encounters an organization bundle. Never reuse across requests or turns.
func withCatalogReader(ctx context.Context, owner, root string) context.Context {
	ctx = skills.WithPluginActor(ctx, owner)
	if owner == "" {
		return ctx
	}
	lookup := sync.OnceValue(func() pluginSharePolicy {
		if !crewProjectOwnedByCallerStrict(owner, root) {
			return pluginSharePolicy{}
		}
		reader := ctx
		if claims := GetUserFromContext(ctx); claims == nil {
			reader = context.WithValue(ctx, UserContextKey, &UserClaims{UserID: owner})
		} else if claims.UserID != owner {
			return pluginSharePolicy{}
		}
		_, policy, _ := visiblePluginCatalog(reader, owner, root)
		return policy
	})
	return skills.WithCatalogCheck(ctx, func(source, version, binding string) bool {
		state, _ := lookup().status(binding, source, version)
		if state != "active" {
			logOnChange("plugin_read|"+owner+"|"+root+"|"+source, "[PLUGINS] event=catalog_refused actor=%s project=%s source=%q reason=%s", owner, root, source, state)
		}
		return state == "active"
	})
}

func catalogPrincipal(ctx context.Context, root string) string {
	person, _ := catalogCaller(ctx, root)
	return person
}

// Keep the same caller checks for discovery, inspection and installation.
// A Team listing alone cannot establish who initiated this agent turn.
func catalogCaller(ctx context.Context, root string) (string, string) {
	u := GetUserFromContext(ctx)
	switch {
	case u == nil || mySkillsPerson(ctx) == "":
		return "", "personal_session_required"
	case crewAskInputFromContext(ctx) != nil || ctx.Value(crewMacSharedAskKey{}) != nil:
		return "", "shared_ask"
	case ctx.Value(directWebhookExecutionKey{}) != nil || u.ExecutionPrincipal != nil || u.Scope != "" || u.BotRouteGrant != "" || u.Provider == "bot_owner" || u.Provider == "bot_route" || u.Provider == slackDMProvider:
		return "", "delegated_caller"
	case workflowAccessForClaims(u) == WorkflowAccessRead:
		return "", "workflow_read"
	}
	person := personalPluginActor(ctx, root)
	if person == "" {
		return "", "project_owner_required"
	}
	if !crewProjectOwnedByCallerStrict(person, root) {
		return "", "project_ownership_unverified"
	}
	if ctx.Value(pluginToolCallKey{}) != nil && !isOwnerOriginatedTurn(chatSessionIDFromContext(ctx), person) {
		return "", "owner_turn_required"
	}
	return person, ""
}

func catalogCallerError(action, reason string) error {
	log.Printf("[PLUGINS] event=catalog_refused action=%q reason=%s", action, reason)
	switch reason {
	case "owner_turn_required", "shared_ask", "delegated_caller", "workflow_read":
		return errors.New("Send the plugin request directly from your own chat in the project. A forwarded or automated request cannot install plugins for you.")
	case "personal_session_required":
		return errors.New("Sign in to AgentWorks and open your own project to check this plugin.")
	default:
		return errors.New("Open a project you own, or ask this project's owner to check and install the plugin.")
	}
}
