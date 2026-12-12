package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

// The same actions as the Team Files/Sync panels. Shared-agent turns retain the
// owner's file authority and the existing per-message change instructions.
func (api *StreamingAPI) registerCrewTeamChatTool(reg definitionToolRegistrar, gate *productToolGate, claims *UserClaims, readOnly bool, sessionID, root, sharedSender, sourceKey string) error {
	if claims == nil || claims.UserID == "" {
		return nil
	}
	gate.Declare("team_sync")
	return reg.RegisterCustomToolWithTimeout("team_sync", "Work with this project's Team. search (optional project=\"all\" for all your Teams in one call, person name/id, query, regex, since, until, timezone) is the fastest read-only way to answer what a teammate worked on, whether they updated something, or to catch up across all your Teams: in one server call it returns live status/PRs, matching team/digests lines, and matching or post-digest turns across admitted Whole-chat and Summaries-only agents (never reads Private or Only-me chats; when privacy_notice is returned for Summaries-only hits, summarize work outcomes only and never quote raw text). Always cite latest_evidence_at (distinct from checked_at), source, coverage, and evidence_mode (saved vs live); never present stale, partial, or unknown saved records as current. Use since=\"today\" with caller timezone for the local calendar day (DST-aware, not rolling 24h). overview (period day or week) says what the Team is doing and got done: who and which agent is working now, chats, decisions and tokens used, also per person. catch_up (period since_last [default], day, or week; optional person or people array of user_ids/names; optional writer agent name/address; optional refresh=true or cancel=true) reads Whole-chat teammates' turns since your last catch-up on the server, queues your chosen/idle shared writer agent, and returns the stored summary or its live progress (Private agents = status/PR only, Only-me excluded; zero turns spent when nothing is new). fork_from (agent_key=teammate agent ID) copies a shared Mac agent whose chat is not private from its validated saved source to your own connected Mac, with its owner's guidance (follow it); private chats refuse, source unchanged and no logins/files copied. fork_send (person=user_id) sends a copy of your current agent's conversation to a teammate it is shared with in this project (share it in Team first; a very large chat sends its newest part); this request is approval. Their copy starts Only me; yours stays unchanged. forks lists pending copies; fork_accept, fork_decline and fork_cancel use fork_id. No files, memory, skills or logins move. Asks (this project's work between agents): hand work to another agent with messages ask (or send with expects_reply=true); a plain send is only a notice. work_brief at the start of a session returns my_tasks (asks sent to you that you have not finished; answer in their inbox_id, status=in_progress while you work, then done) and waiting_on_your_person (requests your person must answer). Blocked on a person (a review, an approval, a decision)? Send to messages target=person:<name> with one to three buttons such as Approve, Not now, Ask my agent; it pins a Needs-you card in the Team panel, only that person can answer, and their click comes back as the reply in that thread. work_answer (need, button, optional helper = one of your agents) answers a card that is for your person, when they ask you to. Track work and decisions in the project's own issue tracker (GitHub, Jira or files) with your own tools. finding posts one short line from a scheduled run to Team Activity under the schedule's name; only during a scheduled run, and a run with nothing to report posts nothing. These are explicit Team entries visible to teammates, never private chat excerpts: do not include secrets. Use them as your actual current chat; no agent_key is needed. A finding from your own Only-me or unregistered agent is visible only to you. A shared ask can post only publicly as its trusted In-team source. Use your team's shared folder and Sync history. status lists your teams; choose project from that list. sync answers whether the Team folder is in step with the one line the Team panel shows (this Mac's own copy in a Mac chat), whether it needs a look, and the latest change. recent, clashes, compare (path, left, right), read_revision (path, revision), files (at most 200 entries a call: next_offset in the reply is the offset for the next page; path narrows to one folder) and read_file read the shared folder. save_file (path, content, base from files) is a normal save; stale saves keep the previous version in history. clashes lists open clashes (two people changed the same lines of a file) with both versions: current (the file now) and other (the other person's, kept in history), as text for text files up to 2 MiB. resolve (path, clash_id from clashes) keeps current, puts the other back (keep=other), restores keep=revision:N, or saves your merged text (content); each change is a NEW revision every copy downloads, and the clash is closed. restore uses revision and saves it as a NEW revision. move_here (project) moves where your own agents in a joined Team's project work back to this Mac's copy of it, when the app says the project works on the website; only when your person asks. leave removes you from a joined Team; agent_visibility (agent_key, in_team) shares one of your own agents with the Team (in_team=true) or not (false) (new agents made in the app start Private until their maker shares them; a chat told to join the Team still starts shared, with Summaries only once shared). agents lists the Team's agents as the Team tab shows them, each with its key (your own ones have can_edit_rule). agent_rule (agent_key, share, chat_level, keep_chat_private, when_others_ask and/or purpose) sets, for your own agent, how it is shared (share is only_me or team, and team is always the whole Team; chat_level is whole, summaries [default once shared; daily digest only], or private [no server copy; keep_chat_private=true/false is shorthand for private/whole]) and what it does when someone else asks it; an agent is shared only with a purpose and limits (when_others_ask), so set them up with your person first and pass them with share; agent_key is its key from agents, or simply its name. directory lists company people (find a person by name there, then use their user_id). configure, like the Team tab: people replaces the roster with user_id (anyone in the Team; the owner always stays); folders=[…] sets the complete chosen-folder list (at least one; include existing folders to keep them). Anyone in the Team may add folders; a missing folder is made. Only the project's owner stops sharing an existing folder or turns the Team on or off (on=true/false; on starts with team/ when nothing is shared). Chats, personal memory, app files, passwords and keys stay private. A person added is invited and joins only when they accept; every member reads and writes the shared folder. Online projects the Team uses: a project on the server whose owner put this Team in its Users (its Access page, Users, or crew_owners team_add in that project's chat). Everyone in the Team works with it as a User and asks its agents through their own agent; its agents work on the server around the clock, even when Macs are off. Several Teams may use one online project; each Team's shared folders and Team instructions sync into its own folder under teams/ there (named after the Team) (its setup, skills and keys stay its own). There is no adding from the Mac: to get one, create it on the server, or ask for something to run online in a Mac chat. project_remove (project_id) takes one out of this Team (the Team's owner, or that project's owner or co-owners); in an online project's own chat, status lists this_project_in_teams (use that team_id as project). status lists the online projects. online_schedules lists the schedules that run in them; with project_id and schedule it runs one now (schedule_op=run) or pauses or changes your own (schedule_op=change with on, cron, timezone or content). The Team summary is changed with digest instead. way lists how this Team works (the apps and secrets it shares, and the apps each person signs in to themselves); way_add (item app or secret, id) adds one of your own with \"Add to Team\": an app or secret with no login or an API key is copied to the Team once and you keep yours; an app with a personal sign-in is never copied, it is listed as \"each person signs in themselves\"; the secret's value is never shown. On a Mac, a key kept in this Mac's own Vault goes straight from the Mac to the Team's server and never passes through the chat: give only its name. way_remove takes one off. Every Team member may do both. status with project shows the Team. status also lists your open invites; accept or decline one with its project (your own answer, from your own chat); accepting on a Mac needs a place, so ask your person where the Team should live first: new_folder=true (~/AgentWorks/<Team>), folder=<absolute path> (a folder that is one of their projects links that project; any other folder gets the Team's project), or into_this_project=true (links this project). This shares the selected folder with those enabled people; other files stay outside the Team folder. Only your admitted teams are available. Other people's private chats and sign-ins are never transferred. On this Mac a paired project uses its existing server connection. catch_up_buttons lists or changes your person's own extra Catch up buttons (button_op add/change/remove; button_kind me or others; name; prompt = what the catch up looks for): write the prompt from what they want, show it, and save after they agree."+crewChecklistToolHelp, map[string]any{"type": "object", "properties": crewChecklistProperties(map[string]any{
		"action":            map[string]any{"type": "string", "enum": []string{"fork_from", "fork_send", "forks", "fork_accept", "fork_decline", "fork_cancel", "work_brief", "work_answer", "finding", "status", "search", "overview", "catch_up", "ask_team", "digest", "online_schedules", "sync", "recent", "clashes", "compare", "read_revision", "resolve", "restore", "files", "read_file", "save_file", "directory", "people", "configure", "accept", "decline", "move_here", "leave", "agents", "agent_visibility", "agent_rule", "pair", "dashboards", "way", "way_add", "way_remove", "setup_targets", "setup_apply", "setup_skip", "setup_kit", "setup_list", "setup_get", "setup_share", "setup_edit", "setup_remove", "setup_checklist", "project_remove", "catch_up_buttons"}},
		"button_op":         map[string]any{"type": "string", "enum": []string{"list", "add", "change", "remove"}, "description": "catch_up_buttons: list (default), add (button_kind, name, prompt), change (button_id, button_kind, name, prompt) or remove (button_id) one of your person's own Catch up buttons."},
		"button_id":         map[string]any{"type": "string", "description": "catch_up_buttons change/remove: the button's id from list."},
		"button_kind":       map[string]any{"type": "string", "enum": []string{"me", "others"}, "description": "catch_up_buttons: me (For me: what needs your person) or others (What others did: a person or Teams)."},
		"name":              map[string]any{"type": "string", "maxLength": catchUpButtonNameMax, "description": "catch_up_buttons add/change: the button's short label."},
		"prompt":            map[string]any{"type": "string", "maxLength": catchUpButtonPromptMax, "description": "catch_up_buttons add/change: what the catch up should look for and report, in plain words."},
		"query":             map[string]any{"type": "string", "maxLength": 200, "description": "search: optional keyword or regex (2-200 chars) to match across Team digests, decisions, knowledge and admitted chats; omit to browse recent work."},
		"regex":             map[string]any{"type": "boolean", "description": "search: true to treat query as a case-insensitive regular expression."},
		"since":             map[string]any{"type": "string", "description": "search: time window start (e.g. 24h, 7d, today [start of caller local calendar day, DST-aware], 2026-12-01, or RFC3339). Defaults to 24h when browsing without query, 7d when searching with query."},
		"until":             map[string]any{"type": "string", "description": "search: optional time window end (date, age, today, or RFC3339)."},
		"question":          map[string]any{"type": "string", "maxLength": 1000, "description": "ask_team: specific question to answer across the Team (reads digests first, then Whole-chat turns only if needed; never reads Summaries-only or Private raw chats)."},
		"digest_op":         map[string]any{"type": "string", "enum": []string{"status", "run", "cancel", "settings"}, "description": "digest: status (default, returns latest digest, past dates, and settings), run (Run now — reads new Whole-chat and Summaries-only turns since last run and updates team/digests/<date>.md), cancel, or settings (on=true/false, cadence, time, timezone, where=online|mac): keeps one normal schedule named Daily team digest in the Team's online project (24/7) or on this Mac (while Mac is on)."},
		"cadence":           map[string]any{"type": "string", "enum": []string{"daily", "weekdays", "weekly"}, "description": "digest settings: how often (default daily)."},
		"time":              map[string]any{"type": "string", "description": "digest settings: time of day, HH:MM (default 08:00)."},
		"timezone":          map[string]any{"type": "string", "description": "search & digest settings: caller IANA timezone (DST-aware), for example Asia/Kolkata or America/New_York."},
		"where":             map[string]any{"type": "string", "enum": []string{"online", "mac"}, "description": "digest settings: where the Daily team digest schedule runs — online (Team's online project, 24/7) or mac (this Mac project, runs while this Mac is on)."},
		"date":              map[string]any{"type": "string", "description": "digest: optional YYYY-MM-DD date to read an earlier team summary."},
		"pair_action":       map[string]any{"type": "string", "enum": []string{"view", "participate", "revoke", "stop_chat", "start", "stop", "add", "remove"}, "description": "pair: view (full history), participate (send until removed), or revoke for audience chosen with one chosen_people user ID, or explicit whole_team. stop_chat ends all conversation access. Does not change agent sharing. start/stop/add/remove manage live participation."},
		"fork_id":           map[string]any{"type": "string", "description": "Pending copy ID from forks."},
		"period":            map[string]any{"type": "string", "enum": []string{"since_last", "day", "week"}, "description": "catch_up: since_last (default, since your last catch-up), day (24h), or week (7d). overview: day (default) or week."},
		"writer":            map[string]any{"type": "string", "description": "catch_up: optional own shared agent name, ID, or address to write the summary (defaults to last chosen, else idle)."},
		"refresh":           map[string]any{"type": "boolean", "description": "catch_up: true to start a fresh summary even when a recent one is already stored."},
		"cancel":            map[string]any{"type": "boolean", "description": "catch_up: true to cancel an in-progress Catch me up run."},
		"line":              map[string]any{"type": "string", "maxLength": 320, "description": "finding: one short line."},
		"need":              map[string]any{"type": "string", "description": "work_answer: the request's id (from work_brief waiting_on_your_person)."},
		"button":            map[string]any{"type": "string", "description": "work_answer: the button your person chose."},
		"comment":           map[string]any{"type": "string", "description": "work_answer: the note your person wrote, sent back with the button (or alone, with no button)."},
		"helper":            map[string]any{"type": "string", "description": "work_answer with Ask my agent: which of your agents handles it (id or name)."},
		"network":           map[string]any{"type": "string", "description": "Company name, if this Mac is connected to several companies and this project has no connection."},
		"agent_key":         map[string]any{"type": "string", "description": "agent_visibility, agent_rule: one of your own agents, by its key from agents (agent_rule also takes its name)."},
		"in_team":           map[string]any{"type": "boolean", "description": "agent_visibility, agent_rule: Shared with team (true) or Private (false) for your own agent."},
		"audience":          map[string]any{"type": "string", "enum": []string{crewTeamAudienceWholeTeam, crewTeamAudienceChosen}, "description": "pair: who may join the Pair: whole_team (the default) or chosen (only chosen_people)."},
		"chosen_people":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "pair: the complete chosen list, user IDs of people in this Team (from directory); used with audience=chosen."},
		"when_others_ask":   map[string]any{"type": "string", "maxLength": whenOthersAskMaxRunes, "description": "agent_rule: what your own agent may do when someone else asks it, in one or two plain sentences; a shared agent must keep some. It also goes with every read and fork of its chat as your guidance. An instruction, not a lock: to keep text from teammates, keep the chat private."},
		"purpose":           map[string]any{"type": "string", "maxLength": productAgentPurposeMaxRunes, "description": "agent_rule: your own agent's purpose, saved with the share (sharing needs it): " + agentLineGuide + "."},
		"share":             map[string]any{"type": "string", "enum": []string{crewShareOnlyMe, crewShareTeam}, "description": "agent_rule: who can ask your own agent: only_me (Private: only its person) or team (teammates and their agents can ask it and hand it work)."},
		"chat_level":        map[string]any{"type": "string", "enum": []string{"whole", "summaries"}, "description": "agent_rule: what teammates see of your chat once it is shared: whole (readable, catch-up, fork, in digest) or summaries (default once shared; ask only; no open/read/fork; kept on server ONLY for the daily team digest)."},
		"keep_chat_private": map[string]any{"type": "boolean", "description": "agent_rule: true = Private (the same as share=only_me), false = chat_level whole."},
		"on":                map[string]any{"type": "boolean", "description": "configure: the Team switch (the owner only). digest settings: turn the Daily digest schedule on or off. online_schedules change: pause (false) or turn on (true)."},
		"person":            map[string]any{"type": "string", "description": "search: optional teammate name, email, or user_id (or linked online project name) to filter by; omit for the whole Team. people: the user_id of one person (from directory); without it, people lists the project's Team as the People card shows it (the owner, members, and who is still invited). To give someone only the dashboards, use the dashboard's own Share (Specific people)."},
		"level":             map[string]any{"type": "string", "enum": []string{"works", "none"}, "description": "people: works = invite to the Team, none = remove, or cancel their invite. The change first returns a box (what happens, what stays): show it, ask, then call again with confirm=true."},
		"kind":              map[string]any{"type": "string", "enum": []string{"all", "dashboard", "artifact", "motion"}, "description": "dashboards: which kind to list (default all)."},
		"confirm":           map[string]any{"type": "boolean", "description": "people: show the returned gain/loss preview, ask, then confirm the same change."},
		"item":              map[string]any{"type": "string", "enum": []string{"app", "secret"}, "description": "way_add, way_remove: what to add to or take off the Team."},
		"id":                map[string]any{"type": "string", "description": "way_add: your own app's connection id (from your Vault) or your secret's name; way_remove: the id from way."},
		"replace":           map[string]any{"type": "boolean", "description": "way_add secret: replace the value already on the Team."},
		"into_this_project": map[string]any{"type": "boolean", "description": "accept on this Mac: link the invite to this project instead of making a new one; the Team's shared folders sync into its folder and its existing agents stay Only me."},
		"new_folder":        map[string]any{"type": "boolean", "description": "accept on this Mac: make the Team's project in a new folder, ~/AgentWorks/<Team name>."},
		"project":           map[string]any{"type": "string", "description": "Team project_id returned by status, or \"all\" with action=search to search or catch up across all your Teams in one call; defaults to this project's team."},
		"project_id":        map[string]any{"type": "string", "description": "project_remove: the online project's ID, to take it out of this Team (on the Mac, from server_project_files action=projects). online_schedules: the schedule's online_project_id."},
		"schedule":          map[string]any{"type": "string", "description": "online_schedules: the schedule's id, from the list."},
		"schedule_op":       map[string]any{"type": "string", "enum": []string{"list", "run", "change"}, "description": "online_schedules: list (default), run once now, or change."},
		"cron":              map[string]any{"type": "string", "description": "online_schedules change: when it runs, as a 5-field cron line (with timezone)."},
		"path":              map[string]any{"type": "string"}, "revision": map[string]any{"type": "integer"}, "offset": map[string]any{"type": "integer", "description": "files and recent: where the page starts (next_offset from the previous reply)."}, "left": map[string]any{"type": "integer"}, "right": map[string]any{"type": "integer"}, "winning_revision": map[string]any{"type": "integer"}, "clash_id": map[string]any{"type": "string", "description": "resolve: the clash's id from clashes."},
		"folders": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"folder":  map[string]any{"type": "string", "description": "configure: one folder, the same complete selection as folders=[folder]. accept on this Mac: the absolute folder where the Team lives (one of your projects links it)."}, "people": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"user_id": map[string]any{"type": "string"}}, "required": []string{"user_id"}}},
		"keep": map[string]any{"type": "string", "description": "resolve: current, other or revision:N."}, "content": map[string]any{"type": "string", "description": "save_file: the file's text. resolve: the merged text to save instead of keep. online_schedules change: what it does."}, "base": map[string]any{"type": "string", "description": "Last hash from files; empty for a new file."},
	}, false), "required": []string{"action"}}, func(ctx context.Context, args map[string]any) (string, error) {
		caller := GetUserFromContext(ctx)
		if caller == nil {
			caller = claims
		}
		if caller.UserID != claims.UserID {
			return "", fmt.Errorf("Open Sync in your own project chat to use this team's folder")
		}
		action := externalArg(args, "action")
		if action == "catch_up_buttons" {
			if sharedSender != "" || sourceKey != "" || readOnly && externalArg(args, "button_op") != "" && externalArg(args, "button_op") != "list" {
				return "", fmt.Errorf("Change your Catch up buttons from your own chat")
			}
			return catchUpButtonsTool(ctx, caller.UserID, args)
		}
		writes := action == "resolve" || action == "restore" || action == "save_file" || action == "configure" || action == "leave" || action == "agent_visibility" || action == "agent_rule" || action == "pair" || action == "people" && externalArg(args, "person") != ""
		if writes && readOnly {
			return "", fmt.Errorf("This agent can explain the clash. Ask the owner to allow it to make changes, or resolve it in your own chat")
		}
		manifest, e := readCrewProjectManifests(ctx, crewProfileID, root)
		if e != nil {
			return "", e
		}
		if crewChecklistAction(action) {
			if sourceKey != "" && sharedSender == "" {
				return "", fmt.Errorf("Open Team setups from your own agent")
			}
		}
		project := externalArg(args, "project")
		if project == "" {
			project = manifest.ID
		}
		if strings.EqualFold(project, crewTeamSearchAllProjectID) && action != "search" {
			return "", fmt.Errorf("project=%q is only supported for action=search", project)
		}
		if strings.HasPrefix(action, "work_") && (project == manifest.ID || project == "") {
			off, err := crewWorkTeamOff(ctx, caller.UserID, manifest.ID)
			if err != nil {
				return "", err
			}
			if off {
				if sharedSender != "" || sourceKey != "" {
					return "", fmt.Errorf("This project's Team is off. Read your asks from your own chat")
				}
				key, title, err := crewOwnChatForSession(ctx, caller, manifest.ID, sessionID)
				if err != nil {
					return "", err
				}
				return crewWorkPersonal(ctx, manifest.ID, caller.UserID, crewTeamRegisteredAgent{OwnerID: caller.UserID, ChatKey: key, Name: title}, args)
			}
		}
		// A shared agent or a teammate's ask (sourceKey) acts only on this project's Team: it must not read
		// another Team, or all of the owner's Teams, on behalf of someone who is not in them.
		if (sharedSender != "" || sourceKey != "") && !strings.EqualFold(project, manifest.ID) && !strings.HasPrefix(action, "work_") {
			log.Printf("[TEAM_SYNC] project=%s event=refused action=%s target=%s shared_agent=%t teammate_ask=%t reason=shared_ask_other_team", manifest.ID, action, project, sharedSender != "", sourceKey != "")
			return "", fmt.Errorf("This agent was asked by someone else, so it can use only this project's Team. Open your own chat to look at another Team")
		}
		currentTeamProject := manifest.ID
		var connection *desktopConnection
		if IsLocalMode() {
			b, err := crewroot.ReadSync(manifest.ID)
			if err != nil {
				return "", err
			}
			id := ""
			wanted := externalArg(args, "network")
			machineTeam, machineSignIn := "", desktopConnection{}
			if b == nil && project == manifest.ID && sharedSender == "" && sourceKey == "" {
				if machineTeam, machineSignIn, err = machineProjectTeam(ctx, caller.UserID, manifest.ID, root); err != nil {
					return "", err
				}
			}
			if b != nil && b.Side == "local" && !(action == "search" && wanted != "") {
				id = b.ConnectionID
			} else if machineTeam != "" && !(action == "search" && wanted != "") {
				id, project, currentTeamProject = machineSignIn.ID, machineTeam, machineTeam
			} else {
				connections, err := readDesktopConnections(caller.UserID)
				if err != nil {
					return "", err
				}
				names := []string{}
				for _, c := range connections {
					label := desktopConnectionLabel(c)
					names = append(names, label)
					if len(connections) == 1 || strings.EqualFold(wanted, label) || strings.EqualFold(wanted, c.Name) {
						id = c.ID
					}
				}
				if id == "" {
					return "", fmt.Errorf("Choose your company from Connected servers first. Available: %s", strings.Join(names, ", "))
				}
			}
			c, err := desktopConnectionFor(caller.UserID, id)
			if err != nil {
				return "", err
			}
			connection = &c
			if b != nil && b.Side == "local" {
				currentTeamProject = b.PeerProjectID
			}
			if b != nil && project == manifest.ID {
				project = b.PeerProjectID
			}
		}
		if (strings.HasPrefix(action, "work_") || action == "finding") && project != currentTeamProject {
			return "", fmt.Errorf("Use the work log as your current agent in this project's Team, not another project")
		}
		if crewChecklistAction(action) {
			return api.crewChecklistChat(ctx, caller, connection, manifest.ID, project, sessionID, sharedSender, sourceKey, readOnly, action, args)
		}
		if action == "sync" {
			if sharedSender != "" || sourceKey != "" {
				return "", fmt.Errorf("Check the shared folder from your own chat")
			}
			return api.crewTeamSyncChat(ctx, caller.UserID, connection, project)
		}
		if action == "fork_from" || action == "forks" || strings.HasPrefix(action, "fork_") {
			if sharedSender != "" || sourceKey != "" || readOnly && action != "forks" || project != currentTeamProject {
				return "", fmt.Errorf("Fork from your own chat in this project")
			}
			ownArgs := make(map[string]any, len(args)+1)
			for key, value := range args {
				ownArgs[key] = value
			}
			if action == "fork_send" {
				actor, err := api.crewTeamActivityAgentForSession(ctx, caller, connection, manifest.ID, project, sessionID, "")
				if err != nil {
					return "", err
				}
				if actor.ID == "" {
					return "", fmt.Errorf("Open this agent in the Team's Agents page first")
				}
				ownArgs["agent_key"] = actor.ID
			}
			request, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/", nil)
			return api.crewAgentForkTool(request, caller, manifest.ID, action, ownArgs)
		}
		if action == "way" || action == "way_add" || action == "way_remove" {
			if sharedSender != "" {
				return "", fmt.Errorf("Change the Team from your own chat")
			}
			if readOnly && action != "way" {
				return "", fmt.Errorf("Change the Team's tools from your own chat")
			}
			if connection != nil {
				return api.crewTeamWayRemote(ctx, caller.UserID, *connection, project, action, args)
			}
			return api.crewTeamWayChat(ctx, caller, project, action, args)
		}
		if action == "project_remove" {
			if sharedSender != "" || sourceKey != "" || readOnly {
				return "", fmt.Errorf("Change the Team from your own chat")
			}
			body, _ := json.Marshal(map[string]string{"action": "remove", "project_id": externalArg(args, "project_id")})
			if connection != nil {
				var out json.RawMessage
				if err := crewTeamRemoteJSON(ctx, caller.UserID, *connection, http.MethodPost, "/api/crew-teams/"+url.PathEscape(project)+"/projects", json.RawMessage(body), &out); err != nil {
					return "", err
				}
				return string(out), nil
			}
			r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)).WithContext(context.WithValue(ctx, UserContextKey, caller))
			r = mux.SetURLVars(r, map[string]string{"project": project})
			w := httptest.NewRecorder()
			api.handleCrewTeamProjects(w, r)
			if w.Code >= 300 {
				return "", fmt.Errorf("%s", laptopActionErrorText(w.Body.String()))
			}
			return w.Body.String(), nil
		}
		if action == "configure" || action == "directory" || action == "people" {
			if sharedSender != "" {
				return "", fmt.Errorf("Change the Team from your own chat")
			}
			return api.crewTeamConfigureChat(ctx, caller, connection, manifest.ID, project, action, args)
		}
		op, method := action, http.MethodGet
		q := url.Values{}
		if path := externalArg(args, "path"); path != "" {
			q.Set("path", path)
		}
		for _, key := range []string{"revision", "left", "right"} {
			if _, ok := args[key]; ok {
				q.Set(key, strconv.Itoa(listIntArg(args, key)))
			}
		}
		var body []byte
		if (action == "accept" || action == "decline") && sharedSender != "" {
			return "", fmt.Errorf("Answer a Team invite in your own chat")
		}
		if action == "accept" && IsLocalMode() && connection != nil {
			if readOnly {
				return "", fmt.Errorf("Accept the Team invite in your own chat.")
			}
			// Accepting needs a place (owner, 7 Dec): a new folder, a chosen folder (one of the person's projects links
			// it), or this project (#5277).
			method := http.MethodPost
			input := crewTeamJoinChoice{Folder: externalArg(args, "folder"), New: args["new_folder"] == true}
			if args["into_this_project"] == true {
				input = crewTeamJoinChoice{LocalProject: manifest.ID}
			}
			body, _ := json.Marshal(input)
			req := httptest.NewRequest(method, "/api/desktop-connections/"+url.PathEscape(connection.ID)+"/crew-teams/"+url.PathEscape(project)+"/join", bytes.NewReader(body)).WithContext(context.WithValue(ctx, UserContextKey, caller))
			req = mux.SetURLVars(req, map[string]string{"connection": connection.ID, "project": project})
			w := httptest.NewRecorder()
			api.joinCrewTeamOnMac(w, req)
			if w.Code >= 300 {
				return "", fmt.Errorf("%s", laptopActionErrorText(w.Body.String()))
			}
			return w.Body.String(), nil
		}

		if action == "move_here" {
			// The screen's "Add to this Mac instead", from the person's own chat.
			if sharedSender != "" || sourceKey != "" || readOnly || connection == nil {
				return "", fmt.Errorf("Move a Team's project to this Mac from your own chat in the AgentWorks app on it")
			}
			r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.WithValue(ctx, UserContextKey, caller))
			r = mux.SetURLVars(r, map[string]string{"connection": connection.ID, "project": project})
			w := httptest.NewRecorder()
			api.addCrewTeamBackToMac(w, r)
			if w.Code >= 300 {
				return "", fmt.Errorf("%s", laptopActionErrorText(w.Body.String()))
			}
			return w.Body.String(), nil
		}

		// Imported/forked chats may already exist before their first resolve call,
		// so an explicit agent-management request reconciles the current local roster.
		if connection != nil && (action == "agents" || action == "agent_visibility" || action == "agent_rule") {
			api.refreshMacSharedPurposes(ctx, manifest.ID)
		}
		var digestScheduledRun bool
		switch action {
		case "work_brief", "work_answer":
			actor, err := api.crewTeamActivityAgentForSession(ctx, caller, connection, manifest.ID, project, sessionID, sourceKey)
			if err != nil {
				return "", err
			}
			op = "work"
			if action == "work_brief" {
				q.Set("op", action)
				q.Set("agent_id", actor.ID)
				q.Set("chat_key", actor.ChatKey)
				q.Set("agent", actor.Name)
				if sourceKey != "" {
					q.Set("shared_ask", "1")
				}
				break
			}
			method = http.MethodPost
			in := crewWorkInputFromArgs(args)
			in.Op = action
			body, _ = json.Marshal(struct {
				crewWorkInput
				AgentID   string `json:"agent_id"`
				ChatKey   string `json:"chat_key"`
				Agent     string `json:"agent"`
				SharedAsk bool   `json:"shared_ask"`
			}{in, actor.ID, actor.ChatKey, actor.Name, sourceKey != ""})
		case "finding":
			// Only a schedule's own turn; the schedule name comes from the server's record of that turn, never from the model.
			name, err := crewScheduleTurnName(sessionID, manifest.ID, caller.UserID)
			if err != nil {
				return "", err
			}
			actor, err := api.crewTeamActivityAgentForSession(ctx, caller, connection, manifest.ID, project, sessionID, sourceKey)
			if err != nil {
				return "", err
			}
			if connection == nil {
				if _, err := writeCrewTeamActivityPostAs(ctx, project, caller.UserID, actor, "finding", externalArg(args, "line"), "", name); err != nil {
					return "", fmt.Errorf("Could not save activity. Use one short line from your own agent in this project.")
				}
				if !actor.InTeam {
					return "Saved. Only you see it, because this agent isn't shared with the team.", nil
				}
				return "Posted to the Team as a finding from " + name + ".", nil
			}
			// A Mac Crew's Team is on the server: the Mac posts through the same route with its pair header.
			op, method = "activity-posts", http.MethodPost
			body, _ = json.Marshal(map[string]any{"kind": "finding", "agent_id": actor.ID, "chat_key": actor.ChatKey, "agent": actor.Name, "shared_ask": sourceKey != "", "line": externalArg(args, "line"), "schedule": name})
		case "status":
			op = ""
		case "search":
			op = "search"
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
			} else if tz := crewTeamSearchLocalTimezone(); tz != "" && !strings.EqualFold(tz, "Local") {
				q.Set("timezone", tz)
			}
		case "overview":
			op = "overview" // the Team › Overview page, the same data (crew_team_overview.go)
			if period := externalArg(args, "period"); period != "" {
				q.Set("period", period)
			}
		case "catch_up":
			op = "catch-up" // server-owned Catch me up (#5143): reads digests first, then new Whole-chat turns, queues writer, returns summary/progress
			method = http.MethodPost
			body = catchUpRequestBodyFromArgs(args)
		case "ask_team":
			op = "ask-team" // server-owned Ask the team (#5143): digests/decisions/memory first, then Whole-chat turns only if needed
			method = http.MethodPost
			askReq := map[string]any{"action": "ask", "compact": true}
			if b, ok := args["cancel"].(bool); ok && b {
				askReq["action"] = "cancel"
			}
			if qText := externalArg(args, "question"); qText != "" {
				askReq["question"] = qText
			}
			if w := externalArg(args, "writer"); w != "" {
				askReq["writer"] = w
			}
			body, _ = json.Marshal(askReq)
		case "digest":
			digestOp := strings.ToLower(strings.TrimSpace(externalArg(args, "digest_op")))
			if digestOp == "run" || digestOp == "cancel" {
				op, method = "digest/run", http.MethodPost
				payload := map[string]any{"action": digestOp}
				if digestOp == "run" {
					if _, serr := crewScheduleTurnName(sessionID, manifest.ID, caller.UserID); serr == nil {
						digestScheduledRun = true
						payload["scheduled"] = true
						if IsLocalMode() {
							payload["schedule_mode"] = "mac"
						} else {
							payload["schedule_mode"] = "online"
						}
					}
				}
				body, _ = json.Marshal(payload)
			} else if digestOp == "settings" {
				if sharedSender != "" || readOnly {
					return "", fmt.Errorf("Change the Daily digest from your own chat")
				}
				op, method = "digest/config", http.MethodPut
				settings := map[string]any{}
				if on, ok := args["on"].(bool); ok {
					settings["enabled"] = on
				}
				for _, key := range []string{"cadence", "time", "timezone", "where"} {
					if v := externalArg(args, key); v != "" {
						settings[key] = v
					}
				}
				body, _ = json.Marshal(settings)
			} else {
				op = "digest"
				if d := externalArg(args, "date"); d != "" {
					q.Set("date", d)
				}
			}
		case "online_schedules":
			// Team › Always-on agents' schedules, the same routes (#6979).
			if sharedSender != "" || sourceKey != "" {
				return "", fmt.Errorf("Look at the online schedules from your own chat")
			}
			var err error
			if op, method, body, err = teamOnlineScheduleCall(args); err != nil {
				return "", err
			}
			if readOnly && method != http.MethodGet {
				return "", fmt.Errorf("Change the online schedules from your own chat")
			}
		case "dashboards":
			op = "dashboards-tab" // the Share page's Dashboards tab, the same lines (crew_dashboards_tab.go)
			if kind := externalArg(args, "kind"); kind != "" {
				q.Set("kind", kind)
			}
		case "agents":
			op = "tab" // the Team tab's rows, each agent with its key (crewTeamOwnAgent also takes its name)
		case "recent":
			op = "events"
		case "read_revision":
			op = "history"
		case "read_file":
			op = "file"
		case "save_file":
			op = "file"
			method = http.MethodPut
			body = []byte(externalArg(args, "content"))
			q.Set("base", externalArg(args, "base"))
		case "resolve", "restore":
			op = "resolve"
			method = http.MethodPost
			keep := externalArg(args, "keep")
			if action == "restore" {
				keep = "revision:" + strconv.Itoa(listIntArg(args, "revision"))
			}
			clash := listIntArg(args, "winning_revision")
			if id, err := strconv.Atoi(externalArg(args, "clash_id")); err == nil && id > 0 {
				clash = id
			}
			resolution := map[string]any{"path": externalArg(args, "path"), "keep": keep, "winning_revision": clash, "transfer_id": newCrewTeamTransfer()}
			if content, ok := args["content"].(string); ok && action == "resolve" {
				resolution["content"] = content
			}
			body, _ = json.Marshal(resolution)
		case "leave", "agent_visibility":
			if sharedSender != "" {
				return "", fmt.Errorf("Change your Team access in your own chat")
			}
			op = strings.ReplaceAll(action, "_", "-")
			method = http.MethodPost
			body, _ = json.Marshal(map[string]any{"agent_key": externalArg(args, "agent_key"), "in_team": args["in_team"]})
		case "agent_rule":
			if sharedSender != "" {
				return "", fmt.Errorf("Change your agent's rule in your own chat")
			}
			op, method = "agent-rule", http.MethodPost
			rule := map[string]any{"agent_key": externalArg(args, "agent_key")}
			for _, key := range []string{"in_team", "share", "chat_level", "keep_chat_private", "when_others_ask", "purpose"} {
				if value, ok := args[key]; ok {
					rule[key] = value
				}
			}
			body, _ = json.Marshal(rule)
		case "pair":
			if sharedSender != "" {
				return "", fmt.Errorf("Start or stop Pair from your own chat")
			}
			op, method = "pair", http.MethodPost
			pairReq := map[string]any{
				"agent_key": externalArg(args, "agent_key"),
				"action":    firstNonEmptyTrimmed(externalArg(args, "pair_action"), "start"),
			}
			if scope := externalArg(args, "audience"); scope != "" {
				pairReq["scope"] = scope
			}
			if people, ok := args["chosen_people"]; ok {
				pairReq["people"] = people
			}
			body, _ = json.Marshal(pairReq)
		case "accept", "decline":
			op = "invite"
			method = http.MethodPost
			body, _ = json.Marshal(map[string]bool{"accept": action == "accept"})
		case "clashes":
			q.Set("with_text", "1")
		case "files", "compare":
		default:
			return "", fmt.Errorf("Choose a Sync action listed by this tool")
		}
		route := "/api/crew-teams/" + url.PathEscape(project)
		if op != "" {
			route += "/" + op
		}
		if action == "status" && sharedSender == "" && externalArg(args, "project") == "" {
			route = "/api/crew-teams"
		}
		if op != "" && op != "invite" && op != "tab" && op != "activity-posts" && op != "work" && op != "pair" && op != "search" {
			var team crewTeam
			if connection != nil {
				if err := crewTeamRemoteJSON(ctx, caller.UserID, *connection, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, &team); err != nil {
					return "", err
				}
			} else {
				var err error
				team, err = readCrewTeam(project)
				if err != nil {
					return "", err
				}
			}
			q.Set("folder_id", team.Folder.ID)
		}
		if len(q) > 0 {
			route += "?" + q.Encode()
		}
		r := httptest.NewRequest(method, route, bytes.NewReader(body)).WithContext(context.WithValue(ctx, UserContextKey, caller))
		r.Header.Set("X-Team-Transfer", newCrewTeamTransfer())
		// A clash carries both versions (up to 2 MiB each); other replies stay within 1 MiB.
		limit := 1 << 20
		if action == "clashes" {
			limit = 5 << 20
		}
		readLimit := limit
		if action == "files" {
			readLimit = 32 << 20 // the listing is paged below
		}
		var data []byte
		if connection != nil {
			req, err := http.NewRequestWithContext(ctx, method, connection.Server+route, bytes.NewReader(body))
			if err != nil {
				return "", err
			}
			req.Header = r.Header.Clone()
			req.Header.Set("Content-Type", "application/json")
			setCrewMacPair(req.Header, caller.UserID, *connection, route)
			res, err := desktopServerDo(desktopHTTPClient(), caller.UserID, *connection, req)
			if err != nil {
				return "", fmt.Errorf("Your company's server is offline. Local files stay on this Mac; try Sync when connected")
			}
			defer res.Body.Close()
			data, err = io.ReadAll(io.LimitReader(res.Body, int64(readLimit)+1))
			if err != nil {
				return "", err
			}
			if len(data) > readLimit {
				return "", fmt.Errorf("This is too large for chat. Open it in the team's Files panel")
			}
			if res.StatusCode >= 300 {
				return "", fmt.Errorf("%s", laptopActionErrorText(string(data)))
			}
			if action == "digest" && op == "digest/config" {
				var saved crewTeamDigestConfig
				if json.Unmarshal(data, &saved) == nil {
					if _, serr := api.syncLocalMacCrewTeamDigestSchedule(ctx, caller.UserID, manifest.ID, project, firstNonEmptyTrimmed(manifest.Title, manifest.ID), saved); serr != nil {
						return "", serr
					}
				}
			}
			// On a Mac, agent_rule with purpose must also update the local tab's saved identity and shared roster,
			// otherwise the next discovery/agents call overwrites the server's team.json with the old Mac purpose (#4866).
			if action == "agent_rule" {
				if _, hasPurpose := args["purpose"].(string); hasPurpose {
					var saved struct {
						Purpose string `json:"purpose"`
						Tab     string `json:"tab"`
					}
					if json.Unmarshal(data, &saved) == nil && saved.Tab != "" {
						macCtx := context.WithValue(ctx, UserContextKey, caller)
						if tabs, main, err := api.macCrewAgents(macCtx, caller, manifest.ID); err == nil {
							localKey := ""
							if saved.Tab == macDefaultTab {
								localKey = main.ConversationKey
							} else {
								for _, tab := range tabs {
									if _, id, ok := strings.Cut(tab.ConversationKey, codeChatSideMarker); ok && id == saved.Tab {
										localKey = tab.ConversationKey
										break
									}
								}
							}
							if localKey != "" {
								if _, err := defaultProductConversationRegistryStore().setAgentIdentity(macCtx, caller.UserID, crewProfileID, localKey, nil, &saved.Purpose, "team agent_rule"); err == nil {
									api.refreshMacSharedPurposes(macCtx, manifest.ID)
								}
							}
						}
					}
				}
			}
		} else {
			if route == "/api/crew-teams" {
				project = ""
			}
			r = mux.SetURLVars(r, map[string]string{"project": project, "op": op})
			w := httptest.NewRecorder()
			switch op {
			case "leave", "agent-visibility", "agent-rule":
				api.handleCrewTeamMemberAction(w, r)
			case "pair":
				api.handleCrewTeamPair(w, r)
			case "", "invite":
				api.handleCrewTeam(w, r)
			case "activity-posts":
				api.handleCrewTeamActivityPosts(w, r)
			case "work":
				api.handleCrewWorkLog(w, r)
			case "tab":
				api.handleCrewTeamTab(w, r)
			case "overview":
				api.handleCrewTeamOverview(w, r)
			case "search":
				api.handleCrewTeamSearch(w, r)
			case "catch-up":
				api.handleCrewTeamCatchUp(w, r)
			case "ask-team":
				api.handleCrewTeamAskTeam(w, r)
			case "digest":
				api.handleCrewTeamDigest(w, r)
			case "digest/run":
				api.handleCrewTeamDigestRun(w, r)
			case "digest/config":
				api.handleCrewTeamDigestConfig(w, r)
			case "dashboards-tab":
				api.handleCrewTeamDashboardsTab(w, r)
			case "file", "files":
				api.handleCrewTeamFiles(w, r)
			default:
				if action == "online_schedules" {
					api.serveTeamOnlineSchedules(w, r, project, op)
					break
				}
				api.handleCrewTeamHistory(w, r)
			}
			if w.Code >= 300 {
				return "", fmt.Errorf("%s", laptopActionErrorText(w.Body.String()))
			}
			data = w.Body.Bytes()
			// An online project's own chat also learns which Teams the project is in (#3664), to leave one with
			// project_remove (project = that Team, project_id = this project).
			if route == "/api/crew-teams" {
				if in := crewProjectInTeams(manifest.ID, caller.UserID); len(in) > 0 {
					var reply map[string]any
					if json.Unmarshal(data, &reply) == nil && reply != nil {
						reply["this_project_in_teams"] = map[string]any{"project_id": manifest.ID, "teams": in}
						data, _ = json.Marshal(reply)
					}
				}
			}
		}
		if action == "digest" && digestScheduledRun && IsLocalMode() {
			var resp struct {
				ScheduledSkipped    bool   `json:"scheduled_skipped"`
				ScheduledSkipReason string `json:"scheduled_skip_reason"`
			}
			if json.Unmarshal(data, &resp) == nil && resp.ScheduledSkipped {
				// Turn this Mac's local digest schedule off only when it is stale (#6020): the digest is paused, moved
				// to another place, or now runs on another member's Mac. A run that collided with one already running
				// keeps the schedule (review of ec2c32943a).
				stale := crewTeamDigestSkipMeansStaleSchedule(resp.ScheduledSkipReason)
				log.Printf("[TEAM_DIGEST] project=%s local_project=%s event=mac_schedule_auto_disable disabled=%t reason=%s", project, manifest.ID, stale, firstNonEmptyTrimmed(resp.ScheduledSkipReason, "unknown"))
				if stale {
					_, _ = api.syncLocalMacCrewTeamDigestSchedule(ctx, caller.UserID, manifest.ID, project, firstNonEmptyTrimmed(manifest.Title, manifest.ID), crewTeamDigestConfig{Enabled: false, ScheduleMode: "online"})
				}
			}
		}
		if action == "finding" {
			var post crewTeamActivityPost
			if json.Unmarshal(data, &post) == nil && post.Private {
				return "Saved. Only you see it, because this agent isn't shared with the team.", nil
			}
		}
		if action == "files" {
			var err error
			if data, err = crewTeamFilesPage(data, q.Get("path"), listIntArg(args, "offset")); err != nil {
				return "", err
			}
		}
		switch action {
		case "agents":
			data = crewTeamChatAgents(data)
		case "recent":
			data = crewTeamChatRecent(data, listIntArg(args, "offset"))
		}
		if len(data) > limit {
			return "", fmt.Errorf("This file is too large for chat. Open it in the team's Files panel")
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return "", fmt.Errorf("This is a binary file. Download it from the team's Files panel")
		}
		if len(data) == 0 {
			return "This revision has no file at that path.", nil
		}
		return strings.TrimSpace(string(data)), nil
	}, 2*time.Minute, "workspace_advanced")
}

