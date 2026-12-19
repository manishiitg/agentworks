package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/manishiitg/coding-agent-loop/workspace/dashboards"
)

var dashboardActions = map[string]string{"manage_artifact_share": "artifact_share", "link_dashboard_app": "link_app", "publish_dashboard_online": "publish_online", "upload_dashboard_asset": "upload", "get_dashboard_catalog": "catalog", "export_dashboard_motion": "export_motion", "list_dashboard_videos": "videos", "list_artifact_comments": "comments", "answer_artifact_comment": "answer_comment", "export_dashboard_static": "export_static", "share_dashboard_with_team": dashboardTeamAction, "list_dashboards": "list", "get_dashboard": "get", "create_dashboard": "create", "update_dashboard": "update", "validate_dashboard": "validate", "preview_dashboard": "preview", "delete_dashboard": "delete", "undelete_dashboard": "undelete", "restore_dashboard": "restore", "get_dashboard_link": "link", "get_report_link": "link", "get_dashboard_share": "share_status", "share_dashboard": "share"}

func isDashboardTool(name string) bool { return dashboardActions[name] != "" }
func dashboardToolDefinitions(add func(string, string, bool, bool, map[string]any, ...string)) {
	add("get_dashboard_catalog", "Read the managed React TSX authoring contract, supported runtime imports, starter source, shared shadcn component props and Recharts imports. Use before authoring. Two formats: TSX (index.tsx) for live dashboards with data, buttons and functions; HTML (index.html) for a quick shareable page such as a decision, a report or a file view. JSON dashboards are not supported. Data, Ask, functions and sharing use the existing project contracts.", false, false, map[string]any{})
	for _, name := range []string{"upload_dashboard_asset", "list_dashboards", "get_dashboard", "create_dashboard", "update_dashboard", "validate_dashboard", "preview_dashboard", "restore_dashboard", "delete_dashboard", "undelete_dashboard", "get_dashboard_link"} {
		action := dashboardActions[name]
		props := map[string]any{
			"workflow_id":  externalString("Workflow or Flow ID from workflow action=list or the dashboard list. Pass one of workflow_id, crew_id or workspace."),
			"crew_id":      externalString("Project ID from workspace action=list or the dashboard list."),
			"workspace":    externalString("Project root from the dashboard list; needed only for an owned project."),
			"workspace_id": externalString("Stable work:<id> from workspace list/get. Pass exactly one project selector."),
		}
		required := []string{}
		if action == "upload" {
			props["file_name"] = externalString("Original reference file name. Stored by the existing project attachment handler; does not overwrite files.")
			props["content_base64"] = externalString("Base64 file bytes. Existing project attachment limits apply: 10 MiB for Builders and 5 MiB for shared users.")
			required = []string{"file_name", "content_base64"}
		}
		if action == "list" {
			props["include_page_look"] = map[string]any{"type": "boolean", "description": "Only true when the person asks for brand or app styling."}
			props["limit"] = externalInteger(1, 200)
			props["shared_with_me"] = map[string]any{"type": "boolean", "description": "true lists only dashboards other people shared with you."}
			props["offset"] = externalInteger(0, 10000)
			required = nil
			props["workspace"] = externalString("Optional project root. Omit (and workflow_id/crew_id) to discover dashboards across accessible projects.")
		}
		if action != "list" {
			props["document_path"] = externalString("HTML page path from the dashboard list, for get/validate/preview/link.")
			props["dashboard_id"] = externalString("Dashboard slug returned by the dashboard list, or the new slug when creating one.")
			if action == "create" || action == "update" || action == "restore" || action == "delete" || action == "undelete" {
				required = append(required, "dashboard_id")
			}
		}
		if action == "create" || action == "update" {
			props["title"] = externalString("Page title (at most 200 characters): the browser tab and link previews show it.")
			props["description"] = externalString("Required (create, and any update of a page without one): one sentence on what the page is for (at most 300 characters); shown on the Artifacts list, Apps cards and link previews. Omitted on update keeps it.")
			props["image"] = externalString("Required for an App (artifact=false), optional for an Artifact: the page's cover picture, the path of a PNG, JPEG, WebP, GIF or SVG file in files or a data:image URL (at most 2 MB, ideally 1200×630, the important part in the middle 630×630: chat apps crop to it). App cards and public link previews show it; chat apps show no SVG, so one is drawn to PNG when the page is shared publicly. Omitted on update keeps it.")
			props["icon"] = externalString("Required: the page's icon in the browser tab, lists and left menu: one emoji (like 📊), or the path of an SVG/PNG file in files (at most 32 KB). Omitted on update keeps it.")
			props["artifact"] = map[string]any{"type": "boolean", "description": "true lists this page under Artifacts: a finished page made in a chat to show or share one idea (a proposal, comparison, plan or mock-up), HTML with its CSS, images and fonts only: no TSX, scripts, report.query/run or loadData (the server refuses them; use a dashboard for data). Defaults to false on create; omitted on update preserves it."}
			props["files"] = map[string]any{"type": "object", "maxProperties": 100, "additionalProperties": map[string]any{"type": "string"}, "description": "File contents by dashboard-relative path. Binary images/fonts use matching base64 data URLs. index.tsx is the React dashboard source; default-export a component and optionally export async loadData(report). Relative TSX/TS/JS/JSON/CSS imports are bundled by the server; see dashboard action=catalog for runtime modules. The server generates index.html/dashboard-app.js/dashboard-app.css. Use shared shadcn components from @agentworks/dashboard and charts from recharts. index.html alone makes a quick shareable HTML page (a decision, a report or a file view). JSON dashboards are not supported. Assets may be HTML/TSX/TS/CSS/JS/JSON/SVG/text/CSV, Python/JS scripts go under scripts/. Use {{dashboard_assets}} and {{dashboard_scripts}} in source to address this exact revision."}
			if action == "create" {
				required = append(required, "title", "files")
			} else {
				props["remove"] = map[string]any{"type": "array", "maxItems": 100, "items": externalString("File to remove.")}
				props["edits"] = map[string]any{"type": "array", "maxItems": 100, "description": "Small changes to a page already saved, instead of sending the whole file in files: each replaces find, which must be in the file exactly once, with replace.", "items": map[string]any{
					"type": "object", "additionalProperties": false, "required": []any{"find", "replace"}, "properties": map[string]any{
						"file":    externalString("File to change; index.html when left out."),
						"find":    externalString("Exact text in the file now, with enough around it to be the only match."),
						"replace": externalString("Text to put in its place."),
					}}}
			}
		}
		if dashboardMutation(action) && action != "create" && action != "delete" && action != "undelete" {
			props["expected_revision"] = externalString("Current revision from reading the dashboard; stale edits are refused.")
			required = append(required, "expected_revision")
		}
		if action == "restore" || action == "get" || action == "validate" || action == "preview" {
			props["revision"] = externalString("Exact immutable revision from the dashboard's history. Omit for the current dashboard.")
			if action == "restore" {
				required = append(required, "revision")
			}
		}
		if action == "preview" {
			props["theme"] = map[string]any{"type": "string", "enum": []any{"light", "dark", "both"}}
			props["width"] = map[string]any{"type": "string", "enum": []any{"mobile", "tablet", "desktop", "all"}}
		}
		descriptions := map[string]string{
			"undelete": "Bring back a dashboard or Artifact deleted from this project, as it was (the Artifacts page's Undo). Public and short links made before the delete stay off.",
			"delete":   "Delete this app definition and disable its public and short links. Keeps its files, run history and project functions. The person asking in chat is approval; no second confirmation is needed.",
			"upload":   "Upload an attachment to a project using the same route and limits as its chat. The server selects the caller’s upload area. Requires current project access and crews:run or crews:write. Returns a saved path for chat/functions; never edits dashboard source.",
			"list":     "Discover accessible apps and artifacts, with project identities, document paths and authenticated live URLs. Only managed definitions are listed.",
			"get":      "Read an app bundle and revision, or an earlier revision from its history.",
			"create":   "Create a managed React TSX app (including a dashboard) from index.tsx (dashboard action=catalog). It is live at once: there is no draft or publish step. The server compiles and hosts it in Apps. TSX is for live apps with data, buttons and functions; HTML (index.html) is for a quick shareable page. JSON dashboards are not supported. The reply's check lists problems to fix with update. Does not select new data sources. Uses existing workflow/Flow/project authoring consent and current project edit access.",
			"update":   "Update supplied files/title and optionally remove files, preserving omitted files; edits changes a few words without resending a file. Creates an immutable revision that everyone who opens the dashboard sees at once; the reply's check lists problems to fix.",
			"validate": "Validate the exact app revision with the same HTML, SQL schema and referenced-file checks as the app Builder.",
			"preview":  "Render the exact app revision with the app's real browser runtime; returns state, data/script errors and screenshots. Requires project edit rights, dashboards:read and runs:execute (live scripts may use your allowed selected sources).",
			"restore":  "Go back to an earlier revision from the dashboard's history (validated first), using the current revision as a concurrency check.",
			"link":     "Return the current link to an app or Artifact: the Team's when the Team can open it, else why not. Call it each time a link is asked for; never reuse an earlier one. Recipients need current project access; URLs grant no access and contain no credential.",
		}
		add(name, descriptions[action], dashboardMutation(action), false, props, required...)
	}
	add("export_dashboard_static", "Export the same dashboard and current authorized data as a portable static site for Surge, Vercel, Netlify, Cloudflare Pages, GitHub Pages or any file host. Packages the platform React/CSS runtime and captures real report data calls; no SQL extraction, npm app, database or login token is shipped. Returns a folder under publish/exports to deploy in full. Use on every Publish pass to refresh the snapshot. Builder only; existing authoring, dashboards:read, runs:execute and folder grants apply. Ask/functions lead back to the authenticated live dashboard. This exports files only; it does not change sharing or deploy to a host.", true, false, map[string]any{
		"workflow_id":    externalString("Goal or Flow ID. Pass exactly one project selector."),
		"crew_id":        externalString("Project ID."),
		"workspace":      externalString("Existing project root."),
		"dashboard_id":   externalString("Dashboard slug. May be omitted when the project has one dashboard."),
		"revision":       externalString("Exact revision from the dashboard's history. Omit for the current dashboard."),
		"theme":          map[string]any{"type": "string", "enum": []any{"dark", "light"}},
		"viewport_width": externalInteger(320, 3840),
	})
	add("export_dashboard_motion", "Export a dashboard as an MP4 with its layout, selected theme and frozen data. Native dashboard motion is seeked through its final state; a page without a shared motion clock exports as a still video with a note. A separate explainer is optional via composition_path. Use a unique submission_id to start; retrying returns the original snapshot. Poll with export_id. Builder only; existing authoring and runs:execute consent. Returns the saved video path under db/assets for playback/download. Never runs on page load.", true, false, map[string]any{
		"workflow_id":      externalString("Workflow or Flow ID. Pass exactly one of workflow_id, crew_id or workspace."),
		"crew_id":          externalString("Project ID."),
		"workspace":        externalString("Project root, for an owned project."),
		"export_id":        externalString("Export ID from an earlier call; pass to check its progress/result without starting another export."),
		"submission_id":    externalString("Stable unique request name for a new export (max 128 characters); reuse only to retry the same composition."),
		"composition_path": externalString("Folder under motion/ with a standalone HyperFrames index.html, local assets and snapshot.json containing as_of, source and data."),
		"source_mode":      map[string]any{"type": "string", "enum": []any{"dashboard", "composition"}, "description": "dashboard is the default; composition explicitly exports a separately authored video. Passing composition_path also selects the separate video for compatibility."},
		"dashboard_id":     externalString("Dashboard slug to export. May be omitted when the project has one dashboard."),
		"revision":         externalString("Exact revision; defaults to the current dashboard. Retries retain the original snapshot."),
		"theme":            map[string]any{"type": "string", "enum": []any{"dark", "light"}, "description": "Theme to capture; pass the person's selected dashboard theme. Defaults to dark."},
		"viewport_width":   externalInteger(320, 3840),
		"viewport_height":  externalInteger(180, 3840),
		"duration_s":       map[string]any{"type": "number", "minimum": 0, "maximum": 600, "description": "Playback seconds. Omit to use the dashboard clock's duration, or one second for a still page."},
		"fps":              externalInteger(1, 60),
	})
	add("list_dashboard_videos", "List a motion dashboard's exported videos, newest first: who made each, when, length, theme and its saved video and last-frame picture paths, plus your own exports still running or failed. Everyone who can open the dashboard sees its finished videos; can_export says whether you may start one with export_dashboard_motion.", false, false, map[string]any{
		"workflow_id":  externalString("Workflow or Flow ID. Pass exactly one of workflow_id, crew_id or workspace."),
		"crew_id":      externalString("Project ID."),
		"workspace":    externalString("Project root, for an owned project."),
		"dashboard_id": externalString("Dashboard slug from the dashboard list."),
	}, "dashboard_id")
	commentProps := map[string]any{
		"workflow_id":  externalString("Workflow or Flow ID. Pass exactly one of workflow_id, crew_id or workspace."),
		"crew_id":      externalString("Project ID."),
		"workspace":    externalString("Project root, for an owned project."),
		"dashboard_id": externalString("Artifact slug from the dashboard list."),
	}
	add("list_artifact_comments", "Read people's comments on an Artifact: each one's marked words (quote), text, replies and status (new, sent, answered, resolved). Use when asked to look at or fix the comments on a page. Only Artifacts have comments.", false, false, commentProps, "dashboard_id")
	answerProps := map[string]any{
		"comment_id": externalString("Comment ID from the comments list or the message that brought it."),
		"text":       externalString("One short line for the person: what you changed, or your question if it is unclear."),
	}
	for key, value := range commentProps {
		answerProps[key] = value
	}
	add("answer_artifact_comment", "Answer one comment on an Artifact after changing the page (update first). The answer shows under the comment on the page; people resolve comments, you don't.", true, false, answerProps, "dashboard_id", "comment_id", "text")
	add("link_dashboard_app", "Connect an app to what it uses, so the left menu shows them together as the app's group: its workflows, agents, schedules, tables, files and functions. Pass IDs or names to add in workflows, linked_agents, timers, tables, assets and linked_functions, and IDs or names to remove in unlink; every other link stays. A workflow's own schedules come with it. Call with only dashboard_id to see what is linked and what can be. Local apps only.", true, false, map[string]any{
		"crew_id":          externalString("Local project ID."),
		"dashboard_id":     externalString("App ID from the dashboard list."),
		"workflows":        map[string]any{"type": "array", "items": externalString("Workflow ID or name to link.")},
		"linked_agents":    map[string]any{"type": "array", "items": externalString("Agent tab ID or name to link.")},
		"timers":           map[string]any{"type": "array", "items": externalString("Schedule ID or name to link.")},
		"tables":           map[string]any{"type": "array", "items": externalString("Project database table to link.")},
		"assets":           map[string]any{"type": "array", "items": externalString("Referenced file to link.")},
		"linked_functions": map[string]any{"type": "array", "items": externalString("Project function name to link.")},
		"unlink":           map[string]any{"type": "array", "items": externalString("ID or name of a linked item to remove.")},
	}, "dashboard_id")
	add("publish_dashboard_online", "Publish a local app to its Team project or linked personal dev box. Review with selected tables to inspect first-publish rows locally. Pass the returned review_key only after reviewing those rows and audience. Use links locally for available IDs; save_links replaces all links with selected arrays and revision. Review first without online_project to list destinations, then with it for revisions, audience, tables, workflows, agents and schedules. Publish only the reviewed selections. Existing online data stays in place. Never infer permission to move unrelated data or jobs.", true, false, map[string]any{
		"crew_id":            externalString("Local project ID."),
		"dashboard_id":       externalString("App ID, or workflow:<workflow ID> to transfer one Python workflow without a dashboard. Review, then publish with reviewed revision and review_key and selected workflow timers only. A destination agent checks setup."),
		"mode":               map[string]any{"type": "string", "enum": []any{"links", "save_links", "review", "publish"}},
		"placement":          map[string]any{"type": "string", "enum": []any{"team", "machine"}, "description": "Use team for Share or machine for a private dev box. Keep the same placement for review and publish."},
		"online_project":     externalString("Exact destination ID from review."),
		"review_key":         externalString("From the same review with the selected tables."),
		"revision":           externalString("Reviewed local revision."),
		"expected_revision":  externalString("Reviewed target_revision on republish."),
		"assets":             map[string]any{"type": "array", "items": externalString("Referenced asset from review.")},
		"tables":             map[string]any{"type": "array", "items": externalString("Table to copy on first publish.")},
		"workflows":          map[string]any{"type": "array", "items": externalString("Workflow ID to create online.")},
		"timers":             map[string]any{"type": "array", "items": externalString("Message or selected workflow schedule ID to move.")},
		"linked_agents":      map[string]any{"type": "array", "items": externalString("Local agent tab ID.")},
		"required_functions": map[string]any{"type": "array", "items": externalString("Name of a required existing online function.")},
		"linked_functions":   map[string]any{"type": "array", "items": externalString("Project function name.")},
		"app_roles":          map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "For each new:<source tab> route, supply reviewed app instructions keyed by source tab. Linked destination agents run a readiness check before timers switch."},
		"agent_routes":       map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Local agent ID or timer:<schedule ID> to online agent ID."},
		"online_agent":       externalString("Destination agent ID for selected timers."),
	}, "dashboard_id", "mode")
	add("share_dashboard_with_team", "Share one Artifact with this project's Team, or stop sharing it. mode on saves the page as one self-contained HTML file (styles, images and fonts inside) in the Team's shared folder under artifacts/; the folder sync carries it to every teammate, whose Artifacts page lists it under From the Team, and its /d/ link opens for them. Later saves refresh the copy by themselves, and deleting the page removes it. On a Mac, an Artifact saved in a chat the whole Team can read is shared by itself; use mode on for one made in a private or limited chat, when the person asks. mode off removes the Team copy and later saves do not bring it back; the page itself stays. Only Artifacts: a dashboard shows live data a copy can't carry. Needs the project's Team to be on. People who build the project only.", true, false, map[string]any{
		"crew_id":      externalString("Project ID from workspace action=list or the dashboard list."),
		"workspace":    externalString("Existing project root."),
		"workspace_id": externalString("Stable work:<id> from workspace list/get. Pass exactly one project selector."),
		"dashboard_id": externalString("Artifact slug from the dashboard list."),
		"mode":         map[string]any{"type": "string", "enum": []any{"on", "off"}},
	}, "dashboard_id", "mode")
	shareProps := map[string]any{
		"workflow_id":  externalString("Goal/workflow ID from workflow action=list. Also accepts an existing Flow ID for compatibility. Pass exactly one project selector."),
		"flow_id":      externalString("Flow ID from workflow action=list or relay. Pass exactly one of workflow_id, flow_id, crew_id or workspace."),
		"crew_id":      externalString("Project ID from workspace action=list or the dashboard list."),
		"workspace":    externalString("Existing project root or stable work:<id> from workspace list/get."),
		"workspace_id": externalString("Stable work:<id> from workspace list/get. Pass exactly one project selector."),
	}
	shareProps["dashboard_id"] = externalString("Page this share is about (a dashboard or Artifact slug from the dashboard list). Omit for the project's main page. Only public is per page; the other choices cover every page of the project.")
	add("get_dashboard_share", "Read who can open a dashboard: access (team, people, company or public for this page), the people added, and the pages anyone with the link can open (public_pages). "+runShareAccessDescription, false, false, shareProps)
	shareSet := map[string]any{}
	for key, value := range shareProps {
		shareSet[key] = value
	}
	shareSet["create_dashboard"] = map[string]any{"type": "boolean", "description": "Project only: create the standard dashboard if none exists. Set true only after the person agrees to creating it for sharing; otherwise a missing dashboard returns dashboard_required without changing access."}
	shareSet["access"] = map[string]any{"type": "string", "enum": []any{dashboardAccessTeam, dashboardAccessPeople, dashboardAccessCompany, dashboardAccessPublic}, "description": "The one choice. team: only the people who work in the project (clears people added). people: the Team plus the people in emails. company: anyone at the company with the link, signed in. public: anyone with the link opens a frozen copy of this page (dashboard_id) without signing in; choosing it again refreshes the copy. Choosing team, people or company for a public page turns its public copy off."}
	shareSet["emails"] = map[string]any{"type": "array", "maxItems": 200, "items": externalString("Email of an account to add."), "description": "With access people: the people added. Replaces the whole list; an empty list leaves only the Team. An email with no account is reported back."}
	item := map[string]any{}
	for _, key := range []string{"crew_id", "workspace", "workspace_id", "emails"} {
		item[key] = shareSet[key]
	}
	item["dashboard_id"] = externalString("One saved Mac Artifact slug.")
	item["revision"] = externalString("Current saved Artifact revision for publish/update.")
	item["share_id"] = externalString("Stable ID returned by list/publish.")
	item["share_version"] = externalInteger(1, 2147483647)
	item["mode"] = map[string]any{"type": "string", "enum": []any{"list", "inspect", "publish", "update", "recipients", "revoke"}}
	item["access"] = map[string]any{"type": "string", "enum": []any{"people", "public"}}
	add("manage_artifact_share", "Share only a frozen Artifact. Owner only. Use public only on explicit request. people requires emails. Mac: project and dashboard_id. Server account: list/inspect/revoke/recipients by share_id without a project. update keeps access. recipients replaces named readers. Both require current share_version and access.", true, false, item, "mode")
	add("share_dashboard", "Set who can open a dashboard, using its owner's existing authoring consent. "+runShareAccessDescription+" Nothing is shared until the owner asks: use their choice; never pick the audience for them. emails REPLACES the whole list: inspect sharing first and keep everyone the owner did not ask to remove; the reply shows the previous list. public is the main owner's alone and only when they ask: everything on the page goes public, including the data behind it (its query results, even columns the page doesn't show), so say that first; it is refused while the page holds a secret value. A project without a dashboard needs the person to agree to creating one first; inspect needs_dashboard, ask, and set create_dashboard=true only after agreement.", true, false, shareSet, "access")
	// Replace the old Run-assistant proxy with a native read operation. Keep its call shape.
	add("get_report_link", "Return a live dashboard URL directly, without starting a Run conversation. document_path defaults to db/reports/index.html; supports Goals and Flows. Requires dashboards:read consent.", false, true, map[string]any{"document_path": externalString("HTML document under db/reports/.")})
}
func (api *StreamingAPI) externalDashboardCall(w http.ResponseWriter, r *http.Request, name string, args map[string]any) {
	payload := map[string]any{"action": dashboardActions[name]}
	for key, value := range args {
		payload[key] = value
	}
	// Projects are named by ID like every other MCP tool; dashboardTarget
	// re-checks access on the resolved root.
	if name != "get_report_link" {
		workflowID, flowID, crewID, workspace := externalArg(args, "workflow_id"), externalArg(args, "flow_id"), externalArg(args, "crew_id"), externalArg(args, "workspace")
		workspaceID := externalArg(args, "workspace_id")
		named := 0
		for _, value := range []string{workflowID, flowID, crewID, workspace, workspaceID} {
			if value != "" {
				named++
			}
		}
		if named > 1 || (named == 0 && !(name == "manage_artifact_share" && !IsLocalMode()) && dashboardActions[name] != "list" && dashboardActions[name] != "catalog") {
			if name == "share_dashboard" {
				logDashboardShareRefusal(GetUserFromContext(r.Context()), dashboardTarget{Root: workspace, ID: workflowID + flowID + crewID}, externalArg(args, "access"), "selector", dashboardFailure(400, "pass exactly one project"), nil)
			}
			externalError(w, 400, "invalid_arguments", "Pass exactly one project ID or workspace.")
			return
		}
		if workflowID == "" {
			workflowID = flowID
		}
		delete(payload, "workflow_id")
		delete(payload, "flow_id")
		delete(payload, "crew_id")
		delete(payload, "workspace_id")
		if workspace == "" {
			workspace = workspaceID
			if workspace != "" {
				payload["workspace"] = workspace
			}
		}
		if strings.HasPrefix(workspace, "work:") {
			binding, _, ok := api.resolveExternalWorkspace(r.Context(), GetUserFromContext(r.Context()), workspace)
			if !ok {
				if name == "share_dashboard" {
					logDashboardShareRefusal(GetUserFromContext(r.Context()), dashboardTarget{Root: workspace}, externalArg(args, "access"), "target", dashboardFailure(404, "project unavailable"), nil)
				}
				externalError(w, 404, "not_found", "project unavailable")
				return
			}
			payload["workspace"] = binding.Binding.WorkspacePath
		}
		switch {
		case workflowID != "":
			root, ok := dashboardWorkflowRoot(r, workflowID)
			if !ok {
				if name == "share_dashboard" {
					logDashboardShareRefusal(GetUserFromContext(r.Context()), dashboardTarget{Kind: "workflow", ID: workflowID}, externalArg(args, "access"), "target", dashboardFailure(404, "project unavailable"), nil)
				}
				externalError(w, 404, "not_found", "project unavailable")
				return
			}
			payload["workspace"] = root
		case crewID != "":
			crew, _, _, ok := api.externalCrewResolve(r.Context(), GetUserFromContext(r.Context()), crewID)
			if !ok {
				if name == "share_dashboard" {
					logDashboardShareRefusal(GetUserFromContext(r.Context()), dashboardTarget{Kind: "crew", ID: crewID}, externalArg(args, "access"), "target", dashboardFailure(404, "project unavailable"), nil)
				}
				externalError(w, 404, "not_found", "project unavailable")
				return
			}
			payload["workspace"] = crew.Binding.WorkspacePath
		}
	}
	if name == "get_report_link" {
		discovered, err := DiscoverWorkflowManifests(r.Context())
		if err != nil {
			dashboardError(w, err)
			return
		}
		delete(payload, "workflow_id")
		delete(payload, "session_id")
		found := false
		for _, item := range discovered {
			if item.Manifest != nil && item.Manifest.ID == externalArg(args, "workflow_id") {
				payload["workspace"] = item.WorkspacePath
				found = true
				break
			}
		}
		if !found {
			externalError(w, 404, "not_found", "project unavailable")
			return
		}
		if payload["document_path"] == nil {
			payload["document_path"] = "db/reports/index.html"
		}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		dashboardError(w, err)
		return
	}
	clone := r.Clone(r.Context())
	clone.Body = io.NopCloser(bytes.NewReader(encoded))
	api.handleDashboards(w, clone)
}

