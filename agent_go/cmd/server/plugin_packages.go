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
	if input.Scope == "personal" && actor == "" {
		log.Printf("[PLUGINS] event=refused project=%s reason=personal_owner_required", root)
		return nil, fmt.Errorf("use your own project chat to manage personal plugins")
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
		log.Printf("[PLUGINS] event=package scope=%q action=%q user=%s project=%s selected=%d", input.Scope, input.Action, user.UserID, ref.Root, len(input.Selected))
	}
	return result, nil
}

func pluginPackagesHandler(w http.ResponseWriter, r *http.Request) {
	var input pluginbundle.Request
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 24<<20)).Decode(&input) != nil {
		http.Error(w, "Choose a package up to 16 MiB.", 400)
		return
	}
	result, err := projectPluginRequest(r.Context(), r.URL.Query().Get("workspace_path"), input)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeAgentProfileJSON(w, 200, result)
}

type pluginToolCallKey struct{}

func pluginTool(ctx context.Context, root string, args map[string]any) (string, error) {
	ctx = context.WithValue(ctx, pluginToolCallKey{}, true)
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
	result, err := projectPluginRequest(ctx, root, input)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(result)
	return string(raw), err
}
