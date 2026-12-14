package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/skills"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

// Co-owners can manage project releases, never the primary owner's library.
func personalPluginActor(ctx context.Context, root string) string {
	actor := mySkillsPerson(ctx)
	if actor == "" || crewAskInputFromContext(ctx) != nil || ctx.Value(crewMacSharedAskKey{}) != nil || ctx.Value(directWebhookExecutionKey{}) != nil || workflowAccessForClaims(GetUserFromContext(ctx)) == WorkflowAccessRead {
		return ""
	}
	ref, ok := resolveCrewPath(ctx, actor, root)
	if !ok || ref.Rest != "" || ref.OwnerID != actor {
		return ""
	}
	return actor
}

func projectPluginRequest(ctx context.Context, root string, input pluginbundle.Request) (map[string]any, error) {
	result, err := workspacePluginRequest(ctx, root, input)
	if err == nil {
		markPluginShares(ctx, root, result)
	}
	return result, err
}

// Catalog discovery already has the authoritative visible list. Avoid
// another network lookup when matching only those previously checked rows.
func workspacePluginRequest(ctx context.Context, root string, input pluginbundle.Request) (map[string]any, error) {
	user := GetUserFromContext(ctx)
	if user == nil {
		return nil, fmt.Errorf("sign in to manage plugins")
	}
	ref, ok := resolveCrewPath(ctx, user.UserID, root)
	if !ok || ref.Rest != "" || crewAccessFor(user, ref) != crewAccessOwner || workflowAccessForClaims(user) == WorkflowAccessRead {
		log.Printf("[PLUGINS] event=refused user=%s reason=project_owner_required", user.UserID)
		return nil, fmt.Errorf("ask a project owner to manage plugins")
	}
	if user.AccessToken != nil && user.AccessToken.FileGuard != nil {
		return nil, fmt.Errorf("use a connection with full project file access to manage plugin releases")
	}
	actor := personalPluginActor(ctx, root)
	if ctx.Value(pluginToolCallKey{}) != nil && !isOwnerOriginatedTurn(chatSessionIDFromContext(ctx), actor) {
		actor = ""
	}
	if input.Scope == "" && (input.Action == "inspect" || input.Action == "install") {
		input.Scope = "default"
	}
	if (input.Scope == "personal" || input.Scope == "default") && actor == "" {
		log.Printf("[PLUGINS] event=refused project=%s reason=personal_owner_required", root)
		return nil, fmt.Errorf("personal plugins require your own project chat; choose project explicitly for this project only")
	}
	ctx = skills.WithPluginActor(ctx, actor)
	result, err := skills.PluginRequest(ctx, getWorkspaceAPIURL(), ref.Root, input)
	if err != nil {
		log.Printf("[PLUGINS] event=refused user=%s project=%s reason=package_check", user.UserID, ref.Root)
		return nil, err
	}
	if input.Action == "inspect" {
		if preview, ok := result["preview"].(map[string]any); ok && preview["skills"] != nil {
			preview["adapters"] = pluginAdapters(ctx)
			log.Printf("[PLUGINS] event=compatibility project=%s host=%s package=%v digest=%v", ref.Root, pluginHost(), preview["id"], preview["digest"])
		}
	}
	if input.Action != "list" {
		log.Printf("[PLUGINS] event=package scope=%q resolved=%v action=%q user=%s project=%s selected=%d", input.Scope, result["resolved_scope"], input.Action, user.UserID, ref.Root, len(input.Selected))
	}
	return result, nil
}

func (api *StreamingAPI) pluginPackagesHandler(w http.ResponseWriter, r *http.Request) {
	var input pluginbundle.Request
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 24<<20)).Decode(&input) != nil {
		http.Error(w, "Choose a package up to 16 MiB.", 400)
		return
	}
	ctx := r.Context()
	if input.Action == "list" && r.URL.Query().Get("withdrawals") == "1" {
		ctx = context.WithValue(ctx, pluginWithdrawalListKey{}, true)
		w.Header().Set("Cache-Control", "no-store")
	}
	result, err := api.requestPluginSource(ctx, r.URL.Query().Get("workspace_path"), input)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeAgentProfileJSON(w, 200, result)
}

