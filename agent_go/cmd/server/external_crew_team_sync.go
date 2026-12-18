package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/gorilla/mux"
)

// crew_team_sync: the Team shared folder's clashes over MCP (workspace action=team_clashes / team_resolve), the same
// server handler as the team_sync chat tool and the Sync panel. Any joined member or the owner may use it (members are
// co-owners of the shared folder); the Team's own membership check and the connection's Crew scopes decide.
const externalCrewTeamSyncTool = "crew_team_sync"

func externalCrewTeamSyncDefinition(add func(string, string, bool, bool, map[string]any, ...string)) {
	add(externalCrewTeamSyncTool, "A project Team: search (crew_id=\"all\" searches across all your Teams in one call; optional person name/id, query, regex, since, until) is the fastest read-only way to answer what a teammate worked on, whether they updated something, or to catch up across all your Teams: in one server call it returns live status/PRs, matching team/digests lines, and matching or post-digest turns across admitted Team agents (never reads Private chats). overview (period day or week) says what the Team is doing and got done: who and which agent is working now, chats, decisions and tokens used, also per person. To catch someone up, use search (crew_id=\"all\" for all your Teams, person for one person). fork_from (agent_key=teammate agent ID) copies a shared Mac agent whose chat is not private from its validated saved source to your own connected Mac, with its owner's guidance (follow it); private chats refuse, source unchanged and no logins/files copied. fork_send (agent_key, person=user_id) sends a copy of your own agent's whole conversation to a teammate in this project, with their acceptance; the request is approval. The copy is a new Only-me agent and yours stays unchanged. No files, memory, skills or logins move. forks lists pending copies; fork_accept, fork_decline and fork_cancel use fork_id. way lists how the Team works (the apps and secrets it shares, and the apps each person signs in to themselves); way_add (item app or secret, id) is \"Add to Team\" for one of your own: an app or secret with no login or an API key is copied to the Team once and you keep yours, an app with a personal sign-in is never copied (each person signs in themselves), a secret's value is never shown; way_remove takes one off; every Team member may. agents lists its agents as the Team tab shows them (what each uses, its person's \"When others ask\" rule, whether teammates can ask it); agent_rule sets access for one of your own agents. Prefer access_changes when available. share=true grants Ask to the entire Team, never one person. Do not fall back to a wider grant. directory lists the people who can be added; people lists the project's one People list as the People card shows it (the owner, co-owners on an online project, Members, Teams in it, and who is still invited); with person (or team_id) and level it changes one person or Team and first returns a box (what happens, what stays): show it and call again with confirm=true. Everyone in the project adds and removes Members; only the owner makes someone a co-owner or a Member again. To give someone only the dashboards, use the dashboard's own Share (Specific people). dashboards (kind) lists what this project publishes, the same list and lines as the Share page's Dashboards tab: dashboards, artifacts and motion, who can open each, and the owner's public link on a server project. settings (on, folders) chooses the complete shared-folder list, with at least one folder, the same as the Team tab. Include existing folders to keep them. Only the project's owner turns the Team on or off or removes a folder; joined members may add folders. Open clashes in a project Team's shared folder (two people changed the same lines of a file) and how to resolve them. clashes lists each with both versions: current (the file now) and other (the other person's, kept in history), as text for text files up to 2 MiB. resolve (path, clash_id) keeps current, puts the other back (keep=other), or saves merged text (content) as a new revision every copy downloads, and closes the clash. invites lists the Teams you are in and your open invites; accept or decline (crew_id) answers your own invite, the same as the website: accepting makes you a member. Asks: work_brief shows my_tasks (asks sent to you that you have not finished) and waiting_on_your_person (requests waiting on you). Needs-you cards: work_answer (need, button, optional helper) answers a card the Team panel shows for you, the same as clicking its button (Ask my agent hands it to one of your agents); your own agents ask by sending to target=person:<name> with buttons. Track work and decisions in the project's own issue tracker (GitHub, Jira or files)."+companyTeamsToolHelp()+crewChecklistToolHelp, true, false, withExternalAgentAccess(withTeamSelectionProps(withCompanyTeamCatchUpProps(crewChecklistProperties(map[string]any{
		"crew_id":    externalString("Project ID from workspace action=list, from team_invites for accept and decline, or \"all\" with action=search to search across all your Teams in one call. Not needed for invites."),
		"action":     map[string]any{"type": "string", "enum": append([]any{"search", "overview", "digest", "online_schedules", "work_brief", "work_answer", "setup_targets", "setup_apply", "setup_skip", "context", "context_save", "context_propose", "context_remove", "catch_up_get", "catch_up_save_prompt", "catch_up_mark_seen", "setup_kit", "setup_plugins", "setup_plugin_dismiss", "setup_hint_dismiss", "setup_list", "setup_get", "setup_share", "setup_edit", "setup_remove", "setup_checklist", "onboarding", "onboarding_save", "onboarding_bundle", "onboarding_bundle_publish", "native_sync_manifest", "fork_from", "fork_send", "forks", "fork_accept", "fork_decline", "fork_cancel", "clashes", "resolve", "agents", "agent_rule", "directory", "people", "settings", "dashboards", "invites", "accept", "decline", "way", "way_add", "way_remove"}, companyTeamsToolActionsAny()...)},
		"first_task": map[string]any{"type": "string", "maxLength": crewOnboardingTaskMax, "description": "onboarding_save: the newcomer's first task, one sentence."},
		"featured":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "onboarding_save: agent IDs to introduce, from onboarding candidates. A recommendation only; it changes no access."},
		"query":      map[string]any{"type": "string", "maxLength": 200, "description": "search: optional keyword or regex (2-200 chars) to match across Team digests and admitted chats; omit to browse recent work."},
		"regex":      map[string]any{"type": "boolean", "description": "search: true to treat query as a case-insensitive regular expression."},
		"since":      externalString("search: time window start (e.g. 24h, 7d, today [start of caller local calendar day, DST-aware], 2026-12-01, or RFC3339). Defaults to 24h when browsing without query, 7d when searching with query."),
		"until":      externalString("search: optional time window end (date, age, today, or RFC3339)."),
		"network":    externalString("search with crew_id=\"all\" on Mac: optional company name when connected to several servers."),
		"digest_op":  map[string]any{"type": "string", "enum": []any{"status", "run", "cancel"}, "description": "Read past Team digests (status), run once, or cancel. For recurring personal updates use Catch up and Repeat."},

		"timezone": externalString("search and online schedules: IANA timezone, for example Asia/Kolkata (default UTC)."),

		"project_id":       externalString("online_schedules: the schedule's online_project_id, from the list."),
		"schedule":         externalString("online_schedules: the schedule's id, from the list (no schedule lists them)."),
		"schedule_op":      map[string]any{"type": "string", "enum": []any{"list", "run", "change"}, "description": "online_schedules: list (default), run once now, or change your own (on, cron, timezone, content)."},
		"cron":             externalString("online_schedules change: when it runs, as a 5-field cron line (with timezone)."),
		"date":             externalString("digest: optional YYYY-MM-DD date to read an earlier team summary."),
		"fork_id":          externalString("Pending copy ID from forks."),
		"period":           map[string]any{"type": "string", "enum": []any{"day", "week"}, "description": "overview and company_team_catch_up: day (today, the default) or week."},
		"kind":             map[string]any{"type": "string", "enum": []any{"all", "dashboard", "artifact", "motion"}, "description": "dashboards: which kind to list (default all)."},
		"item":             map[string]any{"type": "string", "enum": []any{"app", "secret"}, "description": "way_add, way_remove: what to add to or take off the Team."},
		"id":               externalString("way_add: your own app's connection id (from your Vault) or your secret's name; way_remove: the id from way."),
		"replace":          map[string]any{"type": "boolean", "description": "way_add secret: replace the value already on the Team."},
		"on":               map[string]any{"type": "boolean", "description": "settings: turn the Team on or off (the project's main owner only). online_schedules change: pause (false) or turn on (true)."},
		"folders":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "settings: complete chosen-folder list; at least one. Include existing folders to keep them. Members may add, only the owner may remove."},
		"confirm":          map[string]any{"type": "boolean", "description": "people: show the returned box (what happens, what stays), ask, and call again with confirm=true."},
		"person":           externalString("search: optional teammate name, email, or user_id (or linked online project name) to filter by; omit for the whole Team. people: the user_id of one person (find them with directory). Without it, people returns the list."),
		"level":            map[string]any{"type": "string", "enum": []any{"works", "none", "co_owner", "member", "team_add", "team_remove", "files"}, "description": "people: works = add as a Member (on a Mac: invited until they accept), none = remove, cancel an invite, or leave (your own person). Online projects only: co_owner / member = the owner makes a Member a co-owner (changes the setup, keys and files) or a co-owner a Member again; team_add / team_remove with team_id = add or remove a Team you are in (everyone in it is a Member); files with locked_paths = the owner or a co-owner sets the files a Member can't change."},
		"team_id":          externalString("people, team_add or team_remove: the Team's team_id (from people's team_choices or teams)."),
		"locked_paths":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "people, level files: the complete list of extra files or folders (relative to the project) this Member can't change."},
		"agent_key":        externalString("agent_rule: one of your own agents: its key from agents, or its name."),
		"when_others_ask":  map[string]any{"type": "string", "maxLength": whenOthersAskMaxRunes, "description": "agent_rule: what your own agent may do when someone else asks it (empty clears it). It also goes with every read and fork of its chat as your guidance. An instruction, not a lock: to keep text from teammates, keep the chat private."},
		"purpose":          map[string]any{"type": "string", "maxLength": productAgentPurposeMaxRunes, "description": "agent_rule: your own agent's purpose (teammates can ask it only with one): " + agentLineGuide + "."},
		"pair":             map[string]any{"type": "string", "enum": []any{crewTeamAudienceOnlyMe, crewTeamAudienceChosen, crewTeamAudienceWholeTeam}, "description": "agent_rule: who works in your own agent's chat with you: only_me, chosen (with people) or whole_team. They read and type in it."},
		"share":            map[string]any{"type": "boolean", "description": "agent_rule: Let the Team ask it. true: the whole Team and their agents can ask your own agent questions and get answers, without seeing its chat; false turns it off."},
		"people":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": crewTeamAudienceMaxPeople, "description": "agent_rule with pair=chosen: the complete list of people who work in its chat, user IDs from directory."},
		"path":             externalString("resolve: the clashed file's path in the shared folder."),
		"clash_id":         externalString("resolve: the clash's id from clashes."),
		"keep":             map[string]any{"type": "string", "enum": []any{"current", "other"}, "description": "resolve: keep the file as it is now, or put the other person's version back."},
		"content":          map[string]any{"type": "string", "maxLength": crewTeamMergeMaxBytes, "description": "resolve: merged text to save instead of keep. online_schedules change: what it does."},
		"need":             externalString("work_answer: the request's id (from work_brief waiting_on_your_person)."),
		"button":           externalString("work_answer: the button you choose."),
		"comment":          externalString("work_answer: optional note, sent with the button (or alone)."),
		"pair_with_sender": map[string]any{"type": "boolean", "description": "fork_send: true (default) auto-pairs you on the teammate's accepted fork and keeps a parent link; false sends an unpaired private copy."},
		"note":             map[string]any{"type": "string", "maxLength": crewAgentForkNoteMaxRunes, "description": "fork_send: optional first note shown to the teammate when they open the fork (required when note_only is true)."},
		"note_only":        map[string]any{"type": "boolean", "description": "fork_send: true starts a fresh paired chat for the teammate with only your note, skipping this chat's history."},
		"helper":           externalString("work_answer with Ask my agent: which of your agents handles it (id or name)."),
	}, true)))), "action")
}