// dashboardWorkflowRoot is the workspace of a workflow or Flow ID.
func dashboardWorkflowRoot(r *http.Request, workflowID string) (string, bool) {
	discovered, err := DiscoverWorkflowManifests(r.Context())
	if err != nil {
		return "", false
	}
	for _, item := range discovered {
		if item.Manifest != nil && item.Manifest.ID == workflowID {
			return item.WorkspacePath, true
		}
	}
	return "", false
}

func parseDashboardURL(raw, p string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	q := u.Query()
	if p != "db/reports/index.html" {
		q.Set("document", p)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}
func (api *StreamingAPI) listAccessibleDashboards(w http.ResponseWriter, r *http.Request, limit, offset int, sharedOnly bool, look map[string]any) {
	claims := GetUserFromContext(r.Context())
	roots := []string{}
	discovered, err := DiscoverWorkflowManifests(r.Context())
	if err != nil {
		dashboardError(w, err)
		return
	}
	for _, item := range filterWorkflowManifestsForUser(claims, discovered) {
		if item.Manifest == nil {
			continue
		}
		if claims.AccessToken == nil || claims.AccessToken.AllowsWorkflow(item.Manifest.ID) {
			roots = append(roots, item.WorkspacePath)
		}
	}
	if userAllowedProduct(claims, "work") {
		crews, err := api.externalCrewsVisible(r.Context(), claims, "")
		if err != nil {
			dashboardError(w, err)
			return
		}
		for _, crew := range crews {
			if root, ok := crew["workspace_path"].(string); ok {
				roots = append(roots, root)
			}
		}
		// Projects whose dashboard is shared with the caller, though they don't work in them (#4545).
		if records, err := defaultProjectOwners().All(); err == nil {
			for _, rec := range records {
				if root := crewRecordRoot(rec); isProjectProfileID(rec.Product) && crewDashboardSharedWith(root, claims.UserID) {
					roots = append(roots, root)
				}
			}
		}
	}
	// Codes are private and enumerated only under this caller's own tree.

	rows := []map[string]any{}
	resources := []dashboardQuestionDiscovery{}
	seen := map[string]bool{}
	failed := []string{}
	for _, root := range roots {
		target, err := api.dashboardPageTarget(r.Context(), claims, root)
		if err != nil || seen[target.Root] {
			continue
		}
		seen[target.Root] = true
		result, err := dashboardWorkspaceRequest(r.Context(), dashboards.Request{Root: target.Root, Action: "list", Guard: dashboardFileGuard(claims)})
		if err != nil {
			log.Printf("[DASHBOARD_DIRECTORY] user=%s project=%s ok=false reason=list_failed", GetUserIDFromContext(r.Context()), target.ID)
			failed = append(failed, target.Root)
			continue
		}
		// "Shared with me": someone else's project that its owner shared with this caller.
		sharedWithMe := !api.dashboardShareOwner(r.Context(), claims, target)
		if sharedOnly && !sharedWithMe {
			continue
		}
		for _, d := range result.Dashboards {
			viewTarget := target
			viewTarget.Edit = !target.PageOnly && dashboardAuthoringAllowed(claims, &target)
			row := dashboardDiscoveryRow(viewTarget, d)
			row["shared_with_me"] = sharedWithMe
			resources = append(resources, dashboardQuestionDiscovery{viewTarget, d, row})
			rows = append(rows, row)
		}
	}
	addDashboardQuestionResources(r.Context(), resources)
	sort.Slice(rows, func(i, j int) bool {
		return strings.Compare(rows[i]["workspace"].(string)+"/"+rows[i]["dashboard_id"].(string), rows[j]["workspace"].(string)+"/"+rows[j]["dashboard_id"].(string)) < 0
	})
	start, end := dashboardPageBounds(rows, limit, offset)
	out := map[string]any{"dashboards": rows[start:end], "total": len(rows), "next_offset": end, "has_more": end < len(rows), "unavailable_projects": failed, "authentication": "Sign in with current project access; URLs grant no access.", "note": "Dashboards of an unshared project stay owner-only. For HTML pages use document_path with validation/preview/link."}
	if look != nil {
		out["page_look"] = look
	}
	externalJSON(w, out)
}

func dashboardDiscoveryRow(target dashboardTarget, d dashboards.Dashboard) map[string]any {
	row := map[string]any{"dashboard_id": d.ID, "title": d.Title, "description": d.Description, "icon": d.Icon, "has_image": d.Image != "", "motion": d.Motion, "artifact": d.Artifact, "workspace": target.Root, "project_id": target.ID, "project_title": target.Title, "product": target.Kind, "document_path": d.DocumentPath, "revision": d.Revision, "managed": d.Managed, "can_edit": target.Edit}
	if d.UpdatedAt > 0 {
		row["updated_at"] = d.UpdatedAt
	}
	switch target.Kind {
	case "workflow":
		row["workflow_id"] = target.ID
	case "crew":
		row["crew_id"] = target.ID
	}
	if publicBaseURL() != "" {
		raw := sharedAssetPublicURLForUser(publicBaseURL(), "report", target.Root, "")
		link, err := parseDashboardURL(raw, d.DocumentPath)
		if err == nil {
			row["url"] = link
			addShareabilityMetadata(row, publicBaseURL())
			if IsLocalMode() && target.Kind == "crew" && row["shareable"] == false {
				row["warning"] = "These are this computer's own links and open only here. For a link to give anyone, call dashboard action=link with this dashboard_id."
			}
		}
	}
	return row
}

func dashboardPageBounds(rows []map[string]any, limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 200)
	offset = max(0, offset)
	start := min(offset, len(rows))
	return start, min(start+limit, len(rows))
}
func writeDashboardPage(w http.ResponseWriter, rows []map[string]any, limit, offset int, pageLook map[string]any) {
	start, end := dashboardPageBounds(rows, limit, offset)
	out := map[string]any{"dashboards": rows[start:end], "total": len(rows), "next_offset": end, "has_more": end < len(rows)}
	if pageLook != nil {
		out["page_look"] = pageLook
	}
	externalJSON(w, out)
}
