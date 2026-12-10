package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"

	"github.com/gorilla/mux"
)

// crewTerminalRuleKeys are the agent_rule fields the app's Sharing card and team_sync agent_rule accept.
var crewTerminalRuleKeys = []string{"in_team", "share", "chat_level", "keep_chat_private", "audience", "chosen_people", "when_others_ask", "purpose"}

// terminalTeamOwnRule lets a joined native chat set its own sharing (agent_rule) or In team / Only me
// (agent_visibility). The Team row is the one bound to this exact session, never a caller-chosen agent: an agent_key
// naming anything else is refused. The change then goes through the same handler as the app, so the same checks apply.
func (api *StreamingAPI) terminalTeamOwnRule(w http.ResponseWriter, r *http.Request, claims *UserClaims, named namedMessageAgent, action string, args map[string]any) {
	session := ""
	if named.Attachment != nil {
		session = named.Attachment.SessionID
	}
	refuse := func(status int, project, reason, line string) {
		log.Printf("[TEAM_TERMINAL_AGENT] event=%s project=%s named=%s session=%s outcome=refused reason=%s", action, project, named.ID, session, reason)
		externalError(w, status, "team_terminal_refused", line)
	}
	team, row, joined, err := terminalCrewForNamed(named.ID)
	if err != nil || !joined || row.OwnerID != claims.UserID || row.Terminal == nil {
		refuse(403, "", "membership_unavailable", "Join a project's Team from this session first.")
		return
	}
	if _, err = currentCrewTeamTerminal(r.Context(), team, row); err != nil {
		refuse(403, team.ProjectID, "binding_changed", "Join this project from this session first.")
		return
	}
	if _, err = terminalCrewAdmission(team.ProjectID, claims.UserID); err != nil {
		refuse(403, team.ProjectID, "membership_unavailable", "Choose a project you own or whose active Team you have joined.")
		return
	}
	if key := strings.TrimSpace(externalArg(args, "agent_key")); key != "" && key != row.ID && key != row.ChatKey && !strings.EqualFold(key, strings.TrimSpace(row.Name)) && !strings.EqualFold(key, named.Name) && !strings.EqualFold(key, strings.TrimSpace(named.Label)) {
		refuse(403, team.ProjectID, "agent_not_this_session", "This chat changes only its own sharing. Change your other agents in AgentWorks.")
		return
	}
	in := map[string]any{"agent_key": row.ID}
	op := "agent-rule"
	if action == "agent_visibility" {
		op = "agent-visibility"
		in["in_team"] = args["in_team"]
	} else {
		for _, key := range crewTerminalRuleKeys {
			if value, ok := args[key]; ok {
				in[key] = value
			}
		}
	}
	body, _ := json.Marshal(in)
	// The attachment's own connection carries only messaging scopes; the exact session and its Team row are proved
	// above, so the person's change runs as the person. On the owner's Mac Crew the row's proven Mac pair marks the
	// call as made from that Mac, like the app's own (crew_owner_on_mac.go).
	person := *claims
	person.AccessToken = nil
	req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+url.PathEscape(team.ProjectID)+"/"+op, bytes.NewReader(body))
	req = req.WithContext(context.WithValue(r.Context(), UserContextKey, &person))
	if row.Terminal.MacPair != "" {
		req.Header.Set(crewMacPairHeader, row.Terminal.MacPair)
	}
	out := httptest.NewRecorder()
	api.handleCrewTeamMemberAction(out, mux.SetURLVars(req, map[string]string{"project": team.ProjectID, "op": op}))
	if out.Code != http.StatusOK {
		var failure struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(out.Body.Bytes(), &failure)
		refuse(out.Code, team.ProjectID, firstNonEmptyTrimmed(failure.Error.Code, "rule_refused"), firstNonEmptyTrimmed(failure.Error.Message, "It was not saved. Try again."))
		return
	}
	log.Printf("[TEAM_TERMINAL_AGENT] event=%s project=%s agent=%s named=%s session=%s outcome=saved fields=%s", action, team.ProjectID, row.ID, named.ID, session, strings.Join(crewTerminalRuleFields(in), ","))
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out.Body.Bytes())
}

// crewTerminalRuleFields names which settings a change carried (never their text) for the log line.
func crewTerminalRuleFields(in map[string]any) []string {
	fields := []string{}
	for key := range in {
		if key != "agent_key" {
			fields = append(fields, key)
		}
	}
	sort.Strings(fields)
	return fields
}