type pluginToolCallKey struct{}

func (api *StreamingAPI) pluginTool(ctx context.Context, root string, args map[string]any) (string, error) {
	ctx = context.WithValue(ctx, pluginToolCallKey{}, true)
	switch stringToolArg(args, "plugin_action") {
	case "sync_list", "sync_save", "sync_forget", "sync_restore":
		return api.syncPlugin(ctx, root, args)
	case "publish", "targets":
		return api.publishGuidePlugin(ctx, root, args)
	case "used":
		owner := personalPluginActor(ctx, root)
		session := chatSessionIDFromContext(ctx)
		if owner == "" || !isOwnerOriginatedTurn(session, owner) {
			return "", pluginReadDenied("owner_required")
		}
		rows, err := resolveCatalogPlugins(ctx, root, confirmedCatalogReads(owner, root, session, false))
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(map[string]any{"confirmed_guide_reads": rows})
		return string(raw), err
	case "read_pull":
		return api.readPluginPull(ctx, root, args)
	case "revoke_reads":
		actor := personalPluginActor(ctx, root)
		id := stringToolArg(args, "plugin_id")
		if actor == "" || id == "" || !isOwnerOriginatedTurn(chatSessionIDFromContext(ctx), actor) {
			return "", pluginReadDenied("owner_required")
		}
		api.pluginReadService().revoke(actor, id)
		return "Cleared remembered reads for this plugin on this host.", nil
	}
	input := pluginbundle.Request{Scope: stringToolArg(args, "plugin_scope"), Action: stringToolArg(args, "plugin_action"), Source: stringToolArg(args, "source"), Choice: stringToolArg(args, "plugin_choice"), ID: stringToolArg(args, "plugin_id"), Digest: stringToolArg(args, "plugin_digest"), Base: stringToolArg(args, "plugin_base")}
	if input.Action == "" {
		input.Action = "inspect"
	}
	input.IncludeInventory = input.Action == "list"
	if v, ok := args["plugin_skills"].(string); ok {
		for _, s := range strings.Split(v, ",") {
			if name := strings.TrimSpace(s); name != "" {
				input.Selected = append(input.Selected, name)
			}
		}
	}
	result, err := api.requestPluginSource(ctx, root, input)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(result)
	return string(raw), err
}

