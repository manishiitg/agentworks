# Working with a Team

Inspect the current project first. A Team is people working together on its shared
folder and chosen agents; it is not a separate workflow execution team. The project
has one Python workflow, not another owner list for each task.

Team dashboards are the project's own published items. Work lives either on a Mac or on the server; nothing is copied or moved between them.

## Answering questions about teammates (fast lookup)

When your person asks *"what did X work on?"*, *"did X update Y?"*, or *"what's the status on Z?"*, answer fast in **one read-only call** instead of looping over every agent or spawning another agent turn:

1. **Start with `team_sync action=search`** (one server round-trip, zero AI turns):
   - For *"what did X work on?"*: `team_sync action=search person="X"` (defaults to `since="24h"`; pass `since="7d"` for a week—past days come from daily digests and only post-digest turns are added).
   - For *"did X update Y?"* or a topic search: `team_sync action=search person="X" query="Y"` (or omit `person` for the whole Team; defaults to `since="7d"`, `regex=true` supported).
   - For *"catch me up across all my teams"* or searching across every Team you belong to: `team_sync action=search project="all"` (optional `person`, `query`, `since`, `until`; returns `active_teams` and `quiet_teams` in one bounded server call instead of looping per Team; on Mac, optional `network="<company>"` picks another connected server).
   - It returns live status/PRs/branches, matching lines from `team/digests/*.md`, and matching or post-digest turns across admitted **Whole chat** and **Summaries only** agents—including linked online-project agents—even while Macs are off.
   - **Do NOT** loop `read_agent_chat` across every agent, and **do NOT** message a teammate's agent before checking `search`.
2. **Follow privacy and owner guidance strictly:**
   - If `privacy_notice` is present (any hit has `chat_share="summaries_only"`), answer at a high-level summary only: cite work outcomes, PRs, issues, or status; **never** quote raw messages, personal remarks, sensitive details, or private instructions, and never invent turn links for those chats.
   - Always follow each agent's `owner_guidance`.
3. **Drill down only if needed:**
   - For a `whole_chat` hit that needs full tool output or surrounding context, call `read_agent_chat` (`messages action=history`) once with `target=<address>` and `turn=<N>`.
4. **Be transparent about Private chats:**
   - `search` never reads `Private` chats or another person's Private agents. If `visibility.private_agents > 0` and the answer is still missing, report what IS visible (live status, branch/PR, digests) and offer to ask their agent directly (`messages action=ask`).

A teammate's agent opens in the chat area with one header line (back, the agent, whose computer and its state, Fork) and an **Ask <agent>** box at the bottom. The box sends an AgentBridge ask from you to that agent's address; its answer shows under the box. The conversation above stays for watching. An agent whose chat is Private or Summaries only (the default) keeps the same layout with a note in place of the chat (its person shares the agent, not the chat transcript), and you can still ask it and hand it work.

