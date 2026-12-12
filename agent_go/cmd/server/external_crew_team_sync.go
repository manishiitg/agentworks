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
	add(externalCrewTeamSyncTool, "A project Team: search (crew_id=\"all\" searches across all your Teams in one call; optional person name/id, query, regex, since, until) is the fastest read-only way to answer what a teammate worked on, whether they updated something, or to catch up across all your Teams: in one server call it returns live status/PRs, matching team/digests lines, and matching or post-digest turns across admitted Whole-chat and Summaries-only agents (never reads Private or Only-me chats; when privacy_notice is returned for Summaries-only hits, summarize work outcomes only and never quote raw text). overview (period day or week) says what the Team is doing and got done: who and which agent is working now, chats, decisions and tokens used, also per person. catch_up (period since_last [default], day, or week; optional person or people array of user_ids/names; optional writer agent name/address; optional refresh=true or cancel=true) reads Whole-chat teammates' turns since your last catch-up on the server, queues your chosen/idle shared writer agent, and returns the stored summary or its live progress (Private agents = status/PR only, Only-me excluded; zero turns spent when nothing is new). fork_from (agent_key=teammate agent ID) copies a shared Mac agent whose chat is not private from its validated saved source to your own connected Mac, with its owner's guidance (follow it); private chats refuse, source unchanged and no logins/files copied. fork_send (agent_key, person=user_id) sends a copy of your own agent's whole conversation to a teammate in this project, with their acceptance; the request is approval. The copy is a new Only-me agent and yours stays unchanged. No files, memory, skills or logins move. forks lists pending copies; fork_accept, fork_decline and fork_cancel use fork_id. way lists how the Team works (the apps and secrets it shares, and the apps each person signs in to themselves); way_add (item app or secret, id) is \"Add to Team\" for one of your own: an app or secret with no login or an API key is copied to the Team once and you keep yours, an app with a personal sign-in is never copied (each person signs in themselves), a secret's value is never shown; way_remove takes one off; every Team member may. agents lists its agents as the Team tab shows them (what each uses, its person's \"When others ask\" rule, what teammates see of its chat); agent_rule (agent_key, share, chat_level, keep_chat_private and/or when_others_ask) sets them for one of your own agents only: share is only_me or team (team is always the whole Team); chat_level is whole, summaries (default for new agents; daily digest only), or private (no server copy; keep_chat_private=true/false is shorthand for private/whole). directory lists the people who can be added; people lists the project's Team as the People card shows it (the owner, members, and who is still invited); with person and level (works to invite, none to remove or cancel an invite) it changes one person and first returns a box (what happens, what stays): show it and call again with confirm=true. Anyone who manages the Team adds or removes people; they are invited and join when they accept. To give someone only the dashboards, use the dashboard's own Share (Specific people). dashboards (kind) lists what this project publishes, the same list and lines as the Share page's Dashboards tab: dashboards, artifacts and motion, who can open each, and the owner's public link on a server project. settings (on, folders) chooses the complete shared-folder list, with at least one folder, the same as the Team tab. Include existing folders to keep them. Only the project's owner turns the Team on or off or removes a folder; joined members may add folders. Open clashes in a project Team's shared folder (two people changed the same lines of a file) and how to resolve them. clashes lists each with both versions: current (the file now) and other (the other person's, kept in history), as text for text files up to 2 MiB. resolve (path, clash_id) keeps current, puts the other back (keep=other), or saves merged text (content) as a new revision every copy downloads, and closes the clash. invites lists the Teams you are in and your open invites; accept or decline (crew_id) answers your own invite, the same as the website: accepting makes you a member. Asks: work_brief shows my_tasks (asks sent to you that you have not finished) and waiting_on_your_person (requests waiting on you). Needs-you cards: work_answer (need, button, optional helper) answers a card the Team panel shows for you, the same as clicking its button (Ask my agent hands it to one of your agents); your own agents ask by sending to target=person:<name> with buttons. Track work and decisions in the project's own issue tracker (GitHub, Jira or files). catch_up_buttons (no crew_id needed) lists or changes your own extra Catch up buttons (button_op add/change/remove; button_kind me or others; name; prompt = what the catch up looks for)."+crewChecklistToolHelp, true, false, crewChecklistProperties(map[string]any{
		"crew_id":           externalString("Project ID from workspace action=list, from team_invites for accept and decline, or \"all\" with action=search to search across all your Teams in one call. Not needed for invites."),
		"action":            map[string]any{"type": "string", "enum": []any{"search", "overview", "catch_up", "ask_team", "digest", "online_schedules", "work_brief", "work_answer", "setup_targets", "setup_apply", "setup_skip", "setup_kit", "setup_list", "setup_get", "setup_share", "setup_edit", "setup_remove", "setup_checklist", "fork_from", "fork_send", "forks", "fork_accept", "fork_decline", "fork_cancel", "clashes", "resolve", "agents", "agent_rule", "pair", "directory", "people", "settings", "dashboards", "invites", "accept", "decline", "way", "way_add", "way_remove", "catch_up_buttons"}},
		"button_op":         map[string]any{"type": "string", "enum": []any{"list", "add", "change", "remove"}, "description": "catch_up_buttons: list (default), add (button_kind, name, prompt), change (button_id, button_kind, name, prompt) or remove (button_id) one of your own Catch up buttons."},
		"button_id":         externalString("catch_up_buttons change/remove: the button's id from list."),
		"button_kind":       map[string]any{"type": "string", "enum": []any{"me", "others"}, "description": "catch_up_buttons: me (For me: what needs you) or others (What others did: a person or Teams)."},
		"name":              externalString("catch_up_buttons add/change: the button's short label (up to 40 characters)."),
		"prompt":            externalString("catch_up_buttons add/change: what the catch up should look for and report, in plain words (up to 600 characters)."),
		"query":             map[string]any{"type": "string", "maxLength": 200, "description": "search: optional keyword or regex (2-200 chars) to match across Team digests and admitted chats; omit to browse recent work."},
		"regex":             map[string]any{"type": "boolean", "description": "search: true to treat query as a case-insensitive regular expression."},
		"since":             externalString("search: time window start (e.g. 24h, 7d, today [start of caller local calendar day, DST-aware], 2026-12-01, or RFC3339). Defaults to 24h when browsing without query, 7d when searching with query."),
		"until":             externalString("search: optional time window end (date, age, today, or RFC3339)."),
		"network":           externalString("search with crew_id=\"all\" on Mac: optional company name when connected to several servers."),
		"question":          externalString("ask_team: specific question to answer across the Team (reads digests first, then Whole-chat turns only if needed; never reads Summaries-only or Private raw chats)."),
		"digest_op":         map[string]any{"type": "string", "enum": []any{"status", "run", "cancel", "settings"}, "description": "digest: status (default, returns latest digest, past dates, and settings), run (Run now), cancel, or settings (on=true/false, cadence, time, timezone, where=online|mac)."},
		"cadence":           map[string]any{"type": "string", "enum": []any{"daily", "weekdays", "weekly"}, "description": "digest settings: how often (default daily)."},
		"time":              externalString("digest settings: time of day, HH:MM (default 08:00)."),
		"timezone":          externalString("digest settings: IANA timezone, for example Asia/Kolkata (default UTC)."),
		"where":             map[string]any{"type": "string", "enum": []any{"online", "mac"}, "description": "digest settings: online (Team's online project, 24/7) or mac (this Mac project, runs while this Mac is on)."},
		"project_id":        externalString("online_schedules: the schedule's online_project_id, from the list."),
		"schedule":          externalString("online_schedules: the schedule's id, from the list (no schedule lists them)."),
		"schedule_op":       map[string]any{"type": "string", "enum": []any{"list", "run", "change"}, "description": "online_schedules: list (default), run once now, or change your own (on, cron, timezone, content). The Team summary is changed with digest instead."},
		"cron":              externalString("online_schedules change: when it runs, as a 5-field cron line (with timezone)."),
		"date":              externalString("digest: optional YYYY-MM-DD date to read an earlier team summary."),
		"pair_action":       map[string]any{"type": "string", "enum": []any{"view", "participate", "revoke", "stop_chat", "start", "stop", "add", "remove"}, "description": "pair: view (full history), participate (send until removed), or revoke for audience chosen with one chosen_people user ID, or explicit whole_team. stop_chat ends all conversation access. Does not change agent sharing. start/stop/add/remove manage live participation."},
		"fork_id":           externalString("Pending copy ID from forks."),
		"period":            map[string]any{"type": "string", "enum": []any{"since_last", "day", "week"}, "description": "catch_up: since_last (default, since your last catch-up), day (24h), or week (7d). overview: day (default) or week."},
		"writer":            externalString("catch_up: optional own shared agent name, ID, or address to write the summary (defaults to last chosen, else idle)."),
		"refresh":           map[string]any{"type": "boolean", "description": "catch_up: true to start a fresh summary even when a recent one is already stored."},
		"cancel":            map[string]any{"type": "boolean", "description": "catch_up: true to cancel an in-progress Catch me up run."},
		"kind":              map[string]any{"type": "string", "enum": []any{"all", "dashboard", "artifact", "motion"}, "description": "dashboards: which kind to list (default all)."},
		"item":              map[string]any{"type": "string", "enum": []any{"app", "secret"}, "description": "way_add, way_remove: what to add to or take off the Team."},
		"id":                externalString("way_add: your own app's connection id (from your Vault) or your secret's name; way_remove: the id from way."),
		"replace":           map[string]any{"type": "boolean", "description": "way_add secret: replace the value already on the Team."},
		"on":                map[string]any{"type": "boolean", "description": "settings: turn the Team on or off (the project's main owner only). digest settings and online_schedules change: pause (false) or turn on (true)."},
		"folders":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "settings: complete chosen-folder list; at least one. Include existing folders to keep them. Members may add, only the owner may remove."},
		"confirm":           map[string]any{"type": "boolean", "description": "people: show the returned box (what happens, what stays), ask, and call again with confirm=true."},
		"person":            externalString("search: optional teammate name, email, or user_id (or linked online project name) to filter by; omit for the whole Team. people: the user_id of one person (find them with directory). Without it, people returns the list."),
		"level":             map[string]any{"type": "string", "enum": []any{"works", "none"}, "description": "people: works = invite to the Team (the shared folder, their agents here, asking the Team's agents; invited until they accept), none = remove, or cancel their invite."},
		"agent_key":         externalString("agent_rule: one of your own agents: its key from agents, or its name."),
		"in_team":           map[string]any{"type": "boolean", "description": "agent_rule: Shared with team (true) or Private (false) for your own agent."},
		"audience":          map[string]any{"type": "string", "enum": []any{crewTeamAudienceWholeTeam, crewTeamAudienceChosen}, "description": "pair: who may join the Pair: whole_team (the default) or chosen (only chosen_people)."},
		"chosen_people":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "pair: the complete chosen list, user IDs of people in this Team (from directory); used with audience=chosen."},
		"when_others_ask":   map[string]any{"type": "string", "maxLength": whenOthersAskMaxRunes, "description": "agent_rule: what your own agent may do when someone else asks it (empty clears it). It also goes with every read and fork of its chat as your guidance. An instruction, not a lock: to keep text from teammates, keep the chat private."},
		"purpose":           map[string]any{"type": "string", "maxLength": productAgentPurposeMaxRunes, "description": "agent_rule: your own agent's purpose, saved with the share (sharing needs it): " + agentLineGuide + "."},
		"share":             map[string]any{"type": "string", "enum": []any{crewShareOnlyMe, crewShareTeam}, "description": "agent_rule: who can ask your own agent: only_me (Private: only its person) or team (teammates and their agents can ask it and hand it work)."},
		"chat_level":        map[string]any{"type": "string", "enum": []any{"whole", "summaries"}, "description": "agent_rule: what teammates see of your chat once it is shared: whole (readable, catch-up, fork, in digest) or summaries (default for new agents; ask only; no open/read/fork; kept on server ONLY for the daily team digest)."},
		"keep_chat_private": map[string]any{"type": "boolean", "description": "agent_rule: true = Private (the same as share=only_me), false = chat_level whole."},
		"path":              externalString("resolve: the clashed file's path in the shared folder."),
		"clash_id":          externalString("resolve: the clash's id from clashes."),
		"keep":              map[string]any{"type": "string", "enum": []any{"current", "other"}, "description": "resolve: keep the file as it is now, or put the other person's version back."},
		"content":           map[string]any{"type": "string", "maxLength": crewTeamMergeMaxBytes, "description": "resolve: merged text to save instead of keep. online_schedules change: what it does."},
		"need":              externalString("work_answer: the request's id."),
		"button":            externalString("work_answer: the button you choose."),
		"helper":            externalString("work_answer with Ask my agent: which of your agents handles it (id or name)."),
	}, true), "action")
}