// Advertise only fields understood by the shared agent-rule path. In particular,
// a mixed-version client must never retry a named grant as Team-wide sharing.
func externalAgentAccessEnabled() bool {
	return unifiedShareEnabled() && slices.Contains(crewTerminalRuleKeys, "access_changes")
}

func withExternalAgentAccess(props map[string]any) map[string]any {
	if externalAgentAccessEnabled() {
		props["access_changes"] = crewAccessChangesToolSchema()
	}
	return props
}

func externalAgentRuleArgs(args map[string]any, enabled bool) (map[string]any, bool) {
	in := map[string]any{"agent_key": externalArg(args, "agent_key")}
	// Do not strip a narrowing field and forward just the broader legacy rule.
	for _, key := range []string{"ask_people", "pair_access", "org_shared", "org_ask_teams", "org_ask_people", "pair_timer"} {
		if _, supplied := args[key]; supplied {
			return nil, false
		}
	}
	changes, scoped := args["access_changes"]
	if scoped {
		if !enabled || changes == nil {
			return nil, false
		}
		in["access_changes"] = changes
	}
	for _, key := range []string{"pair", "share", "people", "when_others_ask", "purpose"} {
		if value, ok := args[key]; ok {
			if scoped {
				return nil, false
			}
			in[key] = value
		}
	}
	return in, true
}

