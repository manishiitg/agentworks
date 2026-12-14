package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/companyskills"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
)

// A missing item is evidence only on a complete, fresh, actor-scoped list.
// Retention must be explicitly enabled by the original publishing server.
type pluginSharePolicy struct {
	binding         string
	complete, allow bool
	versions        map[string]string
}

func pluginCatalogBinding(c desktopConnection) string {
	if c.Server == "" || c.User.ID == "" || c.ID == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(c.ID+"\x00"+c.Server+"\x00"+c.User.ID)))
}

func currentSharePolicy(ctx context.Context, root string) pluginSharePolicy {
	owner, reason := catalogCaller(ctx, root)
	if reason != "" {
		return pluginSharePolicy{}
	}
	var rows []companyskills.SkillSummary
	policy := pluginSharePolicy{versions: map[string]string{}}
	if IsLocalMode() {
		c, ok, _ := companySkillsRemoteServerFor(owner, root)
		if !ok {
			return policy
		}
		result, _, failure := remoteCompanySkillsListFresh(ctx, owner, c, "")
		if failure != nil || result.CurrentUserID == "" || result.CurrentUserID != c.User.ID {
			return policy
		}
		rows = result.Skills
		policy.binding = pluginCatalogBinding(c)
		policy.complete = result.PluginCatalogComplete
		policy.allow = result.AllowWithdrawnPluginCopy
	} else {
		var err error
		rows, err = visiblePluginCatalog(ctx, owner, root)
		if err != nil {
			return policy
		}
		policy.complete = true
	}
	for _, item := range rows {
		if item.IsPlugin() {
			policy.versions[catalogBundlePrefix+item.Slug] = item.Version
		}
	}
	return policy
}

func (p pluginSharePolicy) status(binding, source, version string) (string, bool) {
	if binding != "" && binding != p.binding {
		return "unverified", false
	}
	if v, ok := p.versions[source]; ok {
		if v == "" {
			return "unverified", false
		}
		if v != version {
			return "update", false
		}
		return "active", false
	}
	if !p.complete {
		return "unverified", false
	}
	return "withdrawn", p.allow && binding != "" && binding == p.binding
}

// The workspace client decodes into map[string]any. Annotate only installed
// catalog entries, not discovery results, using one lookup across both scopes.
func markPluginShares(ctx context.Context, root string, result map[string]any) {
	var policy *pluginSharePolicy
	for _, key := range []string{"installed", "personal"} {
		records, _ := result[key].([]any)
		for _, item := range records {
			record, _ := item.(map[string]any)
			release, _ := record["current"].(map[string]any)
			source, _ := release["source"].(string)
			if !strings.HasPrefix(source, catalogBundlePrefix) || record["archived"] == true {
				continue
			}
			if policy == nil {
				p := currentSharePolicy(ctx, root)
				policy = &p
			}
			binding, _ := record["catalog_binding"].(string)
			delete(record, "catalog_binding")
			version, _ := release["version"].(string)
			state, keep := policy.status(binding, source, version)
			record["share_state"] = state
			prev, _ := record["previous"].(map[string]any)
			if prior, _ := prev["version"].(string); prior != "" && prev["source"] == source {
				priorState, _ := policy.status(binding, source, prior)
				record["can_rollback"] = priorState == "active"
			}
			if id, _ := release["id"].(string); id != "" {
				logOnChange("plugin_share|"+root+"|"+key+"|"+id, "[PLUGINS] event=share_status project=%q scope=%s package=%s state=%s keep=%t", root, key, id, state, keep)
			}
			if state != "active" {
				record["policy_blocked"] = true
				delete(record, "activation")
			}
			if keep {
				record["can_keep"] = true
			}
		}
	}
}

func keepWithdrawnPlugin(ctx context.Context, root string, input pluginbundle.Request) (map[string]any, error) {
	owner, reason := catalogCaller(ctx, root)
	if reason != "" {
		return nil, catalogCallerError("keep", reason)
	}
	if !IsLocalMode() || ctx.Value(pluginToolCallKey{}) != nil || !strings.HasPrefix(input.Source, catalogBundlePrefix) || (input.Scope != "project" && input.Scope != "personal") {
		return nil, catalogCallerError("keep", "local_confirmation_required")
	}
	policy := currentSharePolicy(ctx, root)
	if _, allowed := policy.status(policy.binding, input.Source, ""); !allowed {
		log.Printf("[PLUGINS] event=keep_refused actor=%s reason=unavailable_or_policy_changed", owner)
		return nil, fmt.Errorf("policy changed or unavailable. No copy saved. Refresh to check again")
	}
	// The workspace compares the original binding, source and reviewed digest
	// under the index lock; a caller cannot substitute a different copy.
	input.CatalogBinding = policy.binding
	return projectPluginRequest(withCatalogReader(ctx, owner, root), root, input)
}

func (api *StreamingAPI) revokeInactiveShares(actor, root string, result map[string]any) {
	for _, key := range []string{"installed", "personal"} {
		records, _ := result[key].([]any)
		for _, item := range records {
			record, _ := item.(map[string]any)
			state, _ := record["share_state"].(string)
			if state == "" || state == "active" {
				continue
			}
			release, _ := record["current"].(map[string]any)
			id, _ := release["id"].(string)
			if id != "" {
				api.pluginReadService().revokeScope(actor, id, root, key)
			}
		}
	}
}
