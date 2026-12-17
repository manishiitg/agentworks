# Project apps and Artifacts

On a Mac (local mode), functions and external webhooks run only in a project on the server: "This runs only in a project on the server." Do not create or enable them locally. Viewing dashboards/artifacts and their data, schedules, Watchers and non-function internal project/workflow calls remain available. Server behavior is unchanged.

Use dashboard action=list and dashboard action=get first. Use dashboard action=create/dashboard action=update, dashboard action=validate and dashboard action=preview on the exact revision. There is no draft and no publish step: every create/update is the dashboard people open, so check before you save and fix what the save reply's check reports. Read dashboard action=catalog for the authoring contract. Use dashboard action=link to show the result; a link does not grant access. When the app shows a workflow's data or an agent looks after it, link them right after saving with dashboard action=link_app (names or IDs), so the left menu shows the app with its workflows, agent and tables. Use managed TSX with shared components from @agentworks/dashboard for live dashboards with data, buttons and functions; charts use Recharts. Use HTML (index.html) for a quick shareable page such as a decision, a report or a file view. JSON dashboards are not supported. Preserve authored content and all views/actions when converting. Cost, file and database access remain the current product’s own checks. To read or copy a dashboard from another accessible project (no # tag needed), discover its workspace_path with workspace action=references_list, call dashboard action=list and action=get with from_project=<workspace_path>, then create it in this project (database tables do not copy along).

Choose the design skill silently by the main task. Before writing, read the matching guide:
- Read or understand → [Text Artifacts](references/documents/SKILL.md), including reports and explainers.
- Try a simulated interface → [Clickable mockups](references/mockups/SKILL.md), even when it depicts a dashboard.
- Explore live data or perform actions → [React dashboards](references/react-dashboards/SKILL.md).

Design for the content and the person's brief. A single authored palette is fine. No required logo, app colours, light/dark mode or theme switch. Only when asked to match the company or app brand, request `dashboard action=list include_page_look=true` for the optional reference.

Project apps stay in the project’s Apps list. “Move this dashboard to React” means the hosted app, not a separate Vite app or localhost server. Read the React section in the detailed procedure; a successful npm build alone is not a completed dashboard. Do not claim it is done until dashboard action=list shows it and dashboard action=link returns its link.

For apps with playback, prefer 3D when depth helps explain a place, object, route or handoff, even if the person never mentions 3D. Honor their requested style and keep precise comparisons on a flat, shared scale. For 3D scenes in dashboards or Artifacts, including camera motion, read [the 3D starter](references/scene.md). It includes a self-contained camera and a seekable tour. Choose a compatible renderer for the task.

Before authoring a dashboard, read [the detailed procedure](references/authoring.md).

### Design the first screen

Decide what the reader should understand or do first. Give that finding, control or visual the most space. Choose typography, colour and spacing to make that hierarchy clear. Align supporting material to a common edge. Reserve the accent for the primary action or the series that matters. Remove repeated titles, decorative badges and panels that add no grouping. Keep a useful existing design intact.

For an Artifact, choose a structure that fits the content. These examples are starting points.

- **Proposal or decision.** Lead with the recommendation and the tradeoff. For a rollout proposal, put scope and timing beside a short milestone line, then show costs, risks and the decision needed. Separate estimates from confirmed figures. Use a readable text column with wider figures and captions.
- **Comparison or report.** For a vendor review, align price, coverage and limitations by criterion. Mark the consequential difference in words and link evidence beside it. On a phone keep each value paired with its option and unit. Use a table when exact lookup matters.
- **Interactive explanation.** For a capacity model, put one labelled input beside the diagram it changes. Show the starting assumptions, update the result and its explanation together, and provide Reset. Make the initial state informative without interaction.
- **Product mockup.** Start inside the actual task, with representative examples clearly identified. Match surrounding navigation, density and terminology. Let the reader try the main action, see its result and return. Keep changes local and avoid controls that appear to save real records.

Use relevant supplied visuals or a purpose-built diagram with legible labels. Keep text selectable. Include image alternatives, visible keyboard focus and a text cue for colour-coded status. At narrow widths stack in reading order, keep actions near their subject and confine horizontal scrolling to wide tables or diagrams.

### Review every page before handing it over

Validate and preview the saved revision at desktop and mobile widths. Check both themes when supported. Look at the screenshots at reading size. Can you identify the point immediately? Check the longest label, contrast, chart legends, clipped controls and the bottom of the page. Try the primary local interaction by keyboard and pointer. Avoid triggering real business actions during a visual check. Correct problems on the same page and inspect the revised result.

If preview cannot connect, use an available browser to open the saved link and inspect the rendered content. A loading screen proves nothing. Report which widths, themes or interactions remain unchecked if you cannot inspect them. A successful save alone gives no visual evidence.

To inspect an earlier version, open the exact revision from get's history; dashboard action=restore goes back to it. A save reaches pages people already have open by itself within seconds, so don't ask anyone to refresh (a frozen public copy is the exception). Preview must finish with visible content: a loading result, missing screenshot or remaining visible Loading text is not a successful check.

Apps and Artifacts have no chat: no Ask button, chat panel or "ask about this" menu, and a page cannot send messages into a chat. People ask in the project's own chat, or ask one of its agents through its Team. For an action started from the page, use a function button.

When playback, a motion dashboard or a video export is requested, read [the detailed procedure](references/motion-guide.md). A page that uses report.motion.create or MotionControls is a motion dashboard automatically (no label to set); it is listed only in the left menu (with a play icon) and opens full width, where the header has Export video (people who build the project) and Videos (everyone who can open it). Use the shared MotionControls toolbar by default (a bare `<MotionControls/>` controls the page's clock), floating within the authored playback area; its placement, appearance and controls stay customizable. MP4 export is optional.

For a list of the current person’s projects, read the “Projects created by the current person” section in references/authoring.md. Use the server-bound `{"$current_user_id":true}` SQL parameter on `created_by_user_id`, across dashboard, chat and MCP; keep existing shared access.

For “share and send me the URL”, follow `panel-dashboard` → Share from a Mac or Windows PC if the live app is local, then `panel-access` → `references/sharing/SKILL.md` in the online project. Return the destination link, not the source or preview URL. For an explicit Team **copy** of an Artifact, use `share_dashboard_with_team` when available (`mode=on` with the Artifact ID; `off` to stop sharing). Check first: a Mac Artifact in a Team-visible chat may already be shared. Verify the returned link and point to Artifacts → From the Team. Later saves refresh the Team copy automatically. It is neither a live app nor a public URL.

An Artifact is a finished page made in a chat to show or share one idea: a proposal, comparison, plan, mock-up or small interactive demo, with no live data or functions. Finished HTML pages belong in the project’s Artifacts by default, including requests phrased as “create an HTML file”; do not ask separately whether to add them. Explicit source-code/download-only requests and HTML inside an existing software project are exceptions; do not import arbitrary repository HTML. For a finished page, make an Artifact, never stop at a loose HTML file or localhost preview: create with artifact=true and an index.html alone, validate, then reply with the `dashboard action=link` URL so the chat shows an Open button. Update the same id for a new version; the link stays the same. An Artifact is shared like the project's dashboards (Team, Specific people, Whole company, or Anyone with the link for that page), and people open the page only, never the project.

Comments on an Artifact: people select words or click a part of the page and write or speak a comment; the people who work in the project send comments to the agent that made the page. When such a message arrives, or the person says “fix the comments on …” (`dashboard` action=comments lists them, with the marked words in `quote`): change the page once for all of them (action=get, then update; for a small change pass `edits` with `find` and `replace` instead of the whole file), then answer each comment with action=answer_comment (`dashboard_id`, `comment_id`, `text`): one short line on what you changed, or a question if it is unclear. The answer shows under the comment on the page. Comments with status resolved are done. Only people resolve comments. On a page shared with the Team, teammates' comments on their copy are in the same list. Apps and motion pages take no comments.