func externalCrewTeamSyncReadOnlyAction(action string, args map[string]any) bool {
	switch action {
	case "invites", "native_sync_manifest", "agents", "search", "overview", "clashes", "directory", "way", "dashboards", "forks",
		"context", "catch_up_get", "work_brief", "onboarding", "onboarding_bundle",
		"setup_kit", "setup_plugins", "setup_list", "setup_get", "setup_targets",
		"company_team_list", "company_team_get", "company_team_catch_up":
		return true
	case "people":
		return externalArg(args, "level") == "" && externalArg(args, "person") == "" && externalArg(args, "team_id") == ""
	case "digest":
		op := strings.ToLower(strings.TrimSpace(externalArg(args, "digest_op")))
		return op == "" || op == "status"
	case "online_schedules":
		op := strings.ToLower(strings.TrimSpace(externalArg(args, "schedule_op")))
		return op == "" || op == "list"
	default:
		return false
	}
}

func (api *StreamingAPI) externalCrewTeamSyncCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	project, action := externalArg(args, "crew_id"), externalArg(args, "action")
	if personalMCPConnectionMode(claims) == "read_only" && !externalCrewTeamSyncReadOnlyAction(action, args) {
		viewer := ""
		if claims != nil {
			viewer = claims.UserID
		}
		log.Printf("[EXTERNAL_MCP_CATCHUP] event=scope_refused viewer=%s tool=%s:%s mode=read_only reason=read_only_connection", logUsernameForUserID(viewer), externalCrewTeamSyncTool, action)
		externalError(w, http.StatusForbidden, "read_only_connection", "Strict Read-only connections allow zero writes, including crew_team_sync action="+action+". Switch to Read & Act mode in Organization › MCP endpoint to make changes.")
		return
	}
	if action == "accept" {
		var finish func()
		w, r, finish = startCrewTeamJoin(w, r, project)
		defer finish()
	}

	// PLAT-746-463: an invited person lists and answers their own invites over MCP,
	// through the website's own routes and checks; no dashboard is involved.
	if action == "invites" {
		api.listCrewTeams(w, r.WithContext(context.WithValue(r.Context(), UserContextKey, claims)))
		return
	}
	if action == "native_sync_manifest" {
		api.externalCrewNativeSyncManifest(w, r, claims)
		return
	}
	if strings.HasPrefix(action, "company_team") {
		out, refusal := api.companyTeamsTool(r.Context(), claims, action, args)
		if refusal != nil {
			externalError(w, refusal.status, refusal.code, refusal.message)
			return
		}
		externalJSON(w, out)
		return
	}
	if project == "" {
		externalError(w, http.StatusBadRequest, "invalid_arguments", "crew_id is required for "+action+".")
		return
	}
	if crewChecklistAction(action) {
		api.externalCrewChecklistCall(w, r, project, action, args)
		return
	}
	if slices.Contains(crewWorkActions, action) {
		api.externalCrewWorkCall(w, r, claims, project, args)
		return
	}
	if action == "fork_from" || action == "forks" || action == "fork_send" || action == "fork_accept" || action == "fork_decline" || action == "fork_cancel" {
		out, err := api.crewAgentForkTool(r, claims, project, action, args)
		if err != nil {
			externalError(w, 403, "agent_fork_unavailable", err.Error())
			return
		}
		externalJSON(w, json.RawMessage(out))
		return
	}
	switch action {
	case "accept", "decline":
		body, _ := json.Marshal(map[string]bool{"accept": action == "accept"})
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/invite", bytes.NewReader(body))
		api.handleCrewTeam(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project, "op": "invite"}))
		return
	case "agents":
		// On a Mac the Team lives on the server: the Crew's owner reads it there with their saved connection, under
		// the server's own Team checks, instead of looking for a Team record on the Mac.
		if IsLocalMode() {
			if ownerOfCrewProjectID(project) != claims.UserID {
				externalError(w, http.StatusForbidden, "team_forbidden", "Open your own copy of this project to read its Team.")
				return
			}
			_, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
			if err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			var result json.RawMessage
			if err = crewTeamRemoteJSON(r.Context(), claims.UserID, connection, http.MethodGet, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+"/tab", nil, &result); err != nil {
				log.Printf("[CREW_TEAM] project=%s event=local_team_read_failed peer=%s reason=%q", project, binding.PeerProjectID, err)
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			externalJSON(w, json.RawMessage(crewTeamChatAgents(result)))
			return
		}
		req := httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+"/tab", nil)
		rec := httptest.NewRecorder()
		api.handleCrewTeamTab(rec, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
		if rec.Code >= 300 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
			return
		}
		externalJSON(w, json.RawMessage(crewTeamChatAgents(rec.Body.Bytes())))
		return
	case "search":
		q := url.Values{}
		if person := externalArg(args, "person"); person != "" {
			q.Set("person", person)
		}
		if query := externalArg(args, "query"); query != "" {
			q.Set("query", query)
		}
		if regex, ok := args["regex"].(bool); ok && regex {
			q.Set("regex", "true")
		}
		if since := externalArg(args, "since"); since != "" {
			q.Set("since", since)
		}
		if until := externalArg(args, "until"); until != "" {
			q.Set("until", until)
		}
		if tz := externalArg(args, "timezone"); tz != "" {
			q.Set("timezone", tz)
		} else if IsLocalMode() {
			if tz := crewTeamSearchLocalTimezone(); tz != "" && !strings.EqualFold(tz, "Local") {
				q.Set("timezone", tz)
			}
		}
		// The agent tool marks itself, so the server logs who searched.
		q.Set("for", "agent")
		suffix := "/search?" + q.Encode()
		if IsLocalMode() {
			if strings.EqualFold(project, crewTeamSearchAllProjectID) {
				connections, err := readDesktopConnections(claims.UserID)
				if err != nil {
					externalError(w, http.StatusConflict, "team_unavailable", err.Error())
					return
				}
				wanted := externalArg(args, "network")
				var chosen *desktopConnection
				names := make([]string, 0, len(connections))
				for i := range connections {
					c := connections[i]
					label := desktopConnectionLabel(c)
					names = append(names, label)
					if len(connections) == 1 || strings.EqualFold(wanted, label) || strings.EqualFold(wanted, c.Name) {
						chosen = &c
					}
				}
				if chosen == nil {
					externalError(w, http.StatusConflict, "team_unavailable", fmt.Sprintf("Choose a connected server first. Available: %s", strings.Join(names, ", ")))
					return
				}
				var result json.RawMessage
				if err = crewTeamRemoteJSON(r.Context(), claims.UserID, *chosen, http.MethodGet, "/api/crew-teams/all"+suffix, nil, &result); err != nil {
					externalError(w, http.StatusConflict, "team_unavailable", err.Error())
					return
				}
				externalJSON(w, result)
				return
			}
			_, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
			if err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			var result json.RawMessage
			if err = crewTeamRemoteJSON(r.Context(), claims.UserID, connection, http.MethodGet, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+suffix, nil, &result); err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			externalJSON(w, result)
			return
		}
		req := httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+suffix, nil)
		api.handleCrewTeamSearch(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
		return
	case "overview":
		// The Team › Overview page's data: what the Team is doing now and got done (#3900).
		suffix := "/overview?period=" + url.QueryEscape(externalArg(args, "period"))
		if IsLocalMode() {
			_, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
			if err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			var result json.RawMessage
			if err = crewTeamRemoteJSON(r.Context(), claims.UserID, connection, http.MethodGet, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+suffix, nil, &result); err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			externalJSON(w, result)
			return
		}
		req := httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+suffix, nil)
		api.handleCrewTeamOverview(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
		return
	case "digest":
		digestOp := externalArg(args, "digest_op")
		if digestOp == "settings" {
			externalError(w, http.StatusGone, "scheduler_retired", "Use Catch up and choose Repeat instead.")
			return
		}
		if digestOp == "run" || digestOp == "cancel" {
			body, _ := json.Marshal(map[string]any{"action": digestOp})
			if IsLocalMode() {
				_, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
				if err != nil {
					externalError(w, http.StatusConflict, "team_unavailable", err.Error())
					return
				}
				var result json.RawMessage
				if err = crewTeamRemoteJSON(r.Context(), claims.UserID, connection, http.MethodPost, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+"/digest/run", json.RawMessage(body), &result); err != nil {
					externalError(w, http.StatusConflict, "team_unavailable", err.Error())
					return
				}
				externalJSON(w, result)
				return
			}
			req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/digest/run", bytes.NewReader(body))
			api.handleCrewTeamDigestRun(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
			return
		}
		suffix := "/digest"
		if d := externalArg(args, "date"); d != "" {
			suffix += "?date=" + url.QueryEscape(d)
		}
		if IsLocalMode() {
			_, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
			if err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			var result json.RawMessage
			if err = crewTeamRemoteJSON(r.Context(), claims.UserID, connection, http.MethodGet, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+suffix, nil, &result); err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			externalJSON(w, result)
			return
		}
		req := httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+suffix, nil)
		api.handleCrewTeamDigest(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
		return
	case "online_schedules":
		// Team › Always-on agents' schedules, the same routes (#6979).
		op, method, body, err := teamOnlineScheduleCall(args)
		if err != nil {
			externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
			return
		}
		if IsLocalMode() {
			_, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
			if err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			var input any
			if body != nil {
				input = json.RawMessage(body)
			}
			var result json.RawMessage
			if err = crewTeamRemoteJSON(r.Context(), claims.UserID, connection, method, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+"/"+op, input, &result); err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			externalJSON(w, result)
			return
		}
		req := httptest.NewRequest(method, "/api/crew-teams/"+url.PathEscape(project)+"/"+op, bytes.NewReader(body))
		api.serveTeamOnlineSchedules(w, req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), project, op)
		return
	case "way", "way_add", "way_remove":
		out, err := api.crewTeamWayChat(r.Context(), claims, project, action, args)
		if err != nil {
			externalError(w, http.StatusBadRequest, "team_way_refused", err.Error())
			return
		}
		externalJSON(w, json.RawMessage(out))
		return
	case "directory":
		// The people who can be added: only a Team member or the owner may look, and only ids and names come back.
		if t, err := readCrewTeamOrNew(project, claims.UserID); err != nil || !crewTeamCanManage(t, claims.UserID) {
			externalError(w, http.StatusForbidden, "team_owner_required", "Join this project's Team to see who can be added.")
			return
		}
		status, raw := scheduleHandler(r, api.handleUserDirectory, http.MethodGet, "/api/users/directory", nil, nil, nil)
		var directory struct {
			Users []workflowAccessUser `json:"users"`
		}
		if status >= 400 || json.Unmarshal(raw, &directory) != nil {
			externalError(w, http.StatusServiceUnavailable, "users_unavailable", "The member directory could not be read.")
			return
		}
		people := []map[string]string{}
		for _, user := range directory.Users {
			people = append(people, map[string]string{"user_id": user.ID, "name": user.Username})
		}
		externalJSON(w, map[string]any{"people": people})
		return
	case "people":
		// The Crew's People list: no person returns the list as the People card shows it; person and level (works to
		// invite, none to remove) change one person, first returning the box of what happens (confirm=true applies).
		// The Team tab's own route, with its checks.
		vars := map[string]string{"project": project}
		ctx := context.WithValue(r.Context(), UserContextKey, claims)
		if externalArg(args, "person") == "" && externalArg(args, "team_id") == "" {
			api.handleCrewPeopleView(w, mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+"/people", nil).WithContext(ctx), vars))
			return
		}
		in := map[string]any{"person": externalArg(args, "person"), "level": externalArg(args, "level"), "team": externalArg(args, "team_id")}
		for _, key := range []string{"confirm", "locked_paths", "selected_people", "team_mode", "review_key"} {
			if value, ok := args[key]; ok {
				in[key] = value
			}
		}
		body, _ := json.Marshal(in)
		api.handleCrewTeamPeople(w, mux.SetURLVars(httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/people", bytes.NewReader(body)).WithContext(ctx), vars))
		return
	case "settings":
		// The Team tab's switch and shared folders, the same saved record and checks as the website, the Mac app and the
		// team_sync chat tool (configure): the owner turns the Team on/off or removes folders;
		// joined members may add folders (crewTeamOwnerOnlyChange is the one check).
		team, err := readCrewTeamOrNew(project, claims.UserID)
		if err != nil || !crewTeamCanManage(team, claims.UserID) {
			externalError(w, http.StatusForbidden, "team_owner_required", "Join this project's Team to change its settings.")
			return
		}
		on, hasOn := args["on"].(bool)
		value, hasFolders := args["folders"]
		if !hasOn && !hasFolders {
			externalError(w, http.StatusBadRequest, "invalid_arguments", "settings needs on or folders.")
			return
		}
		if hasOn {
			team.On = on
		}
		if hasFolders {
			list, ok := value.([]any)
			if !ok || len(list) == 0 {
				externalError(w, http.StatusBadRequest, "invalid_arguments", "Choose at least one folder, such as folders=[\"team\"].")
				return
			}
			folders := make([]string, 0, len(list))
			for _, item := range list {
				folder, ok := item.(string)
				if !ok {
					externalError(w, http.StatusBadRequest, "invalid_arguments", "Choose folder names inside this project.")
					return
				}
				folders = append(folders, folder)
			}
			team.Folder = crewTeamFolder{Folders: folders}
		}
		body, _ := json.Marshal(team)
		req := httptest.NewRequest(http.MethodPut, "/api/crew-teams/"+url.PathEscape(project), bytes.NewReader(body))
		api.handleCrewTeam(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
		return
	case "dashboards":
		// The Share page's Dashboards tab, with the same server-written lines (crew_dashboards_tab.go).
		req := httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+"/dashboards-tab?kind="+url.QueryEscape(externalArg(args, "kind")), nil)
		api.handleCrewTeamDashboardsTab(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
		return
	case "agent_rule":
		in, valid := externalAgentRuleArgs(args, externalAgentAccessEnabled())
		if !valid {
			log.Printf("[CREW_TEAM] event=agent_rule_refused reason=invalid_access_patch")
			externalError(w, http.StatusBadRequest, "invalid_access_patch", "Send access_changes alone to a server that supports recipient sharing.")
			return
		}
		body, _ := json.Marshal(in)
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/agent-rule", bytes.NewReader(body))
		api.handleCrewTeamMemberAction(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project, "op": "agent-rule"}))
		return
	case "clashes", "resolve":
	default:
		externalError(w, http.StatusBadRequest, "invalid_arguments", "action must be agents, agent_rule, directory, people, settings, dashboards, clashes or resolve.")
		return
	}
	team, err := readCrewTeam(project)
	if err != nil {
		// The same refusal as any team the caller is not in, so a private Crew's Team is not revealed.
		externalError(w, http.StatusForbidden, "team_folder_forbidden", "This team is not shared with you; ask its owner to add you.")
		return
	}
	q := url.Values{"folder_id": {team.Folder.ID}}
	method, op := http.MethodGet, "clashes"
	var body []byte
	if action == "clashes" {
		q.Set("with_text", "1")
	} else {
		method, op = http.MethodPost, "resolve"
		in := map[string]any{"path": externalArg(args, "path"), "keep": externalArg(args, "keep"), "transfer_id": newCrewTeamTransfer()}
		if id, err := strconv.ParseUint(externalArg(args, "clash_id"), 10, 64); err == nil {
			in["winning_revision"] = id
		}
		if content, ok := args["content"].(string); ok {
			in["content"] = content
		}
		body, _ = json.Marshal(in)
	}
	req := httptest.NewRequest(method, "/api/crew-teams/"+url.PathEscape(project)+"/"+op+"?"+q.Encode(), bytes.NewReader(body))
	req = mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project, "op": op})
	api.handleCrewTeamHistory(w, req)
}