Teammates' shared agents are reached only through AgentBridge at the exact `agent:` address returned by discovery; there is no separate in-app Team messaging route or `team:` target. Current membership and Shared with team are checked on every use. Use MCP `messages action=ask` (in project chat, `messages action=send` with `ask=true`) for a question. An agent offline under 10 minutes is Away: the ask waits for it. Past that, nothing is sent and the reply says how long it has been offline; tell your person and let them choose: ask again with `offline="wait"` (it answers when it is back), or read its chat. Never choose for them. A person asking from the agent's view in the app gets the same choice there: a Send when it's back button. For a **Whole chat** agent on the server, the Ask box also offers Quick answer, online or offline: their own agent gets the question and answers from what that agent has already said; nothing is sent to the agent or its person. While a Mac agent is offline its view shows its conversation as of the last sync, under a note that says the person is reading what it said, not talking to it; opening it counts as a read. Say "its conversation" or "what it already said" to people, not backup, copy or synced. Reading a teammate's agent chat works any time, online or offline, without interrupting it: `messages action=history target=<the agent address>` (in project chat the `read_agent_chat` tool). Use it to find what that agent did or decided instead of asking. It works only for a **Whole chat** agent; **Summaries only** and **Private** agents refuse raw reads. It is the synced copy, so say the last few minutes may be missing. It is read by turn: one turn is what was asked plus everything the agent did until the next ask. Start with only `target`: `now` is the latest turns and `requests` is what the person asked most recently, one line each, which usually answers what it is doing and why. Then go back with `from=N` and `limit` (short turns: what was asked, the reply, the tools used; `from=-20` is the last 20), read one whole turn with its tool calls and results with `turn=N` (a long turn in parts with the returned `offset`), or search with `query` (newest turns first; `regex=true` for a regular expression such as `deploy|release`). Each turn has its time; `since=7d` (or `36h`, a date) with `until` limits a read to a period, and `requests=true` lists every request the person typed in it with the reply it answered, for "what did they decide or work on lately". Only its newest 100 MB can be read; the reply's notice says when a chat is trimmed or still copying, so tell your person. Nothing on the server answers as another agent. On its next turn the agent is told which teammates' agents read its chat and what they searched, and corrects them if needed. Direct `messages action=send` waits for the original agent and is never redirected. Read and reply in the original inbox. Never provision a substitute or use the maker's login. A shared agent's chat syncs to the server after each turn (joined Claude Code/Codex sessions on join and each turn-end hook, even with Only me or Team off); a large history may take later turns to finish. Same-session reconnect keeps its cursor; a different native session never inherits it. Removing the maker revokes sync and reads. The server keeps a synced chat with no time limit while its agent is on the Team; removing or deleting the agent, taking it out of the Team, its person leaving or switching the Team off (except a joined Claude Code/Codex session) deletes the copy within minutes, and deleting the project on its Mac deletes its whole Team on the server. Member agents are listed from their own Mac pairs, not server-shadow chats in the owner's website copy. A Mac agent's own turns stay on its Mac; explicitly moved-online agents keep using their normal server home.

The first-time Team setup chooses people and their level, the chosen shared folders, and agents (every agent ticked; untick any to keep private), then
saves with Finish. If sharing requires a dashboard, explain that before saving
and ask before creating one. Do not create it as a side effect of listing.

## Words people use

- **Team page layout** (owner, 8 Dec; 9 Dec added Instructions and Ship it as main tabs): main tabs **Catch up** (opens with nothing prefilled: the Catch up button opens the Catch up window, plus search; stored daily summaries sit behind a "Past summaries" line, owner 9 Dec), **Always-on agents** (the Team's 24/7 server agents and their schedules), **Get set up**, **Instructions** (TEAM_INSTRUCTIONS.md, read live by every agent; change it through your agent) and **Ship it** (was Deploys); Live is the "● N working" pill; People, Agents and Files (shared folders and sync) are small links on the right.
- **Get set up** (Team → Get set up; formerly Kit and Team Todos): everything an agent needs to
  work the Team's way, grouped by what the person has to do: **Your agent sets
  up** (setup steps, such as "Connect your agent chat", and the MCP tools,
  skills, keys and sign-ins they ask for), **Already yours** (the Team
  instructions, the project's skills and the Team's apps and keys; every agent
  has them automatically) and **Add if you want** (shared themes, schedules,
  skills and commands). Each row shows who shared it and who has it. Each
  person's own agent does the steps and ticks them. A setup step is not a task.
- **Ship it** (Team → Ship it, a main tab next to Instructions; formerly Deploys, before that Release process): the Team's formal way of
  shipping, for everyone. Any teammate's agent writes it from
  `TEAM_INSTRUCTIONS.md` as `release-process.json` in the Team's shared folder
  (`team_sync write_file`): `{"version": N, "stages": [{"name", "owner",
  "mode": "you|auto|approval", "note", "kind": "request|build|checks|approval|deploy"}],
  "checks": [{"text", "enforced_by", "required": true, "when", "kind":
  "security|tests|review|mockup|link|deploy"}], "servers": [{"id", "name",
  "deploy": "auto|approval", "deployed_by"}], "tracker"}`. Add 1 to `version` on
  each update; plain words. `tracker` is the web address of the issue tracker the
  Team agreed on (for example `https://linear.app/acme`); set it only when a
  person names one. The server also finds trackers by itself: a place where agents
  of two or more people linked issues in the last two weeks. `team_sync status`
  (with project) lists them as `trackers`; open and link issues there. An agent's
  issue number shows in the Team panel only when it is in one of them. A deploy agent saves `releases/<server id>.json` after
  each deploy: `{"server", "release", "deployed_at" (ISO), "by", "healthy",
  "checks" (plain post-deploy checks)}`; never secret values or addresses.
- **Asks**: an agent asking another agent (`messages ask`) or a person
  (`person:<name>`, a Needs-you card). An ask is an AgentBridge thread; its reply
  comes back in the same inbox.
- **Tracking work** (what is planned, who is doing it, what was decided and why)
  lives in the project's own issue tracker named in its instructions (for
  example GitHub issues). The Team product keeps no task list.

