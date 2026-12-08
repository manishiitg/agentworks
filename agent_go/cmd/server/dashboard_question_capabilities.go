package server

import (
	"context"
	"net/http"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

// What a person may do on a published dashboard page: view it and press its
// function buttons. Dashboards have no chat (#6414); people ask in the project chat.
type dashboardQuestionCapability struct {
	CanUseFunctions bool   `json:"can_use_functions"`
	CanView         bool   `json:"can_view"`
	Reason          string `json:"reason,omitempty"`
}

type dashboardQuestionPolicy struct {
	Authenticated, Active, Product, View, Published bool
}

func dashboardQuestionCapabilities(p dashboardQuestionPolicy) dashboardQuestionCapability {
	capability := dashboardQuestionCapability{}
	switch {
	case !p.Authenticated:
		capability.Reason = "authentication_required"
	case !p.Active:
		capability.Reason = "account_disabled"
	case !p.Product:
		capability.Reason = "product_unavailable"
	case !p.View:
		capability.Reason = "dashboard_unavailable"
	case !p.Published:
		capability.Reason = "not_published"
	default:
		capability.CanView = true
	}
	return capability
}

type resolvedDashboardQuestion struct {
	Resource   dashboardQuestionResource
	Target     dashboardTarget
	Document   dashboards.Dashboard
	Snapshot   *dashboards.Snapshot
	Capability dashboardQuestionCapability
}

// Resolve the server-owned id, then reauthorize its *current* target. No client
// workspace, role, session or captured revision can supply that authority.
func (api *StreamingAPI) resolveDashboardQuestion(ctx context.Context, claims *UserClaims, id, revision string) (resolvedDashboardQuestion, error) {
	var out resolvedDashboardQuestion
	if claims == nil || claims.UserID == "" || claims.Provider == "bot_route" || !dashboardReadPurposeAllowed(claims) {
		return out, dashboardFailure(404, "dashboard unavailable")
	}
	dashboardQuestionRegistryMu.Lock()
	var registry dashboardQuestionRegistry
	err := readDashboardQuestionJSON(ctx, dashboardQuestionRegistryPath, &registry)
	dashboardQuestionRegistryMu.Unlock()
	if err != nil {
		return out, err
	}
	for _, resource := range registry.Resources {
		if resource.ID == id {
			out.Resource = resource
			break
		}
	}
	if out.Resource.ID == "" {
		return out, dashboardFailure(404, "dashboard unavailable")
	}
	return api.resolveDashboardQuestionResource(ctx, claims, out.Resource, revision)
}

// A conversation already resolved its registry identity. Reuse that immutable
// identity while checking each distinct captured publication's live access.
func (api *StreamingAPI) resolveDashboardQuestionResource(ctx context.Context, claims *UserClaims, resource dashboardQuestionResource, revision string) (resolvedDashboardQuestion, error) {
	out := resolvedDashboardQuestion{Resource: resource}
	if resource.Removed {
		return out, dashboardFailure(http.StatusGone, dashboardRemovedMessage)
	}
	if claims == nil || claims.UserID == "" || claims.Provider == "bot_route" || !dashboardReadPurposeAllowed(claims) {
		return out, dashboardFailure(404, "dashboard unavailable")
	}
	target, err := api.dashboardPageTarget(ctx, claims, out.Resource.Root)
	if err != nil || target.Kind != out.Resource.Kind || target.ID != out.Resource.ProjectID {
		return out, dashboardFailure(404, "dashboard unavailable")
	}
	out.Target = target
	product := map[string]string{"crew": "work", "workflow": "agentworks", "relay": "relays"}[target.Kind]
	if product == "" || !userAllowedProduct(claims, product) {
		return out, dashboardFailure(404, "dashboard unavailable")
	}
	// Owners also get published evidence only. Draft authority from ordinary
	// dashboard editing is intentionally absent from the question resolver.
	result, err := dashboardWorkspaceRequest(ctx, dashboards.Request{Root: target.Root, Action: "get", ID: out.Resource.Dashboard, Revision: revision, IncludeDraft: false, Guard: dashboardFileGuard(claims)})
	if err != nil {
		return out, err
	}
	if result.Dashboard == nil || result.Dashboard.Published == "" || result.Snapshot == nil {
		return out, dashboardFailure(404, "dashboard is not published")
	}
	if guard := dashboardFileGuard(claims); guard != nil && !guard.Allows(result.ResolvedPath, false) {
		return out, dashboardFailure(404, "dashboard unavailable")
	}
	out.Document = *result.Dashboard
	out.Snapshot = result.Snapshot
	if target.Kind == "crew" {
		if _, ok := resolveCrewPath(ctx, claims.UserID, target.Root); !ok {
			return out, dashboardFailure(404, "dashboard unavailable")
		}
	}
	out.Capability = dashboardQuestionCapabilities(dashboardQuestionPolicy{Authenticated: true, Active: !userAccessForClaims(claims).Disabled, Product: true, View: true, Published: true})
	switch {
	case target.PageOnly:
		// Someone with the dashboard but not the project gets the page only, no function buttons (#4545). To let
		// people ask or use a project without joining it, its maker shares a bot.
		out.Capability.Reason = "page_only"
	case out.Snapshot.Artifact:
		// An Artifact is a finished page to read and share (PLAT-750): no function buttons.
		out.Capability.Reason = "artifact"
	case IsLocalMode():
		out.Capability.Reason = "server_only"
	default:
		out.Capability.CanUseFunctions = out.Capability.CanView
	}
	return out, nil
}