// requestPluginSource is the public ingress. A native reference is only a
// lookup key: it cannot supply a path, package bytes, or an account grant.
func (api *StreamingAPI) requestPluginSource(ctx context.Context, root string, input pluginbundle.Request) (map[string]any, error) {
	// Transport-only fields and prefixes must never be supplied by clients.
	input.CatalogBinding = ""
	if strings.Contains(input.Action, ":") {
		return nil, fmt.Errorf("invalid package action")
	}
	result, err := api.applyPluginRequest(ctx, root, input)
	if err == nil {
		actor := personalPluginActor(ctx, root)
		if actor != "" {
			switch input.Action {
			case "keep", "rollback", "remove", "install", "hide", "show":
				scope, _ := result["resolved_scope"].(string)
				if scope == "" {
					scope = input.Scope
				}
				if input.ID != "" {
					affectedRoot := root
					if scope == "personal" && input.Action != "hide" && input.Action != "show" {
						affectedRoot = ""
					}
					api.pluginReadService().revokeScope(actor, input.ID, affectedRoot, scope)
				}
			}
			api.revokeInactiveShares(actor, root, result)
		}
	}
	return result, err
}
func (api *StreamingAPI) applyPluginRequest(ctx context.Context, root string, input pluginbundle.Request) (map[string]any, error) {
	if input.Action == "rollback" {
		records, err := workspacePluginRequest(ctx, root, pluginbundle.Request{Action: "list"})
		if err != nil {
			return nil, err
		}
		key := "installed"
		if input.Scope == "personal" {
			key = "personal"
		}
		rows, _ := records[key].([]any)
		for _, item := range rows {
			record, _ := item.(map[string]any)
			current, _ := record["current"].(map[string]any)
			source, _ := current["source"].(string)
			if current["id"] == input.ID && strings.HasPrefix(source, catalogBundlePrefix) {
				owner, reason := catalogCaller(ctx, root)
				if reason != "" {
					return nil, catalogCallerError("rollback", reason)
				}
				policy := currentSharePolicy(ctx, root)
				binding, _ := record["catalog_binding"].(string)
				prior, _ := record["previous"].(map[string]any)
				version, _ := prior["version"].(string)
				state, _ := policy.status(binding, source, version)
				if policy.complete && state == "active" && prior["source"] == source && input.Digest != "" && input.Digest == prior["digest"] && input.Base == current["digest"] {
					input.Source = source
					input.CatalogBinding = binding
					log.Printf("[PLUGINS] event=rollback_authorized actor=%s project=%q package=%s scope=%q", owner, root, input.ID, input.Scope)
					return projectPluginRequest(withCatalogReader(ctx, owner, root), root, input)
				}
				log.Printf("[PLUGINS] event=rollback_refused project=%q reason=previous_release_unavailable", root)
				return nil, fmt.Errorf("refresh the plugin list and review the previous release digest. Only a version still shared with you can be restored")
			}
		}
	}
	if input.Action == "keep" {
		return keepWithdrawnPlugin(ctx, root, input)
	}
	if input.Action == "resolve" {
		var refs []catalogPluginRef
		if input.ID != "" {
			refs = []catalogPluginRef{{input.ID, input.Digest}}
		} else if input.Digest != "" {
			return nil, fmt.Errorf("choose the company:slug for this digest")
		}
		rows, err := resolveCatalogPlugins(ctx, root, refs)
		if err != nil {
			return nil, err
		}
		return map[string]any{"plugins": rows}, nil
	}
	if strings.HasPrefix(input.Source, catalogBundlePrefix) {
		return requestCatalogBundle(ctx, root, input)
	}
	if !strings.HasPrefix(input.Source, "native:") {
		return projectPluginRequest(ctx, root, input)
	}
	actor := personalPluginActor(ctx, root)
	if !localDesktopImportAllowed() || actor == "" || len(input.Archive) != 0 || input.ID == "" || input.Choice != "" || (input.Action != "inspect" && input.Action != "install") || ctx.Value(pluginToolCallKey{}) != nil && !isOwnerOriginatedTurn(chatSessionIDFromContext(ctx), actor) {
		log.Printf("[PLUGINS] event=refresh_refused reason=invalid_native_request")
		return nil, fmt.Errorf("check for updates from the original project and account")
	}
	// Only refresh an existing installation in exactly its original scope.
	catalog, err := projectPluginRequest(ctx, root, pluginbundle.Request{Action: "list"})
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(catalog)
	var cat setupCatalog
	if json.Unmarshal(raw, &cat) != nil {
		return nil, fmt.Errorf("plugin list unavailable")
	}
	if !nativeInstalled(cat, input) {
		return nil, fmt.Errorf("refresh the installed plugin list before checking this source")
	}
	groups, _, _, err := api.localPluginGroups(ctx, actor, root)
	if err != nil {
		return nil, err
	}
	archive, err := nativeRefreshArchive(groups, input)
	if err != nil {
		log.Printf("[PLUGINS] event=refresh_refused project=%s reason=native_source_unavailable", root)
		return nil, err
	}
	input.Archive = archive
	return projectPluginRequest(ctx, root, input)
}
func nativeInstalled(cat setupCatalog, input pluginbundle.Request) bool {
	records := cat.Installed
	if input.Scope == "personal" {
		records = cat.Personal
	} else if input.Scope != "project" {
		return false
	}
	for _, p := range records {
		if p.Current.ID == input.ID && p.Current.Source == input.Source {
			return input.Action == "inspect" || input.Base != "" && input.Base == p.Current.Digest
		}
	}
	return false
}
func nativeRefreshArchive(groups []setupGroup, input pluginbundle.Request) ([]byte, error) {
	var match *setupGroup
	for i, g := range groups {
		if g.Scope != input.Scope || g.Reference != input.Source {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("multiple local versions found; keep one version in the original app first")
		}
		match = &groups[i]
	}
	if match != nil {
		if data, err := setupArchive(*match); err == nil {
			return data, nil
		}
	}
	return nil, fmt.Errorf("local source unavailable or unsupported; check the original app and account. Installed files were kept")
}