func (api *StreamingAPI) externalCrewTeamSyncCall(w http.ResponseWriter, r *http.Request, args map[string]any) {
	claims := GetUserFromContext(r.Context())
	project, action := externalArg(args, "crew_id"), externalArg(args, "action")
	if action == "accept" {
		var finish func()
		w, r, finish = startCrewTeamJoin(w, r, project)
		defer finish()
	}

	// PLAT-746-463: an invited person lists and answers their own invites over MCP,
	// through the website's own routes and checks; no dashboard is involved.
	if action == "catch_up_buttons" {
		out, err := catchUpButtonsTool(r.Context(), claims.UserID, args)
		if err != nil {
			externalError(w, http.StatusBadRequest, "invalid_arguments", err.Error())
			return
		}
		externalJSON(w, json.RawMessage(out))
		return
	}
	if action == "invites" {
		api.listCrewTeams(w, r.WithContext(context.WithValue(r.Context(), UserContextKey, claims)))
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
		// An agent may receive Summaries-only chat text to summarise; a person's screen never does.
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
	case "catch_up":
		// Server-owned Catch me up (#5143): reads digests first, then new Whole-chat turns, picks writer, returns summary or progress.
		body := catchUpRequestBodyFromArgs(args)
		if IsLocalMode() {
			_, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
			if err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			var result json.RawMessage
			if err = crewTeamRemoteJSON(r.Context(), claims.UserID, connection, http.MethodPost, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+"/catch-up", json.RawMessage(body), &result); err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			externalJSON(w, result)
			return
		}
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/catch-up", bytes.NewReader(body))
		api.handleCrewTeamCatchUp(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
		return
	case "ask_team":
		askReq := map[string]any{"action": "ask", "compact": true}
		if b, ok := args["cancel"].(bool); ok && b {
			askReq["action"] = "cancel"
		}
		if qText := externalArg(args, "question"); qText != "" {
			askReq["question"] = qText
		}
		if wr := externalArg(args, "writer"); wr != "" {
			askReq["writer"] = wr
		}
		body, _ := json.Marshal(askReq)
		if IsLocalMode() {
			_, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
			if err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			var result json.RawMessage
			if err = crewTeamRemoteJSON(r.Context(), claims.UserID, connection, http.MethodPost, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+"/ask-team", json.RawMessage(body), &result); err != nil {
				externalError(w, http.StatusConflict, "team_unavailable", err.Error())
				return
			}
			externalJSON(w, result)
			return
		}
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/ask-team", bytes.NewReader(body))
		api.handleCrewTeamAskTeam(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
		return
	case "digest":
		digestOp := externalArg(args, "digest_op")
		if digestOp == "settings" {
			settings := map[string]any{}
			if on, ok := args["on"].(bool); ok {
				settings["enabled"] = on
			}
			for _, key := range []string{"cadence", "time", "timezone", "where"} {
				if v := externalArg(args, key); v != "" {
					settings[key] = v
				}
			}
			body, _ := json.Marshal(settings)
			if IsLocalMode() {
				localClaims, binding, connection, err := api.desktopCrewChatBinding(r.Context(), project)
				if err != nil {
					externalError(w, http.StatusConflict, "team_unavailable", err.Error())
					return
				}
				var saved crewTeamDigestConfig
				if err = crewTeamRemoteJSON(r.Context(), localClaims.UserID, connection, http.MethodPut, "/api/crew-teams/"+url.PathEscape(binding.PeerProjectID)+"/digest/config", json.RawMessage(body), &saved); err != nil {
					externalError(w, http.StatusConflict, "digest_schedule", err.Error())
					return
				}
				if _, serr := api.syncLocalMacCrewTeamDigestSchedule(r.Context(), localClaims.UserID, project, binding.PeerProjectID, "", saved); serr != nil {
					externalError(w, http.StatusConflict, "digest_schedule", serr.Error())
					return
				}
				externalJSON(w, saved)
				return
			}
			req := httptest.NewRequest(http.MethodPut, "/api/crew-teams/"+url.PathEscape(project)+"/digest/config", bytes.NewReader(body))
			api.handleCrewTeamDigestConfig(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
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
		if externalArg(args, "person") == "" {
			api.handleCrewPeopleView(w, mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+"/people", nil).WithContext(ctx), vars))
			return
		}
		in := map[string]any{"person": externalArg(args, "person"), "level": externalArg(args, "level")}
		for _, key := range []string{"confirm"} {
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
		in := map[string]any{"agent_key": externalArg(args, "agent_key")}
		for _, key := range []string{"in_team", "share", "chat_level", "keep_chat_private", "when_others_ask", "purpose"} {
			if value, ok := args[key]; ok {
				in[key] = value
			}
		}
		body, _ := json.Marshal(in)
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/agent-rule", bytes.NewReader(body))
		api.handleCrewTeamMemberAction(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project, "op": "agent-rule"}))
		return
	case "pair":
		in := map[string]any{
			"agent_key": externalArg(args, "agent_key"),
			"action":    firstNonEmptyTrimmed(externalArg(args, "pair_action"), "start"),
		}
		if scope := externalArg(args, "audience"); scope != "" {
			in["scope"] = scope
		}
		if people, ok := args["chosen_people"]; ok {
			in["people"] = people
		}
		body, _ := json.Marshal(in)
		req := httptest.NewRequest(http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/pair", bytes.NewReader(body))
		api.handleCrewTeamPair(w, mux.SetURLVars(req.WithContext(context.WithValue(r.Context(), UserContextKey, claims)), map[string]string{"project": project}))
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