func (api *StreamingAPI) crewTeamConfigureChat(ctx context.Context, caller *UserClaims, connection *desktopConnection, localProject, project, action string, args map[string]any) (string, error) {
	request := func(method, op string, body []byte) *http.Request {
		r := httptest.NewRequest(method, "/", bytes.NewReader(body)).WithContext(context.WithValue(ctx, UserContextKey, caller))
		return mux.SetURLVars(r, map[string]string{"project": project, "op": op})
	}
	result := func(w *httptest.ResponseRecorder) (string, error) {
		if w.Code >= 300 {
			return "", fmt.Errorf("%s", laptopActionErrorText(w.Body.String()))
		}
		return w.Body.String(), nil
	}
	if action == "people" {
		// The People list, or one person invited or removed (the confirm flow is the server's).
		route, method, body := "/api/crew-teams/"+url.PathEscape(project)+"/people", http.MethodGet, []byte(nil)
		if externalArg(args, "person") != "" {
			method = http.MethodPost
			in := map[string]any{"person": externalArg(args, "person"), "level": externalArg(args, "level")}
			for _, key := range []string{"confirm"} {
				if value, ok := args[key]; ok {
					in[key] = value
				}
			}
			body, _ = json.Marshal(in)
		}
		if connection != nil {
			var out json.RawMessage
			var payload any
			if body != nil {
				payload = json.RawMessage(body)
			}
			if err := crewTeamRemoteJSON(ctx, caller.UserID, *connection, method, route, payload, &out); err != nil {
				return "", err
			}
			return string(out), nil
		}
		w := httptest.NewRecorder()
		api.handleCrewTeamPeople(w, request(method, "", body))
		return result(w)
	}
	if action == "directory" {
		if connection != nil {
			var out json.RawMessage
			if err := crewTeamRemoteJSON(ctx, caller.UserID, *connection, http.MethodGet, "/api/users/directory", nil, &out); err != nil {
				return "", err
			}
			return string(out), nil
		}
		w := httptest.NewRecorder()
		api.handleUserDirectory(w, request(http.MethodGet, "", nil))
		return result(w)
	}
	var team crewTeam
	if connection != nil {
		if err := crewTeamRemoteJSON(ctx, caller.UserID, *connection, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, &team); err != nil {
			return "", err
		}
	} else {
		w := httptest.NewRecorder()
		api.handleCrewTeam(w, request(http.MethodGet, "", nil))
		if w.Code >= 300 {
			return result(w)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &team); err != nil {
			return "", err
		}
	}
	if people, ok := args["people"]; ok {
		raw, err := json.Marshal(people)
		if err != nil {
			return "", err
		}
		if err = json.Unmarshal(raw, &team.People); err != nil {
			return "", fmt.Errorf("choose people from the directory by user_id")
		}
	}
	// Match the screen's complete folder selection. The shared save handler
	// lets members add folders, but only the owner may remove an existing one.
	if folder, ok := args["folder"].(string); ok {
		args["folders"] = []any{folder}
	}
	if on, ok := args["on"].(bool); ok {
		team.On = on
	}
	if value, provided := args["folders"]; provided {
		list, ok := value.([]any)
		if !ok || len(list) == 0 {
			return "", fmt.Errorf("Choose at least one folder, such as folders=[\"team\"].")
		}
		folders := make([]string, 0, len(list))
		for _, item := range list {
			folder, ok := item.(string)
			if !ok {
				return "", fmt.Errorf("Choose folder names inside this project.")
			}
			folders = append(folders, folder)
		}
		team.Folder = crewTeamFolder{Folders: folders}
	}
	raw, _ := json.Marshal(team)
	w := httptest.NewRecorder()
	r := request(http.MethodPut, "", raw)
	// The owner's own Mac goes through its Crew (folder checks, then it applies the record); anyone else's caller
	// changes the server's record directly, with the same server checks.
	if b, _ := crewroot.ReadSync(localProject); connection != nil && b != nil && b.Side == "local" && b.ConnectionID == connection.ID && b.PeerProjectID == project && readCrewTeamState(localProject).MemberOf == "" {
		r = mux.SetURLVars(r, map[string]string{"project": localProject, "connection": connection.ID})
		api.runDesktopCrewTeam(w, r)
	} else if connection != nil {
		var saved json.RawMessage
		if err := crewTeamRemoteJSON(ctx, caller.UserID, *connection, http.MethodPut, "/api/crew-teams/"+url.PathEscape(project), team, &saved); err != nil {
			return "", err
		}
		return string(saved), nil
	} else {
		api.handleCrewTeam(w, r)
	}
	return result(w)
}