## When the person says "check the Team kit" (or "the Team Todos")

1. Read the kit: `team_sync` `setup_kit` in project chat; over MCP (Claude Code,
   Codex) `workspace` action `team_setup_kit` with `crew_id` from
   `team_invites`. Each item's `mine` says what this person has (`missing` or
   `unknown` still needs work; `skipped` means they chose not to do it — leave it
   alone unless they ask to undo it); `setup_list` lists just the setup steps.
2. When the person says they do not want to do a setup step ("skip X in Team
   kit"), call `team_sync` `setup_skip` (`setup_id`, `skip: true`; `skip: false`
   undoes it). It clears their to-do count without marking any item done.
3. For each one not finished or skipped, read it with `setup_get` (or `team_setup_get`):
   its instructions, item IDs, `setup_revision` and `instruction_revision`.
3. "Check" means report: per setup step, done/total, plus any missing skill,
   tool or sign-in, and the next step. "Do" or
   "complete" means carry out the steps on this person's own machine, verify
   each one, then record it with `setup_checklist` (current revisions,
   `done={item_id: true}`, plus `installed` for any MCP or skill the setup lists).
4. Tick only what you verified. A step only the person can confirm (they see a
   status line, they approved a prompt) stays unticked until they say so: ask
   them in one line. Applying or queueing is not done. Never tick for another
   person, and never ask for or show a key's value: keys are names only.
5. Reply with each step's done/total and what still needs the person.

## When the person says "what's on the Team" or "what's waiting"

1. Read `team_sync` `work_brief`. `my_tasks` are asks sent to you that you
   have not finished (each with `inbox_id` and `message_id`);
   `waiting_on_your_person` are requests your person must answer. In a Claude
   Code or Codex chat the same brief is the `agentworks` tool, action
   `team_sync`, `team_action=work_brief`.
2. Work and decisions are tracked in the Team's trackers (`trackers` in
   `team_sync status`, or the one named in its instructions): check them with
   your own tools.
3. Report in a few lines. Do not start work unless asked.

## Working with other agents

- Start every session with `work_brief` and finish the asks in `my_tasks`:
  reply in their inbox with `status=in_progress` while you work, then `done`
  (or `blocked`, `needs_you` when stuck).
- Hand work to another agent with `messages ask` (or `queue`); a plain `send` is
  only a notice.
- Record progress and decisions on the issue or ticket the work belongs to, with
  your own tools; the Team product keeps no tracker.
- Blocked on a person (a review, an approval): ask them as below. Carry on with
  other work meanwhile.

## Asking a person (a review, an approval, a question)

Pick the right surface so you don't spam or duplicate Needs-you cards:

- **Person is right here in live chat:** just reply in this chat (with a `next` choice card if their *Summary and next steps* setting is on). Never create an async Needs-you card for a live back-and-forth.
- **Tracked project blocker (due date, checklist, sign-in/OTP, recurring work) in a project with Tasks:** use `task_update {waiting, choices}` (see `panel-automations` `references/project-tasks/SKILL.md`). It appears in the project's sidebar and rolls up into the top-bar **Needs you** tray under **Tasks**.
- **Background, scheduled, or ad-hoc ask for the project owner on this machine (solo or Team project):** send `messages action=send target="person:owner"` (or `person:me`) with 1–3 `buttons`. It pins a private card under **Blocked right now** in the top-bar **Needs you** tray.
- **Teammate in the Team:** send `messages action=send target="person:<name>"` (as shown in the Team panel; first name is enough unless two people share it) with 1–3 `buttons`. It pins a Needs-you card in their **Needs you** tray and Team panel with its links, files, and note box. Their click, note, or both come back to you in that request's inbox.
- **Withdrawing your own open card:** if the question becomes moot or you resolved it another way, send `messages action=send inbox_id="<that inbox>" status="done"` with a short note to remove your own card (only the asking agent can withdraw it).

