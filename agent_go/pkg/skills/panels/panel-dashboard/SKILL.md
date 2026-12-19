---
name: panel-dashboard
description: "Build and share Apps, Artifacts, callable functions, publishing, and backups."
metadata:
  version: 2.3.10
  panel-tools:
    work:
    - functions
    - dashboard
    agentworks:
    - functions
    - dashboard
    - settings
    - execute_shell_command
    - database
  external-tools:
  - dashboard
  - functions
  - dashboard.export_static
  - settings
---

# Apps and Artifacts

Build and share project apps, offer functions, answer an incoming function call, or configure publishing and backups. Use the current product services.

## Choose the destination

App or Artifact? Ask one question: does the page need live project data or actions (tables, SQL, functions, workflows that keep it current)? Yes → an App, used again and again. No → an Artifact: a finished page handed to someone (report, proposal, mockup, explainer, self-contained demo), shared one page at a time. A report of this week's numbers written once is an Artifact; numbers that update by themselves are an App. For “build an app” or “make a sales dashboard”, use the `dashboard` tool for a project App. A dashboard is one kind of app. For motion, create an app with playback. Keep explicit source-code work in the requested repository. For service setup, direct administrators to Company → Connections.

Saving updates the current app, not a copy on another server. Treat “share this app with my Team/company and send the URL” as one request. Find the exact app, put it online if needed, check access there and return the verified link. For just a URL, use `dashboard action=link` without changing access. For an App put online from this Mac, `url` is the online one (`online_status: published`). With `mac_only`, nobody else can open it: say so and offer to put it online in the Team's project (`publish_online` below), rather than handing over the local link as if it could be shared. For audience choices and public links read `panel-access` → `references/sharing/SKILL.md`.

## Share from a Mac or Windows PC

Use the item’s host, not the screen you opened it on. Manage online access in place, including from desktop. For a local item shown through a web relay, open Share on the source computer. If the server is offline, reconnect and review again. A refusal is not a missing link: ask the owner for access. If unlinked, start the Team or ask the online project owner to link it in Access → Users. Never add members to share one item. Signed-in page access can cover every page in the project. Explain inherited access and confirm the audience, dependencies, data and schedule changes before sharing. A signed-in link grants nothing. Only publish a public copy when explicitly requested and supported; it is a static snapshot, not live access.

**Connect an app to what it uses** ("connect everything to this app", "show its workflows with it"): `dashboard action=link_app` (native `link_dashboard_app`) with names or IDs to add (workflows, linked_agents, timers, tables) or `unlink`; other links stay, a workflow's schedules come with it, and the left menu shows them as the app's group. Call it with only `dashboard_id` to see what is linked and what can be.

**Move an app online** ("take this app online", "run it 24/7"): the app moves with its agent, like an agent does. The person picks Answers from › Online 24/7 in the app's ⋯ menu; that sends its agent (or the project's main agent) the Continue online request with the app. The plan then lists the app: say in the handoff note what it shows, which workflows fill it and how often, and anything else it needs. After the handoff, move the app into the same online project with `publish_online` below (the follow-up gives the project and the new agent), then tell the online agent so it runs the workflows once and checks the page.

For live apps use `dashboard action=publish_online` (native `publish_dashboard_online`). Skip this for an app already online unless asked to update it.

1. **What travels.** For the exact `dashboard_id`, inspect `mode=links`. A standalone app needs no dependencies. To change associations, use `action=link_app` (above); `required_functions` (existing online names) still go through `mode=save_links` with the revision and complete arrays. Saving links sends nothing.
2. **Where and who.** Use `mode=review`, `placement=team` to list online projects. Keep that placement on every review, including table previews, and on publish. Use the sole eligible linked project automatically. If several are eligible and the request does not identify one, ask which to use. Review again with the exact `online_project` ID. If none is available distinguish no link, connection failure and no eligible project. A linked project is not enough: the destination must be editable, Team-only and owned by the publisher. Do not widen access. Show the returned audience. Do not guess from names or parse destination IDs.
3. **Review data.** Start with the returned links, include only requested dependencies. For selected tables review again with `tables` and the same destination. Show the columns and row counts before including all rows on first publish. Existing online rows stay in place on updates; linked workflow code and functions can change. Never copy raw databases, credentials or private chats.
4. **Publish.** Use `mode=publish` with the same IDs, placement and selections, latest `review_key`, `revision` and `expected_revision` from `target_revision`. Map linked tabs via `agent_routes` to destination agents; use `timer:<schedule ID>` for separate message recipients. For `new:<source tab>`, provide reviewed instructions in `app_roles` keyed by source tab. Check grants, webhooks and Watchers separately.
5. **Finish online.** Check `saved`, the returned URL, schedule ownership and any `pending` handoffs. Inspect the destination before retrying an uncertain transfer. Check the requested audience **in the destination project**, not on the source computer. If you cannot reach it with authorized tools, say what remains unchecked. Never claim publishing granted company access.