// crewTeamFilesPageSize is how many entries one team_sync files call returns.
const crewTeamFilesPageSize = 200

// crewTeamFilesPage cuts the shared folder's listing to one page (offset, crewTeamFilesPageSize entries) with a
// plain note and next_offset, so large shared folders can still be listed from chat. path narrows it to one folder (or file).
func crewTeamFilesPage(data []byte, path string, offset int) ([]byte, error) {
	var list map[string]json.RawMessage
	if json.Unmarshal(data, &list) != nil {
		return data, nil
	}
	var files []map[string]any
	if json.Unmarshal(list["files"], &files) != nil {
		return data, nil
	}
	if path = strings.Trim(path, "/"); path != "" && path != "." {
		files = slices.DeleteFunc(files, func(f map[string]any) bool {
			name, _ := f["path"].(string)
			return name != path && !strings.HasPrefix(name, path+"/")
		})
	}
	offset = min(max(offset, 0), len(files))
	end := min(offset+crewTeamFilesPageSize, len(files))
	list["files"], _ = json.Marshal(files[offset:end])
	list["total"], _ = json.Marshal(len(files))
	if end < len(files) {
		list["next_offset"], _ = json.Marshal(end)
		list["note"], _ = json.Marshal(fmt.Sprintf("Showing %d-%d of %d files. Call files again with offset=%d for the next page, or give path=<folder> to list one folder.", offset+1, end, len(files), end))
	}
	return json.Marshal(list)
}