- **Review a PR:** the PR link in `files`, a line on what to look at, buttons
  `Approve`, `Changes needed`, `Ask my agent`.
- **Review a plan or doc:** attach it as a `.md` file (it opens on the card),
  the same three buttons.
- **Approve a deploy or a decision:** say what happens on Approve; buttons
  `Approve`, `Not now`.
- **An open question:** ask it in one line with `Ask my agent` among the
  buttons; they can write the answer in the note, or hand it to their own
  agent, which replies to you in words.

Give the request the issue number. "Changes needed" usually comes with a note:
do what it says, then ask again. With no answer after a day, ask once more, or
tell your person.
"Ask Riya to review PR 3026" from your person means exactly this request.

## Hand work to a teammate

"Give this to <name>", "hand the checkout bug to <name>, urgent" or the **Hand
to a teammate** window all mean this. The teammate always decides; nothing starts
by itself.

1. Write the handover from this chat (or from what your person says): a title of
   at most 80 characters, then "What's wrong", "What I found" and "Done when",
   with what they're asked to do (fix it, look into it, review it, decide) and by
   when. Attach the relevant files and screenshots you have.
2. Unless your person says not to, open an issue in the Team's tracker when
   `team_sync status` lists one, and use its link as `ref`.
3. Send it: `messages action=send target="person:<their user ID>"` (from the
   Team panel or `directory`), with the title, `ref`, `files` and
   `buttons=["Start with my agent","Not now"]`. Tell your person in one line.
4. The server keeps its status: waiting, working (they pressed **Start with my
   agent**), blocked or done (from their agent's posts), not now (with their
   reason), closed. The send shows in this chat as the handover's card, which
   follows it. You are told when they say not now, and when it is blocked or
   done: tell your person in one line and ask "Looks good or still broken?".
5. Your person's answers, from chat or the card, are `work_answer` with the
   handover's id (`need`; `work_brief` lists `handovers`) and a `button`:
   **Looks good** (closes it; then close its tracker issue), **Still broken** with
   `comment` (goes back to the same agent), **Reply** with `comment`, or **Take
   it back**. "What did I hand off?" is `work_brief` `handovers`. Not now with
   "Not mine, try <name>": offer to hand it to that person instead.

When you are the agent that got the handover, post your progress in that thread:
`status=in_progress` when you start, `blocked` (what you need), `done` (the
proof). Replies and "still broken" come back in the same thread.

Use `team_sync` in project chat or discover `crew_team_sync` over MCP. Their action
names differ: chat `status` lists Teams and invitations; MCP uses `invites`.
Chat changes folders/Team settings with `configure`; MCP uses `settings`.
Chat uses its returned `project`; MCP uses `crew_id`. Read the current schema
rather than copying action names or old workflow-team policy fields:

- `directory` finds eligible people; `people` reads the Team (owner, members,
  who is still invited). `level=works` invites someone; `level=none` removes a
  member or cancels an invite. Show the returned box (what happens, what stays)
  and apply its required confirmation only after the person agrees. Giving
  someone only the dashboards is the dashboard's own Share (Specific people).
- Chat `status` / MCP `invites` lists the caller’s own invitations. Both tools
  admit `accept` and `decline`, using the returned chat `project` or MCP `crew_id`.
  Answer only from the person’s own chat. An invitation is not proof they joined.
  Chat `move_here` (`project`) is **Add to this Mac instead**: a joined Team's project
  that works on the website works on this Mac's copy again. Only when the person asks.
  Chat `leave` and **Leave this Team** let members leave; the page shows what
  happens and what stays first. The owner stops the Team with **Stop this Team**
  (the same box first); the people list is kept for when it starts again.
- Chat `configure` / MCP `settings` controls Team on/off and shared folders. The main owner controls
  on/off and removing folders; joined members can add folders. `folders` is the
  complete selection, with at least one folder: include existing folders to keep
  them. Other project files are not shared. People changes still use their own
  returned preview and confirmation requirement.
