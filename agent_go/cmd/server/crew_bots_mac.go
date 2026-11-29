package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Bots in a project on a Mac (owner, 28 Nov: "yes it should add it"). Bots live on servers; this Mac reaches every
// server it is signed in to through that saved sign-in, as the person, so the server still decides who may use which
// bot on every call. A project here makes no bots and keeps no list of them: its agents use every bot shared with the
// person with the same bots tool, which this Mac passes on to the server that shares the bot (owner, 29 Nov).

const macBotsSignIn = "Sign in to your company's server in the AgentWorks app first; bots come from there."

// macSignIns are this Mac's saved sign-ins to servers.
func macSignIns(owner string) ([]desktopConnection, error) {
	saved, err := desktopConnectionsOf(owner)
	if err != nil || len(saved) == 0 {
		return nil, fmt.Errorf(macBotsSignIn)
	}
	return saved, nil
}

// macServerJSON is one request to a server as the person, through the saved sign-in.
func macServerJSON(ctx context.Context, owner string, c desktopConnection, method, route string, input, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// A refusal comes back as the server's own plain message.
	return crewTeamRemoteJSON(ctx, owner, c, method, route, input, out)
}

// macServerBots are the bots a server shares with the person.
func macServerBots(ctx context.Context, owner string, c desktopConnection) ([]crewBotView, error) {
	var out struct {
		Bots []crewBotView `json:"bots"`
	}
	if err := macServerJSON(ctx, owner, c, http.MethodGet, "/api/bots", nil, &out); err != nil {
		return nil, err
	}
	return out.Bots, nil
}

// macBot is a bot as a Mac lists it: with the server it is on.
type macBot struct {
	crewBotView
	Server     string `json:"server"`
	ServerName string `json:"server_name"`
}

// macAllBots are the bots shared with the person on every server this Mac is signed in to. A server that cannot be
// reached is left out; the error is returned only when none answered.
func macAllBots(ctx context.Context, owner string) ([]macBot, error) {
	conns, err := macSignIns(owner)
	if err != nil {
		return nil, err
	}
	out, answered, lastErr := []macBot{}, 0, error(nil)
	for _, c := range conns {
		bots, err := macServerBots(ctx, owner, c)
		if err != nil {
			lastErr = err
			continue
		}
		answered++
		for _, bot := range bots {
			out = append(out, macBot{crewBotView: bot, Server: c.ID, ServerName: c.Name})
		}
	}
	if answered == 0 {
		return nil, lastErr
	}
	return out, nil
}

// macBotServer is the sign-in of the server that shares the bot with the person.
func macBotServer(ctx context.Context, owner string, bot string) (desktopConnection, error) {
	conns, err := macSignIns(owner)
	if err != nil {
		return desktopConnection{}, err
	}
	for _, c := range conns {
		bots, err := macServerBots(ctx, owner, c)
		if err == nil && slices.ContainsFunc(bots, func(view crewBotView) bool { return view.ID == bot }) {
			return c, nil
		}
	}
	return desktopConnection{}, fmt.Errorf("This bot is not shared with you on any server this Mac is signed in to. See bots action=list.")
}

// handleMacProjectBots serves the bots routes on a Mac. A project here makes no bots, so its right menu lists none.
// GET  /api/bots/project?project_id=           the bots made from a project here: none
func (api *StreamingAPI) handleMacProjectBots(w http.ResponseWriter, r *http.Request) {
	claims := GetUserFromContext(r.Context())
	if claims == nil || claims.UserID == "" {
		externalError(w, 401, "authentication_required", "Sign in to use bots.")
		return
	}
	if r.Method == http.MethodGet && strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/bots/project") {
		externalJSON(w, map[string]any{"bots": []crewMadeBot{}})
		return
	}
	externalError(w, 404, "server_only", "Bots are made and used on the server; this Mac's agents use them through your sign-in.")
}

// registerMacProjectBotsTool gives a Mac project's chat the bots tool: list, ask, read and call go to the servers this
// Mac is signed in to, as the person; making a bot (get, set) happens in a project on a server.
func (api *StreamingAPI) registerMacProjectBotsTool(reg definitionToolRegistrar, gate *productToolGate, claims *UserClaims) error {
	var description string
	var props map[string]any
	externalBotsDefinition(func(_ string, d string, _ bool, _ bool, p map[string]any, _ ...string) {
		description, props = d, p
	})
	owner := claims.UserID
	gate.Declare(externalBotsTool)
	return reg.RegisterCustomToolWithTimeout(externalBotsTool, description+" This project is on your Mac: bots come from the servers this Mac is signed in to."+crewBotsUseLine, map[string]any{"type": "object", "properties": props, "required": []string{"action"}}, func(ctx context.Context, args map[string]any) (string, error) {
		str := func(key string) string { return strings.TrimSpace(externalArg(args, key)) }
		reply := func(value any) (string, error) {
			data, err := json.Marshal(value)
			return string(data), err
		}
		switch str("action") {
		case "list":
			shared, err := macAllBots(ctx, owner)
			if err != nil {
				return "", err
			}
			return reply(map[string]any{"bots": shared})
		case "ask", "call":
			c, err := macBotServer(ctx, owner, str("bot"))
			if err != nil {
				return "", err
			}
			var out map[string]any
			if str("action") == "ask" {
				err = macServerJSON(ctx, owner, c, http.MethodPost, "/api/bots/ask", map[string]string{"bot": str("bot"), "message": str("message"), "inbox_id": str("inbox_id"), "submission_id": str("submission_id")}, &out)
			} else {
				input, _ := args["input"].(map[string]any)
				err = macServerJSON(ctx, owner, c, http.MethodPost, "/api/bots/call", map[string]any{"bot": str("bot"), "function": str("function"), "args": input, "submission_id": str("submission_id")}, &out)
			}
			if err != nil {
				return "", err
			}
			return reply(out)
		case "read":
			// The answer is on the server the ask went to; try each sign-in until one has it.
			conns, err := macSignIns(owner)
			if err != nil {
				return "", err
			}
			for _, c := range conns {
				var out map[string]any
				if err = macServerJSON(ctx, owner, c, http.MethodGet, "/api/bots/read?inbox_id="+url.QueryEscape(str("inbox_id")), nil, &out); err == nil {
					return reply(out)
				}
			}
			return "", err
		case "get", "set":
			return "", fmt.Errorf("Bots are made from agents of projects on a server. This project is on your Mac: its agents use bots, they don't make them.")
		default:
			return "", fmt.Errorf("action must be list, ask, read or call.")
		}
	}, time.Minute, "workspace_advanced")
}