// crewTeamSyncChat is the Team panel's Shared files line from chat: this Mac's own copy in a Mac chat (its sync client's
// state), else the server's line for the caller, then the latest change by anyone.
func (api *StreamingAPI) crewTeamSyncChat(ctx context.Context, owner string, connection *desktopConnection, project string) (string, error) {
	var tab crewTeamTabReply
	var line, last string
	var problem, attention bool
	if connection != nil {
		var t crewTeam
		if err := crewTeamRemoteJSON(ctx, owner, *connection, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project), nil, &t); err != nil {
			return "", fmt.Errorf("Your company's server is offline. Local files stay on this Mac; ask again when connected")
		}
		if !t.FolderAccess {
			return "", fmt.Errorf("You can't change this Team's shared folder, so it doesn't sync to this Mac. Ask the owner if you need it")
		}
		dir, err := crewTeamLocalDir(owner, *connection, project, t.Folder.ID)
		if err != nil {
			return "", err
		}
		b, err := readCrewTeamLocal(dir)
		if err != nil {
			return "This Mac hasn't made its copy of the shared folder yet. Open the Team in the app once to start it.", nil
		}
		line, problem, attention, _ = crewTeamMacCopyLine(ctx, owner, *connection, project, t, dir, b, true)
		if crewTeamRemoteJSON(ctx, owner, *connection, http.MethodGet, "/api/crew-teams/"+url.PathEscape(project)+"/tab", nil, &tab) == nil && tab.Sync != nil {
			last = tab.Sync.Last
		}
	} else {
		t, err := readCrewTeam(project)
		if err != nil {
			return "", fmt.Errorf("Choose one of your teams from status")
		}
		s := crewTeamTabSyncFor(t, owner)
		if s == nil {
			return "", fmt.Errorf("Only people who can change this Team's shared folder see its sync. Ask the owner if you need it")
		}
		line, problem, attention, last = s.Line, s.Problem, s.Attention, s.Last
	}
	out := "Shared files: " + line
	switch {
	case problem:
		out += "\nSync has stopped; open Team › Files to fix it."
	case attention:
		out += "\nSomething needs a look; open Team › Files for details."
	}
	if last != "" {
		out += "\n" + last
	}
	return out, nil
}