// externalCrewWorkCall: the Team's asks over MCP, as the person (no agent). A Team-on
// Crew uses the Team under its membership checks (forwarded to the server from a
// Mac); a Team-off Crew shows its owner their own agents' asks.
func (api *StreamingAPI) externalCrewWorkCall(w http.ResponseWriter, r *http.Request, claims *UserClaims, project string, args map[string]any) {
	actor := crewWorkPersonActor(claims.UserID)
	off, err := crewWorkTeamOff(r.Context(), claims.UserID, project)
	if err != nil {
		externalError(w, http.StatusConflict, "work_unavailable", err.Error())
		return
	}
	if off {
		if ownerOfCrewProjectID(project) != claims.UserID {
			externalError(w, http.StatusForbidden, "work_forbidden", "This project's Team is off. Only its owner has asks here.")
			return
		}
		out, err := crewWorkPersonal(r.Context(), project, claims.UserID, actor, args)
		if err != nil {
			externalError(w, 400, "work_refused", err.Error())
			return
		}
		externalJSON(w, json.RawMessage(out))
		return
	}
	in := crewWorkInputFromArgs(args)
	if IsLocalMode() {
		_, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
		if err != nil {
			externalError(w, http.StatusConflict, "work_unavailable", err.Error())
			return
		}
		route := "/api/crew-teams/" + url.PathEscape(binding.PeerProjectID) + "/work"
		var body any
		method := http.MethodPost
		if in.Op == "work_brief" {
			method = http.MethodGet
			route += "?" + url.Values{"op": {in.Op}, "chat_key": {actor.ChatKey}}.Encode()
		} else {
			body = struct {
				crewWorkInput
				ChatKey string `json:"chat_key"`
			}{in, actor.ChatKey}
		}
		var out json.RawMessage
		if err := crewTeamRemoteJSON(r.Context(), claims.UserID, connection, method, route, body, &out); err != nil {
			externalError(w, 400, "work_refused", err.Error())
			return
		}
		externalJSON(w, out)
		return
	}
	team, err := readCrewTeam(project)
	if err != nil {
		externalError(w, http.StatusNotFound, "team_unavailable", "This project's Team is not available to you")
		return
	}
	out, err := crewWorkDo(r.Context(), crewWorkScope{Project: project, Team: &team}, claims.UserID, actor, in)
	if err != nil {
		externalError(w, 400, "work_refused", err.Error())
		return
	}
	externalJSON(w, out)
}
