package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Selections express requirements at the source. On a machine they're
// evidence of availability only when the selected connection is healthy.
func selectedVaultNames(inv projectVaultInventory, destination bool) (*destinationResources, int) {
	out := &destinationResources{VaultKnown: !inv.Incomplete}
	unknown := 0
	if inv.Incomplete {
		return out, 0
	}
	for _, g := range inv.Vaults {
		for _, item := range g.Items {
			if !item.Selected || item.OverriddenByProject {
				continue
			}
			switch item.Kind {
			case "shared_secret":
				if item.Name != "" && (!destination || item.Status == "stored") {
					out.Keys = append(out.Keys, item.Name)
				}
			case "mcp", "google", "slack":
				p := strings.ToLower(strings.TrimSpace(item.Provider))
				if p == "" && item.Kind != "mcp" {
					p = item.Kind
				}
				if p == "" {
					unknown++
					continue
				}
				if !destination || item.Status == "connected" {
					out.Providers = append(out.Providers, p)
				}
			}
		}
	}
	return out, unknown
}

func (api *StreamingAPI) localDestinationResources(ctx context.Context, user, root string) *destinationResources {
	inv, err := api.projectVaultInventory(ctx, user, root)
	if err != nil {
		inv.Incomplete = true
	}
	out, _ := selectedVaultNames(inv, true)
	out.readInstalledSkills(root)
	return out
}

func remoteDestinationResources(ctx context.Context, user string, conn desktopConnection, project string) *destinationResources {
	if !validDirectRemoteProjectID(project) {
		return nil
	}
	var out destinationResources
	if err := crewTeamRemoteJSON(ctx, user, conn, http.MethodGet, "/api/agent-destinations/"+url.PathEscape(project), nil, &out); err != nil {
		logOnChange("dest_remote|"+user+"|"+conn.ID+"|"+project, "[AGENT_DESTINATION] event=probe user=%s connection=%s project=%s reason=destination_unavailable", user, conn.ID, project)
		return nil
	}
	return &out
}

type returnDestinationReport struct {
	ProviderState string          `json:"provider_at_destination"`
	AccountReason string          `json:"account_reason"`
	Dependencies  destinationGaps `json:"project_dependency_check"`
}

// The return path keeps the Mac chat's account. Provider availability on
// this Mac never proves that the online chat used the same subscription.
func (api *StreamingAPI) returnDestinationCheck(ctx context.Context, user string, conn desktopConnection, project, root string, needs agentRequirements, selected []string) *returnDestinationReport {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	target := api.localDestinationResources(ctx, user, root)
	source := remoteDestinationResources(ctx, user, conn, project)
	out := &returnDestinationReport{ProviderState: "unknown", AccountReason: "keep_mac_selection", Dependencies: compareDestinationNames(source, selected, target)}
	if needs.Provider != "" {
		out.ProviderState = destinationProviderState(api.buildLocalAIPlace(ctx, user, false), needs.Provider)
	}
	logOnChange("dest_return|"+user+"|"+project+"|"+conn.ID, "[AGENT_DESTINATION] event=return user=%s project=%s connection=%s provider_state=%s vault_known=%t skills_known=%t reason=keep_mac_selection", user, project, conn.ID, out.ProviderState, out.Dependencies.VaultCompared, out.Dependencies.SkillsCompared)
	return out
}

// Device links are agent reach only. They cannot select a credentialed
// machine connection, even if a project ID happens to be identical.
func (api *StreamingAPI) prepareLinkedDestination(ctx context.Context, user, root, project, chat, target, slug string) (map[string]any, error) {
	side, scope, dest, ok := parseLinkedMachineTarget(target)
	if !ok {
		return nil, fmt.Errorf("choose the linked project's machine workspace path")
	}
	linked, _ := readSavedLinkedMachineProjects(ctx, root)
	for _, link := range linked {
		if link.Side != side || link.scopeID() != scope || link.ProjectID != dest {
			continue
		}
		if allowed, reason := savedLinkedMachineProjectAccessible(ctx, root, link); !allowed {
			logOnChange("dest_link|"+user+"|"+target, "[AGENT_DESTINATION] event=link_refused user=%s project=%s reason=%s", user, project, reason)
			break
		}
		if side == linkedMachineSideSSH {
			conn, err := desktopConnectionFor(user, scope)
			if err != nil || conn.Kind != desktopConnectionKindSSH {
				return nil, fmt.Errorf("reconnect this SSH machine first")
			}
			return api.prepareOnlineAgent(ctx, user, project, chat, conn, dest, slug)
		}
		if slug != "" {
			return nil, fmt.Errorf("install Company skills from the destination computer's project")
		}
		_, _, _, verified := verifyCompanyServerDeviceProject(ctx, user, scope, dest, link.CompanyServer)
		logOnChange("dest_device|"+user+"|"+target, "[AGENT_DESTINATION] event=device_check user=%s project=%s device=%s target=%s listed=%t reason=agents_only", user, project, scope, dest, verified)
		return map[string]any{"access": "agents_only", "project_listed": verified, "runtime_verified": false, "next": "Open the project on that computer to check its accounts, apps and skills. A link alone does not move the chat or grant access."}, nil
	}
	return nil, fmt.Errorf("choose a project linked to this project on one of your computers")
}

func (api *StreamingAPI) checkCurrentMachine(ctx context.Context, user, project, chat string) (map[string]any, error) {
	record, roots, err := destinationSource(ctx, user, project, chat)
	if err != nil {
		return nil, err
	}
	needs := requirementsFromChat(record)
	inv, err := api.projectVaultInventory(ctx, user, roots.Virtual)
	if err != nil {
		inv.Incomplete = true
	}
	target, _ := selectedVaultNames(inv, true)
	target.readInstalledSkills(roots.Virtual)
	gaps := compareDestinationResources(inv, needs.selected, target)
	state := "unknown"
	if needs.Provider != "" {
		state = destinationProviderState(api.buildLocalAIPlace(ctx, user, false), needs.Provider)
	}
	logOnChange("dest_here|"+user+"|"+project+"|"+chat, "[AGENT_DESTINATION] event=here user=%s project=%s chat=%s provider_state=%s vault_known=%t skills_known=%t reason=current_selection", user, project, chat, state, gaps.VaultCompared, gaps.SkillsCompared)
	return map[string]any{"source": needs, "provider_at_destination": state, "project_dependency_check": gaps, "account_reason": "current_selection_not_tested"}, nil
}
