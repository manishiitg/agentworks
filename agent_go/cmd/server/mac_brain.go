package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/knowledgebase"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

func macBrainOwnerTurn(req QueryRequest) bool {
	return req.AgentProfileID == crewProfileID && !req.PinRunMode && req.SharedAgentSender == "" && !req.AgentMessageFromOtherPerson && req.CrewGuestCaller == "" && req.BotPlatform == ""
}

func macBrainTool(name string) bool {
	return name == knowledgebase.ToolBrowse || name == knowledgebase.ToolRead || name == knowledgebase.ToolUpdate
}

// The project's Team wins. A missing sign-in must never redirect a Team's
// search or save to a different company. SSH machines are not Brain servers.
func macBrainConnection(ctx context.Context, owner, project, workspace string) (desktopConnection, error) {
	b, err := crewroot.ReadSync(project)
	if err != nil {
		return desktopConnection{}, err
	}
	if b != nil {
		if b.Side == "local" && b.ConnectionID != "" {
			servers, err := teamServerConnections(owner)
			if err != nil {
				return desktopConnection{}, err
			}
			for _, c := range servers {
				if c.ID == b.ConnectionID && sameCLIServer(c.Server, b.PeerServer) {
					return c, nil
				}
			}
		}
		return desktopConnection{}, fmt.Errorf("Reconnect this project's company server in Settings")
	}
	team, c, err := machineProjectTeam(ctx, owner, project, workspace)
	if err != nil {
		return desktopConnection{}, err
	}
	if team != "" {
		if c.Kind == desktopConnectionKindSSH {
			return desktopConnection{}, fmt.Errorf("Connect the company's server, not an SSH machine")
		}
		return c, nil
	}
	servers, err := teamServerConnections(owner)
	if err != nil {
		return desktopConnection{}, err
	}
	if len(servers) != 1 {
		return desktopConnection{}, fmt.Errorf("Connect this project to one company server to use Brain")
	}
	return servers[0], nil
}

// Desktop exchange issues a personal JWT. Reuse the signed-in server's
// external content tools and their live folder checks, not CLI OAuth defaults.
func registerMacBrainTools(reg definitionToolRegistrar, gate *productToolGate, owner, project, workspace string) error {
	if servers, err := teamServerConnections(owner); err != nil || len(servers) == 0 {
		logOnChange("mac_brain|"+project, "[BRAIN_PROXY] event=entry project=%s shown=false reason=no_server", project)
		return nil
	}
	logOnChange("mac_brain|"+project, "[BRAIN_PROXY] event=entry project=%s shown=true reason=connected", project)
	for _, def := range knowledgebase.ConnectionToolDefinitions(true) {
		name := def.Name
		if !macBrainTool(name) {
			continue
		}
		run := func(ctx context.Context, args map[string]any) (string, error) {
			claims := GetUserFromContext(ctx)
			if claims == nil || claims.UserID != owner || claims.AccessToken != nil || claims.ExecutionPrincipal != nil {
				log.Printf("[BRAIN_PROXY] event=refused project=%s tool=%s reason=not_owner", project, name)
				return "", fmt.Errorf("Use Brain from your own project chat")
			}
			if err := knowledgebase.ValidateToolArguments(name, args); err != nil {
				return "", err
			}
			c, err := macBrainConnection(ctx, owner, project, workspace)
			if err != nil {
				log.Printf("[BRAIN_PROXY] event=refused project=%s tool=%s reason=no_company_connection", project, name)
				return "", err
			}
			// The public endpoint merges these three tools under brain. Validate
			// the specific member above so no access/admin action can pass.
			var out struct {
				Result json.RawMessage `json:"result"`
			}
			input := map[string]any{"name": "brain", "arguments": args}
			ctx = context.WithValue(ctx, crewTeamTimeoutKey{}, 55*time.Second)
			err = crewTeamRemoteJSON(ctx, owner, c, http.MethodPost, "/api/external/v1/call", input, &out)
			if err != nil {
				log.Printf("[BRAIN_PROXY] event=refused project=%s connection=%s tool=%s reason=server_call_failed", project, c.ID, name)
				return "", err
			}
			log.Printf("[BRAIN_PROXY] event=called project=%s connection=%s tool=%s", project, c.ID, name)
			return string(out.Result), nil
		}
		gate.Declare(name)
		if err := reg.RegisterCustomTool(name, def.Description, def.InputSchema, run, "code_chat_tools"); err != nil {
			return err
		}
	}
	return nil
}
