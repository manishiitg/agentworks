package server

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/manishiitg/mcpagent/executor"
	"github.com/manishiitg/mcpagent/mcpclient"
)

// MCP connections at run time in a Code (docs/design/personal_mcp_attach.md):
// a Code is a place like a Crew, so its connections are place connections
// (attachedMCPServersForRoot) that reach the agent as runtime overrides
// carrying their whole config under an internal name u<id>__<name>. Every
// bridge call from a Code session is decided by resolveCodeMCPServer, which
// never falls back to the platform catalog by name.

// resolveMCPServer is the bridge's resolver: Code sessions first (decided
// only here, fail closed), then the existing report-run and workshop scopes.
func (api *StreamingAPI) resolveMCPServer(ctx context.Context, sessionID, server, tool string) (out *executor.ResolvedMCPServer, outErr error) {
	defer func() {
		if outErr == nil && out != nil && sessionID != "" {
			if bindErr := api.bindResolvedVaultSession(out, sessionID); bindErr != nil {
				out, outErr = nil, bindErr
			}
		}
	}()
	if authority, builder := ctx.Value(vaultBuilderKey{}).(vaultBuilderAuthority); builder && authority.Session != sessionID {
		return nil, fmt.Errorf("Vault builder scope does not match the requested MCP session")
	}
	// A session of a workflow, Relay, Crew or Code uses that place's connections and Vault; a connection added
	// to another place, or kept in a person's own store, is never reachable from it.
	if api.projectRootForSession(sessionID) != "" {
		ctx = context.WithValue(ctx, placeScopedKey{}, true)
	}
	if resolved, isCode, err := api.resolveCodeMCPServer(ctx, sessionID, server, tool); isCode {
		if err == nil && resolved != nil {
			if guardErr := api.guardPersonalSlackCall(ctx, sessionID, resolved.Name, tool); guardErr != nil {
				return nil, guardErr
			}
		}
		return resolved, err
	}
	resolved, err := api.resolveWorkshopMCPServer(ctx, sessionID, server, tool)
	if resolved != nil || err != nil {
		return resolved, err
	}
	person := ""
	if api.eventStore != nil {
		person = api.mcpSessionPerson(sessionID)
	}
	if sessionID == "" {
		person = mcpCaller(ctx)
	}
	// The acting person's Vault in a Crew; a Goal's creator's, whose lent personal Slack the Vault proxy keeps to its send
	// side for anyone else (lentVaultSlackRefusal).
	lender := person
	root := api.projectRootForSession(sessionID)
	if root != "" && person != "" {
		lender = api.turnSecretsOwner(sessionID, person, root)
	}
	if root != "" {
		manifest, found, e := ReadWorkflowManifest(ctx, root)
		if e != nil || !found || manifest == nil {
			return nil, fmt.Errorf("project MCP selection unavailable")
		}
		if project := serverCrewForPath(root); project != "" {
			if !isWorkflowWorkspaceRoot(root) {
				if resolved, handled, err := api.resolveCrewOwnAppMCP(ctx, sessionID, project, person, server); handled {
					return resolved, err
				}
			}
			ctx = withCrewVaultScope(ctx, crewVaultID(project))
			selected := api.crewVaultServers(ctx, project, manifest.Capabilities.SelectedServers)
			reader := crewVaultReader(ctx, lender)
			// Never let a personal app cached in vaultInventoryKey (or returned by a live gateway read)
			// resolve under the Crew vault scope; Crew vault calls must resolve strictly to Crew vault connectors.
			if inv, ok := ctx.Value(vaultInventoryKey{}).(vaultInventory); ok && inv.person == reader {
				ctx = context.WithValue(ctx, vaultInventoryKey{}, vaultInventory{person: inv.person, servers: crewVaultAppRowsOnly(inv.servers, selected), err: inv.err})
			}
			resolved, err := api.resolveScopedGovernedMCP(ctx, nil, selected, manifest.Capabilities.SelectedTools, reader, server, tool)
			if err != nil && reader == lender {
				if _, mainOwner, ok := crewVaultCoOwnerFallbackReader(ctx, lender); ok {
					log.Printf("[CREW_VAULT] session=%s project=%s vault=%s user=%s delegate=%s server=%s event=co_owner_bridge_fallback_main_owner", sessionID, project, crewVaultID(project), lender, mainOwner, server)
					return api.resolveScopedGovernedMCP(ctx, nil, selected, manifest.Capabilities.SelectedTools, mainOwner, server, tool)
				}
			}
			return resolved, err
		}
		return api.resolveScopedGovernedMCP(ctx, nil, manifest.Capabilities.RuntimeServers(), manifest.Capabilities.SelectedTools, lender, server, tool)
	}
	return api.resolveGovernedMCP(ctx, lender, server)
}

// resolveCodeMCPServer decides every MCP call from a Code session. isCode is
// false only for a session that is neither pinned nor marked as Code.
func (api *StreamingAPI) resolveCodeMCPServer(ctx context.Context, sessionID, server, tool string) (*executor.ResolvedMCPServer, bool, error) {
	pin, pinned, err := codeSessionPinFor(sessionID)
	if err != nil {
		return nil, true, fmt.Errorf("MCP scope unavailable for this project chat")
	}
	if !pinned {
		return nil, false, nil
	}
	// A pinned session whose root is a server Crew (e.g. legacy code:project:<id> pins) must use
	// the server Crew vault + OwnApp path in resolveMCPServer instead of the legacy Code resolver,
	// which would omit OwnApp tagging and leave CrewVault set on personal connectors.
	if serverCrewForPath(pin.CodeRoot) != "" {
		return nil, false, nil
	}
	server = strings.TrimSpace(server)
	manifest, found, err := ReadWorkflowManifest(ctx, pin.CodeRoot)
	if err != nil || !found {
		return nil, true, fmt.Errorf("MCP scope unavailable for this project chat")
	}
	// A global server the Code selected.
	catalog, err := mcpclient.LoadMergedConfig(api.mcpConfigPath, api.logger)
	if err != nil {
		return nil, true, fmt.Errorf("load current MCP configuration: %w", err)
	}
	resolved, err := api.resolveScopedGovernedMCP(ctx, catalog, runtimeMCPServers(manifest.Capabilities.RuntimeServers()), manifest.Capabilities.SelectedTools, pin.Person, server, tool)
	return resolved, true, err
}

// placeScopedKey marks a context as belonging to a session of a workflow, Relay, Crew or Code: every MCP resolver
// below it then sees only that place's connections and Vault, never a person's connections from elsewhere.
type placeScopedKey struct{}

// Set only after the external transport resolves and authorizes a Crew ID.
type externalCrewMCPPlaceKey struct{}