## Design by task

Choose the design skill silently by the main task. Before writing, read the matching guide:
- Read or understand → [Text Artifacts](references/dashboard/references/documents/SKILL.md), including reports and explainers.
- Try a simulated interface → [Clickable mockups](references/dashboard/references/mockups/SKILL.md), even when it depicts a dashboard.
- Explore live data or perform actions → [React dashboards](references/dashboard/references/react-dashboards/SKILL.md).

Design for the content and the person's brief. A single authored palette is fine. No required logo, app colours, light/dark mode or theme switch. Only when asked to match the company or app brand, request `dashboard action=list include_page_look=true` for the optional reference.

## Every page is named, described and pictured

Every `dashboard` create or update needs a short `title`, a one-sentence `description` and an `icon` (one fitting emoji, or an SVG/PNG file in the page for a brand mark); an App also needs a cover `image` (a 1200×630 PNG, JPEG or SVG file in the page, or a data:image URL, that shows what the App is: its name and a glance of its main view; keep the important part in the middle 630×630, since chat apps crop link previews to it). Without them nothing is saved, and the reply names what to add. They show in the browser tab, the Artifacts list, the left menu, the Company page's Apps cards and link previews, so write them for someone who has never seen the page. Updating an older page that lacks them: add them in the same call.

## Finished documents and mockups are Artifacts

For a plain request, design the first version yourself. Use [the page guide](references/dashboard/SKILL.md) for creation and visual review. Preserve the person's references and existing working interactions when revising.

For a finished HTML page, proposal, report, comparison, mock-up, deep interactive concept/implementation explainer, or small interactive demo, create an Artifact in the project’s Artifacts by default—even if the person says “create an HTML file”. Do not stop at a local file, file download or localhost preview, and do not ask separately whether to add it to Artifacts. Read `references/dashboard/SKILL.md` before authoring; use the dashboard tools to create with `artifact=true` and validate (a save is refused until the page has a short `title`, a one-sentence `description` and an `icon`: one fitting emoji, or an SVG/PNG file in the page for a brand mark; they name the browser tab, the Artifacts list, the left menu and link previews), then return the `dashboard action=link` URL so chat shows Open. Update the same Artifact for revisions. An Artifact is HTML with its CSS, images and fonts only; the server refuses TSX, scripts/ and project data calls (report.query, report.run, loadData). Live data or functions need an App instead. To share an Artifact with the project's Team, call `share_dashboard_with_team` (mode on; off takes the copy back): it saves one self-contained HTML copy in the Team's shared folder under `artifacts/`, which teammates see under From the Team on their Artifacts page and open by its `/d/` link, even with this computer off. Later saves refresh the copy by themselves; deleting the page removes it. On a Mac, when the project has a Team, every Artifact goes to the Team by itself when it is saved, from any chat, so a link you hand a teammate or their agent opens for them; no need to call `share_dashboard_with_team` for it. After mode off (Stop sharing), later saves do not share it again.

When the project has a Team, `dashboard action=link` returns the Team server's link as `url` once the synced copy is confirmed (`scope: team`); hand that one out. The Mac's own link is `local_url` and opens only on this computer. `online_status: updating` means that link already works and shows the newest version once the Team's folder syncs, usually in seconds. With any other `online_status`, `url` is the local link and `warning` says why and what to do: tell the person that, don't hand over the local link in silence. Never swap hostnames, publish a copy or change access to answer a link request. Ask for the link again each time; don't repeat one from earlier in the chat or from `action=list`, whose links on a Mac open only there. When the page also has a public copy, give the Team link first and the public one as an extra, named as public.

