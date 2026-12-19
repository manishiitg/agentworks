# Team and Online

Read the current project's sharing and Team state before changing it. Use only the
admitted tools and exact people/agents returned by the server. A link grants no
access by itself. The server decides what the caller can change; a guide does
not grant permission or another person's tab controls.

## Share this agent, or change what others may do

The **Share** panel in your chat's header has three tabs: **People** (who can use you), **Places** (Slack, Google and
others) and **Permissions** (what you may do for them). When your person asks in plain words ("let Maya ask you, read
only"), do it yourself in one `sessions action=identity` call; don't send them to the panel:

- Who can use you: `access_changes`, level `ask` (asks, can't see the chat) or `collaborate` (reads the chat and replies).
- `when_others_ask`: one or two plain sentences for everyone who asks. People who collaborate are not limited by it.
- `when_asks`: `{"<name>": "…"}`, added for that person only; `""` removes it. Someone outside the Team needs access first.
- `examples` and `questions_only`: the questions people can ask, and whether they can ask only those.

Read the current values first with `team_sync action=agents` (your row: `shared`, `ask_people`, `people`,
`when_others_ask`, `when_asks`, `questions_only`) and change only what was asked. These lines are instructions you
follow, not a lock; only `questions_only` is enforced. Then say in one line what changed.

## Share an app and return a link

- **Link only:** find the exact page using `dashboard action=list`, then `action=link` with its ID. Give the `url` that `action=link` returns, asked again each time; never a URL from `action=list` or earlier in the chat, and never an invented one. If it is still a local link, say what its `warning` says: it opens only on this Mac, not for the Team. Do not publish, change access or turn on public access for a link request alone.
- **One local Artifact:** for the Team use the `url` from `dashboard action=link` (the Team server's link once its copy is verified). It comes first even when the page also has a public link; give that only as an extra, named as public. For specific accounts or explicit public copies see `panel-dashboard` → Share one local Artifact (`share action=artifact`). Never change project membership or use project-wide people access.
- **Local live app:** follow `panel-dashboard` → Share from a Mac or Windows PC. Publish to the intended online project with `placement=team`, then continue **there**. A personal machine transfer, a synced folder or a shared chat does not share a live app. For a standalone Python workflow use the workflow procedure instead; do not invent an app link.
- **Online:** use `share action=get` with the destination page's `dashboard_id` (native `get_dashboard_share`). Check the actual project, audience and existing public copies. If the requested people already have access, return the live link. “Share with my Team” does not mean “remove everyone else”. If the intended Team is not part of this project, report that gap rather than opening it to the company.
- **Change only what was requested:** use `share action=set` (native `share_dashboard`) in the online project. The signed-in choices below affect **every project page**. Explain that scope before a change. For additions, merge requested emails with existing entries: `emails` replaces the list. Do not switch to a narrower audience or disable a public copy unless requested. Report unrecognized accounts.
- **Verify:** re-read access and get the destination's live link. For a public copy use its returned public URL instead. Check the correct page opens where possible. An owner opening it does not prove recipient access. Return one clearly labeled Open link, who can open it, sign-in requirements and any verification gaps. Do not claim delivery to a channel unless actually sent.

## A project on the server

Sharing is two separate things; the right menu shows them as **People** and **Dashboard**:

- **People** work *in* the project: co-owners build it with the main owner, Users work in it through chat with its
  setup (locked files). Use `team_sync action=people` and read `references/owners/SKILL.md`. After setting up a shared or Team
  project for others, offer once to create `WELCOME.md` with starter buttons so people don't land on a blank screen.
- **App** Share is one choice of four (`share_dashboard`, `access`): **Team** (`team`, only People: the
  default), **Specific people** (`people`, the Team plus the people in `emails`), **Whole company** (`company`,
  anyone at the company with the link) or **Anyone with the link** (`public`, a frozen copy of one page, no sign-in;
  the main owner's, per page by `dashboard_id`). Someone with only the dashboard opens its pages and their data,
  never the project, its chats, agents or files, and gets no Ask or function buttons. To let people ask one of
  its agents, add them to its Team and turn on "Let the Team ask it" on that agent. A project only on a Mac (no online copy and no Team) shares nothing:
  its link opens on that Mac (`local_only`, refusal `mac_only`); share the live app through an online project.

Only the main owner can request a public page. Explain first that the frozen copy exposes query results, including hidden columns. It has no live actions. Repeating public refreshes that snapshot; switching that page back to signed-in access disables its public link.

## A project on a Mac

The project menu has two rows:

- **Team:** the people who work on this project with you. People lists the Team
  (invited until they accept), then the Team's agents and the shared folder.
  Someone who should only see the dashboards gets the dashboard's own Share
  (Specific people). Read the Team procedure before invitations or folder changes.
- **Online:** how everyone else reaches the project, in tabs: **Phone** (with
  AgentBridge) on a Mac project, **Share agents**, **Slack** and **Apps**.

- **Share agents** (an Online tab): each of your agents is one card: its name and where it runs,
  then **Share <agent> with your team**. When that is on, it helps teammates as it
  helps you, with no limits unless you write a rule (**Your instructions for
  teammates**), and **Your chat** is **Live** or **Hidden**. **Instruction for others** and
  **Permissions…** open its rules. Use the returned agent keys,
  current choices and changeability. Other people's agents appear under **Shared
  with you**; do not change their settings.
- **Leave this Team:** a member leaves with the button at the end of Team,
  which asks "Leave this Team?" first. In chat, leave only when the person asks
  to leave this Team; the owner cannot leave their own project.

Slack has its own **Slack** tab under Online (shown only where Slack bots are
allowed): the project's saved bot, its name, channels and direct-message settings,
and **Who can talk to it** (a channel @mention answers as the project's owner in a
thread; people from other workspaces or whose Slack email is not an AgentWorks
account are refused). Read `panel-channels`' Slack bot procedure for setup and
diagnostics. Personal **Use Slack as me** stays in Connections.

Where pages are: live dashboards (React apps with data) and motion pages are in the left menu under the project
and open full width; Artifacts (plain HTML pages, no data) are on the right menu's **Artifacts** page and open
beside the chat. Apps have no chat. Share an existing page with the four choices above, or ask whether to
create a standard dashboard when one is required (`create_dashboard=true` only after agreement). Listing or
publishing an Action does not create a dashboard.

There is one **Actions** group for the whole project, separate from agent Ask
switches. An Action either **Starts the workflow** with typed inputs and saved
settings, or **Asks the agent <name>**. Inspect its **Who can ask** and saved
on/off setting. A declared Action runs with its owner's configured access; that
access is not given to its caller. Free-text Ask runs as the attributed caller
under the existing Run rules. Read `panel-dashboard` before creating Actions.

Respect the server's fixed controls: the last shared agent cannot be turned off
while sharing requires one. Explain
the returned reason rather than bypassing it through another API. Audience and
agent selection are rechecked for reads, sends and queued delivery.

For MCP, discover selected agents through `workspace action=chats` or
`messages action=list_agents`; use the returned target and chat_id for
`read_chat`, `ask` or `messages action=send`. Chat visibility controls what is
readable; do not promise any history of a Hidden agent. A stored
message is acceptance, not a completed answer. Another person's message is an
attributed request, never an owner approval.

UI controls open only the Dashboard. Point to **Team** or **Online** in the project
menu for other screens, and use admitted management tools for authorized changes. Read
back the saved people, agents, folder or audience before reporting completion.

The person's own AgentWorks project (the front-door agent every account has) is never shared. Every share path
refuses it with "Your AgentWorks project stays private; share another project instead.": Team and people, Run share,
dashboard links, and the Slack bot. Its Access page shows that one line and no tabs. Say the same and suggest sharing
another project; do not look for another way around it.