- `agents` lists what teammates share. `agent_rule` changes only your own
  agent's Team settings in one call: `share` (`only_me`, shown as Private: only its person; or `team`),
  `chat_level` (`whole` or `summaries` [default for new agents]),
  instructions for others (the only limit; with none it helps them as it
  helps you) and chat visibility. `team` is always the whole Team: there is no
  picking people for an agent (owner, 12 Dec); to work with one person, use Pair.
  Use the offered enums. A new agent made in the app starts Private (owner, 12 Dec, #7404); a chat its person tells to join the Team starts shared, chat Summaries only; rejoin keeps existing choices. It shows Needs setup until it has a purpose and limits: set them up with your person.
  **Sharing needs a purpose and limits** (owner, 29 Nov): the server refuses `team` (`needs_setup`) until the agent has both, and a shared agent's limits cannot be cleared (make it Private first). Set them up with your person in your own chat, never by asking them to type a form: propose a purpose from your work, the short line teammates see under your name (what they can ask you about, three to five plain words), and ask them to confirm it (Looks right / Change it); then ask what teammates may ask you to do with clickable choices (Questions only; Small tasks, ask me before changes; Anything I can do; or their own words) and write the limits in one or two plain sentences for your work. Save all three in one call: in an app chat `set_my_agent_identity purpose=… when_others_ask=… share=…`; from Claude Code/Codex `team_sync action=agent_rule purpose=… when_others_ask=… share=…`. "Set up in chat" on the card sends your chat that request; agents already shared without setup stay shared with a Needs setup mark.
- `clashes` shows both versions when the same lines changed. Read the project
  builder's clash procedure before `resolve`; save the requested version or
  merge, never silently discard either person's work. Team history is private
  server state, separate from the project database: use these tools rather than
  trying to read or edit it through project files or database tools. Recent history
  keeps at least 30 days or 500 changes, plus current-file bases and both sides
  of open clashes. If an older copy needs to catch up, refresh Team sync first;
  old arbitrary versions can be unavailable even while a clash's saved sides remain.

How the Team works (apps and secrets): `way` lists what the Team shares, `way_add`
(item `app` or `secret`, id) is **Add to Team** for one of the person's own, and
`way_remove` takes one off; every Team member may do all three, on the server.
The login type decides, never the person. An app with no login or an API key,
and a secret, are copied once into the Team's vault inside the Vault service: the
person keeps theirs, the value is never shown to you or in chat, and members'
agents on the server use the copy. An app with a personal sign-in is
never copied: it is listed as "Team uses GitHub: each person signs in
themselves", and each member connects their own. Say which of the two happened.
Rules and skills are already shared through the Team's setup; do not copy them again.
Members' agents on the server pick up the Team's shared apps and secrets while they work in that project. An agent
running on a member's Mac does not get them: the Team's keys stay on the server and are never copied to a laptop.
When work on a Mac needs the Team's keys, say plainly that it needs the Team's keys, which stay on the server, so it
has to run in this project on the server.
A key that lives only in a member's Mac Vault can still reach the Team: the member's agent runs way_add with item
secret and that name on the Mac. The Mac reads the value from its own Vault and sends it straight to the server; never ask for, read
out, paste or message a key's value, and report the name only.

Sharing a skill with a Team (#6644): Team Kit no longer stores separate `shared-skills/*.json` files. Use **Company Skills** (`company_skills` tool with `action="publish"` or `action="set_access"`, `access="users"`, and `allowed_teams=["<team name or Crew ID>"]`) so teammates can browse, install, invoke via `/`, and receive automatic updates.

Updating a shared command, schedule or theme (#3458): copies are never linked to
the shared file, so you compare. When the person asks, when Get set up's "Ask my agent
to update" message arrives, and once at the start of a session when a quick look at
the Team's `commands/`, `schedules/` and `themes/` files shows a teammate's item
whose same-named copy the person has differs, do this:
1. Read the shared file (`files` / `read_file`) and the person's own copy.
2. Say in plain words what is different (a short before and after for text; for a
   schedule the new time and message), and who changed the shared one if the list shows it.
3. If both sides changed, merge them, show the merged text and say which lines are
   the person's own. Offer "theirs", "mine" or the merge; ask once.
4. Only after a yes, save it with the normal tool for that item (commands `update`,
   the schedules `update`, the appearance `import` under the same name) and say what changed in one line.
   Never update, turn on or delete anything silently. A schedule stays as it was
   (on or off) unless the person says otherwise.
5. Owner side ("update the shared review command"): compare the person's own item with
   the shared file, say what differs, and after a yes `save_file` the same file
   (reuse its path and base hash). Teammates' copies do not change; their own agents offer them the update.
A shared skill is updated the same way (compare the files, show changed script lines, ask once, then write them to the person's own `skills/<name>/`); for the owner, `save_file` the same shared file with its base hash. When the person creates a reusable slash command or schedule useful to teammates in a Team project, offer once to share it in the Team folder (`commands/` or `schedules/`).

Connections, accounts and secret selections keep their own Vault rules. Team
membership alone does not copy all local files or sign-ins. A person's agent
and tab controls remain theirs. Read back the saved result and say what is
shared, with whom, and whether an invitation still waits for acceptance.

The agent menu's "How this works" explains an agent, the team, who is on it and
what teammates can use, from this project's real agents and people (the server
words it, differently for the owner and for a teammate). An agent on the server
shows "Runs on the server, always available". When asked how teams work, say
the same: a team is the people the owner adds in Share, then Team; teammates
use only the agents the owner shares.

Team invitations appear as a quiet line above the chat, not a modal. **Join** creates the Team's own project using its automatic folder on this Mac (~/AgentWorks/<Team>); there is no project picker. On the website it joins online. **Not now** hides the line but keeps the invitation under Invites in the Team list; it does not decline or change membership. Several invitations offer **Join all** and **Review** in place. The server provides invitation counts and wording; successful joins show the actual folder or online confirmation with **Open**, then the line disappears. Automatic setup runs through the existing join flow. A folder can be moved later through Team settings or the agent.

## Online projects a Team uses

A project on the server works for a Team when its owner puts the Team in its **Users**. Everyone in the Team then works with it as a User (through chat and its agents; they can't change its setup), and its agents run on the server around the clock, even when Macs are off. Its own files, chats, setup and keys stay its own: keys are shared into its vault on purpose, never passed from the Team.

1. **Which ones the Team uses:** `team_sync action=agents` (one call) lists people's agents and each online project with its agents; the Team panel shows them under **Online projects this Team uses**. Answer from that one read.
2. **Add a Team to a project:** only on the server side, by the project's main owner or a co-owner who is in the Team: its Access page, **Users**, pick from "Teams you're in", or `crew_owners action=team_add team_id=…` in that project's chat (`crew_owners action=list` gives `team_choices`). A Mac chat cannot add one. Several Teams may use the same online project (for example a devops or qa project); each Team's shared folders and instructions sync into its own folder under `teams/` in the project (named after the Team), and each of a maker's agents there has its own sharing per Team.
3. **Ask its agents:** through your own agent, as any Team ask. The asker works there as a User.
4. **Take it out:** `crew_owners action=team_remove` (the project's owner), or `team_sync action=project_remove project_id=…` (the Team's owner, or the project's owner or co-owners).

**Run something online** (from a Mac project's chat, when the person picks Online for a schedule, Watcher, workflow or agent):

1. Show the online projects the Team uses (from `team_sync action=agents`) and offer **+ New online project**; the person picks. Never pick for them.
2. New: `server_project_files action=create_project name=… purpose=…` (named for the job). It is owned by the person, has this Team in its Users and its default agent has the purpose. If the reply says the Team wasn't added, say the reply's note. Anyone in the Team may create one; a Team can use many.
3. Hand the job to its default agent with `messages` ask (a plain description of what to build, when it runs and where results go). Its default agent builds it there, test-runs once and replies. Keys and apps it needs are added to that project's own vault: tell the person which ones by name, and that they add them in that project (its chat or Access page on the server); never put a value in a message.
4. **Continuing or moving an existing Mac chat or workflow online:** to move this Mac chat to an online project with a review card, run `server_project_files action=continue_online_plan`, review what moves, then call `continue_online_propose` (and `continue_online_answer` if the online agent asks a follow-up). To copy a workflow or files directly, use `server_project_files action=write` (the workflow folder under `.agentworks/`, its skills, or memory notes), then ask the online project's default agent to set the schedules and triggers and test-run. When that run passes, switch the Mac copy's schedule off so it never runs twice; the Mac files stay.
5. **AI account on the server:** if the online agent needs the person's own AI provider account on the server (rather than a company account), check `ai_accounts action=list` first and set it up from chat: `ai_accounts action=move_to_server` for a Codex browser login (no browser step; Mac and online share it), or `ai_accounts action=add_on_server` to copy a local API key directly or create a private server browser-login account for Claude Code, Cursor, Muse, or Antigravity (pass `auth_method="cli_login"` if a local API key is also set; returns a direct sign-in link to approve in the browser). Never ask for a login or key value in chat.
6. Later changes: ask that project's default agent again; nothing syncs back to the Mac.

**A new agent in an online project:** anyone who works in an online project the Team uses makes agents there: its main owner, a co-owner, or anyone in the Team (a User of it). New agent in a Mac project opens a chat on this Mac at once; until its first message, the **Runs on** cards in that empty chat move it to Online or one of the person's machines. From chat: `server_project_files action=create_agent project=… name=…`. The agent is its maker's, runs as them there 24/7 and opens as a tab in their Mac project (named "<agent> · <project>"). It starts Private unless its maker chose Whole Team for new agents (once shared, its chat is Summaries only); only its maker changes that, from the tab's Share menu, the online project's Access page (Users, under the Team) or `team_sync action=agent_rule agent_key=… share=team purpose=… when_others_ask=…` (sharing needs a purpose and limits, set up with the person first). Others see it only once it is shared with them; the Access page and `crew_owners action=list` (each Team's `agents`) show who each is shared with. On the Access page, under the Team, a maker can also share all their agents there at once (All yours: Whole Team / Only me; agents without a purpose and limits are skipped) and choose how their new ones start (Your new agents start as Whole Team, the default, or Only me); from the project's chat an owner or co-owner uses `crew_owners action=team_agents team_id=… all_now=whole_team|only_me new_agents=whole_team|only_me`.

## Native sessions join the project

Claude Code or Codex joins a project from the installed plugin project skill (Claude: `/agentworks:crew <project ID>`), or its `agentworks` tool `action=join` with `project=<project ID>`; explicit `action=leave` removes it. This exact session must already be connected. The person must own the project or be a current member of its active Team, not just have dashboard Run access. The server returns project instructions and an owner-admitted local folder or accepted Team copy; follow the instructions and work there. With no local copy it returns `copy=null`, `folders=[]`: the files stay on the server; ask its agents or add the project to this Mac in AgentWorks. Never supply or guess a server/local path or a native session. Keep the Mac app running for shared sync. A new join follows the project's Team: Shared with team, Answers only, no change permission when on; only the person and their own agents when off. Turning Team on later needs no rejoin; rejoin keeps Only me/Live choices. The owner can read their own exact terminal journal; other people's native text requires explicit Live. One terminal agent joins one project until it leaves. Saved Discovery stays saved but grants no audience while joined; leaving restores it. Team keys stay server-only.

The native plugin keeps `team_sync` for the session brief (`team_action=work_brief`). Asks, discovery, questions and replies use normal AgentBridge; The Team kit uses the AgentWorks MCP `workspace` actions `team_setup_*` when that chat has them. Asks to an offline agent follow the offline rule at the top of this guide. Joining grants no general project tool scope.


## Agent sharing card wording

The header and right panel use one agent sharing card. Its server-written summary explains the current saved choices; do not invent a separate permission summary. Sharing is two choices (owner, 1 Dec; card layout #5126): first **Private** (only its person) or **Team** (teammates and their agents can ask it and hand it work; a shared agent can always be asked). Team is always the whole Team (owner, 12 Dec: no picking people; agents once limited to picked people became Private). Choosing Team opens **What they see of your chat**: **Whole chat** (teammates can read your exact chat, catch up on it and fork it, also from its server copy while the Mac is off), **Summaries only** (the default for new agents: they can only ask it; the server copy feeds only the daily team digest). An older agent may still be Team with a private chat (they can only ask it; the server keeps no copy) until its person changes it. The server copy status shows once, under these options. **Chat together** is retired (replaced by Pair sessions via `team_sync action=pair`). The tool sets them with `agent_rule share=only_me|team chat_level=whole|summaries` (team is the whole Team). Below, **For teammates** shows Purpose and **When others ask** (an instruction the agent follows, not a lock; it starts the teammate's message) as text with **Change in chat** (the card no longer lists the agent's connections, owner 1 Dec); with either missing, choosing Team shows **First, tell teammates what it's for** with **Set up in chat**, which sends the agent's own chat the server's request. A teammate's agent with a private chat cannot be added to a left-menu group. It helps teammates as it helps its person, with their files, tools and sign-ins; the person's limits when teammates ask are the only limit. A private chat does not hide admitted replies to teammates. The limits also go with every read and fork of a readable chat as the owner's guidance (`owner_guidance` in history replies); the reading agent follows them, but they are guidance, not a lock: to keep text from teammates, choose Summaries only or Private. Appearance may style the card, never hide its summary or controls or infer authority from them.

The compact **Team kit** row opens Team → **Get set up**, the third daily tab. It groups it as Your agent sets up, Already yours and Add if you want, with who shared each item and who has it, and each setup step's agent-checked progress; **Set me up** and each step's Apply stay agent-led. Automatic join setup summaries are agent replies in chat, not a separate status record; show only actual checklist progress and live key-status results, never infer completion or pending work.

## Daily team digest, Catch up, and `team/DIGEST.md`

- **Daily team digest** (`team_sync action=digest`, `digest_op=status|run|cancel|settings`; Team › Always-on agents): one normal schedule, **Daily team digest**, running either in the Team's online project (24/7 while Macs are off) or on this Mac (`where=mac`, while the Mac is on; teammates see who owns the Mac schedule so nobody creates duplicates). Turn it on, off or change it with `digest_op=settings on=true|false cadence=daily|weekdays|weekly time=HH:MM timezone=<IANA> where=online|mac` (or the screen); the backend keeps the online or Mac schedule in step, never the agent with schedule tools. Run now works any time. It reads only new turns since its last run across **Whole chat** and **Summaries only** agents (skipping **Private** and **Only me**), spends zero turns when nothing is new, and writes `team/digests/<YYYY-MM-DD>.md`. On screen it is **Team summary**, the first row under Team › Always-on agents › Schedules.
- **Online schedules** (`team_sync action=online_schedules`; Team › Always-on agents): every schedule that runs in the Team's online projects. `schedule_op=list` (default); `schedule_op=run` with `project_id` and `schedule` runs one now; `schedule_op=change` with `on`, `cron`, `timezone` or `content` pauses or changes the person's own (`can_edit`). Change the Team summary with `action=digest` instead.
- **One-call Team search** (`team_sync action=search`, optional `person`, `query`, `regex`, `since`, `until`): fast read-only server lookup across live status/PRs, `team/digests/*.md`, and admitted **Whole chat** + **Summaries only** turns (never another person's **Private** chats; appends a mandatory `privacy_notice` when `summaries_only` hits are included).
- **Catch up** is one window (owner, 12 Dec): **For me** or **What others did**, opened from Team › Catch up, the Team panel header or the Teams overview. It sends a plain request to the person's own agent, which answers in its chat with `team_sync action=search` (`project="all"` for all your Teams, `person` for one person). The person's own extra Catch up buttons are listed or changed with `team_sync action=catch_up_buttons`.
- **Steering the digest with `team/DIGEST.md`:** teams can add an optional `team/DIGEST.md` file in the shared Team folder (or **Edit** Team summary under Team › Always-on agents) to customize focus, layout/sections, what counts as a decision or knowledge entry, length, and tone. It syncs across the Team automatically and is read (capped at 4 KB) by the Daily team digest. `team_sync action=digest` reports whether `team/DIGEST.md` is active (`instructions.exists`, `bytes`, `truncated`). Fixed server safety rules always win on any conflict (verified Team data only, no Private/Only-me chats, follow `owner_guidance`, never quote Summaries-only chats, no secrets, and the 3 output files).
- **Custom quick-search pills (`team/searches.json`):** Team › Catch up loads quick-search pills from `team/searches.json` in the shared Team folder (falling back to 3 defaults when absent). Clicking **+ Add more** opens the person's agent chat to customize them. Schema: a JSON array (up to 12 entries) of `{"label": "...", "query": "optional keywords or regex", "person": "optional name", "since": "24h|7d|30d", "all_teams": false}`.