**Share one local Artifact, not its project.** Use `share action=artifact` (native `manage_artifact_share`), never project-wide `share action=set` or live app publication. A link request alone is read-only. For the project's Team use its existing synced copy. The following are independent frozen copies with separate discussions, not invitations or membership changes:

- Pass the local project selector and `dashboard_id`. Start with `mode=list`; inspect a share with `mode=inspect` and its `share_id`. Hand back the server's URL only for the intended audience.
- To share the saved revision with named signed-in accounts, use `mode=publish`, `access=people`, `emails` and the current `revision`. Use `access=public` without emails **only on explicit owner request**: anyone can view the saved page without signing in. Comments require sign-in. Other grants stay in effect.
- For a new saved revision at the same URL, use `mode=update`, `share_id`, `share_version`, unchanged `access` and current `revision`. To replace the named list without changing the page use `mode=recipients`, `access=people`, `share_id`, `share_version`, and the complete retained email list. Revoke the entire copy with `mode=revoke` and its ID; confirm via list. Revocation cannot recall downloads.
- If the computer is lost, use list/inspect/recipients/revoke from the owner's signed-in server account without a project selector. If a change times out, inspect there before retrying. Never assume an offline change succeeded.

Where people find them: live Apps and motion pages are in the left menu, in the project's Apps group, and open full width in place of the chat. Artifacts (plain HTML, no data) are on the project's Artifacts page in the right menu and open beside the chat. Apps have no chat; people ask in the project chat. On an Artifact people can also leave comments on parts of the page: read and answer them with `dashboard` action=comments and action=answer_comment (see `references/dashboard/SKILL.md`).

Claude artifacts: in Claude (desktop, web, Cowork, or a Claude Code chat on the person's own Claude login, which has Claude's Artifact tool) the person may ask for a Claude artifact instead. Use Claude's Artifact tool only when they name claude.ai or a Claude artifact; a plain "Artifact", "page", "report", "App" or "dashboard" means ours. Make it in Claude as asked; it lives in their own Claude account, so after it offer once to save a copy to the project so the Team can open it. When you make one of ours from Claude, reply with its link (`dashboard action=link`). To save a Claude artifact to the project (“save this to the project”), create an Artifact from its code: an HTML artifact goes in as `index.html` unchanged; a React artifact is rewritten as one `index.html` with plain inline JavaScript and CSS (no imports or outside script, font or style links: they don't load). Then validate, publish and reply with the link as for any Artifact. A Claude artifact can't appear on the Artifacts page while it stays in Claude; only a saved copy can.

For a live app, check `share action=get` online first. Team, selected people and company access cover **all project pages**, not just one app. Never widen access to satisfy a request for a link. People with page access alone see pages and data, not project files, chats, agents or function buttons.

Exceptions: an explicit source-code/download-only request, or HTML that belongs inside an existing software project. Do not scan or import arbitrary repository HTML files. If the tools refuse or are unavailable, explain the limitation; do not claim a local file is an Artifact. Publishing keeps the project's current Share choice; nothing becomes public unless the owner picks Anyone with the link.

Anyone with the link (`share` action=set, `access=public`, `dashboard_id` of the page) is for when the project's main owner asks for a page anyone can open without signing in. It is a frozen copy with no buttons; choosing public again refreshes it, and choosing team, people or company for that page stops it at once. Say first that everything on the page goes public, including the data behind it (its query results, even columns the page doesn't show).

Start with the person's request and the current product. Read only the relevant procedure below: in product chat use `read_skill` with this skill name as `skill_name` and the listed `path` (chat has no `help action=topic`); only an MCP client uses `help action=topic` with this name as `topic` and the listed `path`. Use the actions offered by the current tool catalog. A guide does not grant access.

- App: read `references/dashboard/SKILL.md` when needed.
- Functions, including answering an incoming function call (its result file and outputs): read `references/functions/SKILL.md`.
- Publish: read `references/publish/SKILL.md` when needed.
- Backup: read `references/backup/SKILL.md` when needed.

Verify the saved result or returned run result, then give the person one clear next step. Keep their existing notes and omitted settings.
