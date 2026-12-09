package server

import (
	"context"
	"fmt"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/gmailinbound"
)

// agentEmailCrew verifies project access and resolves the owning project identity for personal Gmail Watchers.
// Project-owned email inboxes have been retired; only personal Gmail Watchers use gmailinbound (#6663).
func (api *StreamingAPI) agentEmailCrew(ctx context.Context, workspace string) (gmailinbound.Inbox, error) {
	claims := GetUserFromContext(ctx)
	if claims == nil || userAccessForClaims(claims).Disabled {
		return gmailinbound.Inbox{}, fmt.Errorf("Sign in to use personal Gmail Watchers")
	}
	if IsLocalMode() || api.gmailInbound == nil {
		return gmailinbound.Inbox{}, fmt.Errorf("Personal Gmail Watchers require a server deployment")
	}
	if ref, ok := resolveCrewPath(ctx, claims.UserID, workspace); ok {
		if ref.Rest != "" || crewAccessFor(claims, ref) == crewAccessNone {
			return gmailinbound.Inbox{}, fmt.Errorf("Project unavailable for personal Gmail Watcher")
		}
		product, _, ok := projectProductForPath(ref.Root)
		if !ok || !userAllowedProduct(claims, product.ProfileID) {
			return gmailinbound.Inbox{}, fmt.Errorf("Project unavailable for personal Gmail Watcher")
		}
		m, err := readCrewProjectManifests(ctx, product.ProfileID, ref.Root)
		if err != nil || m.ID == "" {
			return gmailinbound.Inbox{}, fmt.Errorf("Project unavailable for personal Gmail Watcher")
		}
		return gmailinbound.Inbox{ProfileID: product.ProfileID, ProjectID: m.ID, WorkspacePath: ref.Root, OwnerID: ref.OwnerID}, nil
	}
	return gmailinbound.Inbox{}, fmt.Errorf("Personal Gmail Watchers are available for projects")
}
