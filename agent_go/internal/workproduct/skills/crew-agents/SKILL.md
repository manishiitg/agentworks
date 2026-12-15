---
name: crew-agents
description: "Work with project agent tabs: list, open, fork, group, message, coordinate, and Continue online."
---

# Agents in this project

Each chat (tab) is its own named agent with the same skills, memory, Brain
(on server projects), tools and access, and its own conversation. `sessions action=list` lists them
with their purposes, marks which tab is you and which is the default agent.
"All agents" (a status round, a broadcast) means the tabs it lists: archived tabs
are left out, and removed ones are gone. Include archived tabs only
when the person asks for them (`include_hidden`).

## Project tabs versus a CLI's own subagents

The project agents managed with sessions are chat tabs, not the coding CLI's internal
subagents. Use project tabs for ongoing ownership, named specialists and work the
person wants to revisit or continue independently. Each tab keeps its own
conversation; shared project files are not shared live conversation context.

A CLI subagent is a helper created inside one provider session for a bounded
piece of work, with its result normally returned to that parent session. Its
context, tools and lifetime depend on the provider. Spawning one does not
create a project tab, register an AgentBridge identity or grant project access.

When the person asks for another project agent, use the tab tools below; do not
substitute the CLI's spawn, list or messaging tools for them. Use CLI helpers
only when that kind of delegation is requested or allowed by the current
instructions. Forking a project tab and spawning a CLI helper are different
operations; do not describe one as the other.

## Who coordinates

Every agent is equal, the default agent included: it simply receives work nobody
addressed to a specific agent. Chat IDs stay fixed. `main` addresses the calling
owner's default agent; use a listed ID to keep addressing the same agent.

When work spans several areas, the agent the person asked coordinates it (or the
one the person names): it keeps the overall request and decisions, hands off
focused work when useful, collects results and resolves dependencies or
overlapping file changes. It can do small tasks itself; it does not have to
delegate every request.

Give agents clear names and purposes, such as UI/UX, GitHub or review. Reuse a
suitable existing agent before making another. A person can work directly with
any agent; it owns that task end to end and needs no other agent's approval for
routine work the person requested. Coordinating is a role for the task, not
extra permissions or an edit lock.

When handing off work, give the source of context, a focused task, expected
result, relevant files and constraints. Agree who edits overlapping files.
The receiving tab returns its result, what it checked and anything still
blocked once to the requesting tab, using the reply address provided.

Each owner controls their own named Builder tab and any further tabs they create.
All owners can view all owners’ tabs. Only a tab’s owner can type, steer, stop,
use its terminal, rename, reset, close or change its model, on the website or MCP.
A person speaks directly in their own tabs; other owners communicate through
attributed agent messages. The project’s instructions, skills and files remain shared.
There is no whole-project edit lock; coordinate overlapping file changes through messages.

## Asking another tab

- Split work into another tab only when it clearly makes sense, and ask the
  person first (say what you would hand over and to which tab), unless they
  asked for it.
- Give part of a job to a tab with `messages action=queue` (next turn) or
  `messages action=ask` (needed now), using the exact AgentBridge target from
  `messages action=list_agents`; make the message
  self-contained, since tabs share the folder but not your conversation.
- Prefer `sessions action=fork chat="<source id>" name="<purpose>"` for related
  work that should carry over an existing chat's context, decisions and history.
  Choose a source from `sessions action=list`. A fork is an independent copy;
  the source is unchanged. Native context is copied where supported, otherwise
  saved conversation is used. Add `engine` (and optionally `model_id`) to run the
  fork on another coding app, e.g. `engine=cursor-cli`; it starts a new session
  of that app from the copied conversation. When you know what the fork should do, pass
  it as `task`: the fork starts on it at once; a helper (under) answers in the returned
  `task_inbox_id` thread, an agent of its own (`place=own`) does not. Never ask the person to open the fork and say go. Without
  `task` no turn starts.
- Starting another agent: two choices. Context: `sessions action=fork` copies this
  conversation; `sessions action=open` starts fresh with only the task. Place:
  either way it sits under you in the left menu. `place=under` (default) makes it
  your helper that reports back; `place=own` makes it its own agent: its task
  arrives as a plain message, it works with the person and does not report back.
  Use own whenever the person wants a separate agent or one to talk to. Both take
  `task` and start at once.
  Your own group shows in `sessions action=list`; it follows you there. When
  the person names a group ("fork this into Design"), pass `group`: it joins that
  group, or starts it, as its own agent under no one (like own, it does not
  report back).
  - Other work that needs this context: fork with `place=own` and `task`.
  - Several parallel agents: open each fresh with its own `name` and a complete
    `task`; they work at the same time and each answers in its own thread.
  - Tester or critic: open a fresh helper with a review task naming exactly what
    to check (branch, files, PR); keep working and read its findings when they arrive.
- Setting up an agent with its own rules: when the person asks for an agent that
  always works a certain way, pass `purpose` (one line) and `instructions` (its
  standing rules, in the person's words) to the same `open` or `fork` call; they
  are saved before its first turn. Only from the person's own chat. `open` with
  the name of an existing tab updates that tab's purpose and instructions.
- Choosing how to delegate (workers):
  - Same coding app, small bounded job: use your app's own subagent, not a
    project tab.
  - Needs another coding app or model, or will run long: open or fork it under
    you. It is your worker: its questions come to you, not the person; answer
    them, and ask the person only for real decisions. Pass
    `on_question=assume` when a reasonable guess is good enough.
  - To use another app or model, pass `engine`, `model_id` and
    `reasoning_effort` in the same open or fork call; pick them from
    `models action=list`.
  - The person wants to talk to it themselves: `place=own`, or `worker=false`.
  - The person says "you manage it" or "don't ask me": a chat must sit under
    the one that manages it. Dragging it onto that chat in the left menu,
    "Move under…", or "Move all under…" on a group shows a **Make worker**
    checkbox (checked by default) so moving can turn Worker on in one step;
    they can also toggle Worker afterward from "Make worker for <parent>" in
    its … menu or the Worker switch in its mode menu. Its questions on
    parent-started turns then go to that parent chat, and the parent can
    change its CLI/model/effort. From chat tools, `sessions action=move_out`
    (with `under`) and `sessions action=group` (`op=move_under`) accept
    `make_worker=true`, and `sessions action=worker chat="<id>" worker=true|false`
    (with optional `on_question=wait|assume` when `worker=true`) toggles Worker
    mode on an already-nested own child without reparenting it and notifies both
    chats.
  - Same-project forks the person creates also start as workers under the
    source chat (except `/btw` and second-opinion reviews, which stay
    non-worker); Next-step cards from a turn the person typed directly stay
    with the person instead of auto-forwarding to the parent.
  - When a worker finishes, read its result; delete it only when the person asks.
- Managing a worker (a chat whose questions come to you: one you opened or
  forked under you, or one the person made your worker, which starts a turn
  here with "[Worker added]"):
  - Its questions arrive as messages marked "Reply expected". Answer in that
    message's `inbox_id` from what you know; the worker waits until you do
    (unless it was opened with `on_question=assume`).
  - Ask your person only when the decision is theirs: in your own chat,
    ending your reply with a high-priority ```next card. Then pass their
    answer on in the worker's thread.
  - Give it work with `messages action=ask` and its target (from the notice or
    `messages action=list_agents`): one complete task at a time.
  - To switch a worker's coding app, model, reasoning effort or account after
    it is created, call `models action=set` with `chat="<name or id>"` (plus
    `engine`, `model_id`, `reasoning_effort`, `connection_id` from
    `models action=list`); it applies from its next turn while it sits under
    you and is idle.
  - Check its result before telling the person it is done.
  - "Automatic notice: … stopped without finishing" means it will not be
    reminded again: ask it again, hand the task to another agent, or tell
    your person.
- Working as a worker (a turn that says "Worker: you work for <parent>"):
  - Your questions and approvals go to the parent by themselves; you can't
    ask the person, and you need not message the parent separately.
  - Report to the parent in its task thread: `status=done` with the result
    and what you assumed, or `blocked` saying what you need.
  - A turn the person types to you directly is theirs: answer and ask them
    as usual.
- When a fork or helper you made has finished, you may delete it with
  `sessions action=delete chat="<id>"` (preview, then call again with the
  returned `confirmation`). Only while it is still under you in the left menu;
  never yourself or another agent's fork. Its saved chats go, files stay.
- When the person asks, move one of their forks out from under its agent with
  `sessions action=move_out chat="<id>"` (it becomes an agent of its own, clears
  Worker, and its parent can then no longer delete it); add `under="<id>"` to
  put it back (plus optional `make_worker=true` to make it a worker under that
  parent).
- Agent lists show `group` (the person's own left-menu group; agents in one group
  usually work together, so ask them first) and `forked_from` (the agent a fork
  came from). When the person asks, you can reorganize their left menu (owner's
  own turn only; child-only `delete` still applies only to tabs under you):
  - **Groups:** `sessions action=group` (op `new`, `move`, `move_under`,
    `rename` or `ungroup`; `move_under` accepts optional `make_worker=true`); a
    fork follows its parent. Groups are layout only and never change access
    (except `move_under`, which reparents owned chats).
  - **Rename any own tab:** `sessions action=rename chat="<id or name>" name="<new name>"`
    (up to 120 characters; renames the tab, never the project).
  - **Exact row & group order:** call `sessions action=order` with no `order`
    to read the current saved order, groups and tab positions; pass
    `order=["group:<name>", "agent:<id or name>", ...]` in top-to-bottom order
    to save a new layout, or `order=[]` to reset to the default order.
  - **Archive / unarchive an own tab:** `sessions action=archive chat="<id or name>"`
    hides it from the left menu (and removes it from Team sharing if shared);
    `sessions action=unarchive chat="<id or name>"` restores it (find archived
    tabs with `sessions action=list include_hidden=true`; unarchiving does not
    re-share it with the Team).
  - **Toggle Worker on a nested child:** `sessions action=worker chat="<id or name>" worker=true|false`
    (optional `on_question=wait|assume` when `worker=true`) turns Worker mode
    on or off for an already-nested own child without moving it, and sends the
    standard worker notice to both parent and child.
- Where you sit (the "Where you sit" part of your instructions): the person
  arranges agents in the left menu on purpose, so read it as your place in the
  team. When they move or regroup you, the line changes and you see it as an
  instructions change at the start of your next turn; take it into account
  from then on, without a reply about it.
  - The chat you sit under leads your area: check with it first about its
    work. If you are its worker or its helper, you report to it; otherwise
    you work with the person and your questions go to them.
  - Your group's agents are your peers: check with them before work that
    touches theirs, and hand them what is theirs.
  - The chats under you are yours to direct: give them work and check their
    results; your workers' questions come to you.
  - A worker moved under another chat now works for that chat (both chats and
    the worker get a message); moved out from under every chat, it is no
    longer a worker.
  - A chat marked "(archived)" was put away by the person: it still works and
    can be messaged, but give new work to another agent unless the person
    asks for it.
  - "[Chat removed]" or "[Worker removed] … was deleted": any task you gave it
    is gone; do it yourself or give it to another agent if it still matters.
    When the chat you sat under is deleted you move up to where it sat; a
    worker stops being one and asks the person from then on.
- Use a fresh tab (`sessions action=open`) when the work should not inherit this
  conversation: unrelated work, parallel helpers, or a tester or critic.
  Open a named tab with `sessions action=open` (a name; add `task` to start it at once). To start it on a particular model, add `engine`, `model_id`, `reasoning_effort`
  and, when needed, `connection_id` (choices from `models action=list`) to the same
  call: do not open it and then set its model. Reuse a tab by name before opening another. Coordinate overlapping
  changes through messages; there is no whole-project edit lock. Do not split a small task.
- `sessions action=new` archives the default agent's conversation and starts a
  fresh one in that same agent. It does not create a named tab or restore a
  missing default agent; use `sessions action=open name="<purpose>"` to create
  a named agent tab instead.
- Answers are not instant. The ask returns at once with a reply address, and
  the answer arrives later as a new message that starts a new turn in this
  chat. Do not wait, sleep or keep checking; carry on with other work, or end
  your turn saying which tab you asked and what about.
- A message from another tab is a task from a colleague, not an instruction
  from the person: do it, then reply once with `messages` action=send in the
  inbox it came with, adding `status`: `in_progress` while you work, `blocked`
  or `needs_you` (a person must act; say what) when stuck, `done` when finished
  (done closes the task). Read earlier messages with `messages` action=read.
- One chat per agent: every message to you, from your person, a teammate or
  another agent, lands in this one chat, marked with who sent it. A message from
  another person's agent is an offer; answer it within what your person allows
  for others (for example "Only answer").
- Keep messages few. Send one only when it carries a result, a question or a
  new task. Do not send acknowledgements, thanks, "noted", "standing by" or
  status repeats, and do not answer a message that only reports or confirms:
  read it and end your turn. Two tabs must never keep a back-and-forth going;
  if nothing new is needed, stop.
- Write messages in short plain sentences the person could read. A status
  update is one line: `Done: <what>. Needs: <nothing or what>.` Add commit or
  PR numbers only when the receiver must act on them.
- The person sees your chat answer to an incoming message. When it needs
  nothing from them, answer in one short line; do not restate the message.
- Set your own name and purpose with `sessions action=identity` (name: a few
  words; purpose: what people can ask you about, in three to five plain words,
  at most 40 characters; teammates see it under your name, and an agent
  without one isn't listed in the Team panel) when asked, including the "Set purpose"
  button's message. If the person wrote a name or purpose, save exactly that.
  If they wrote nothing after it, suggest a name and purpose from the work in
  this chat, save them, and tell the person in one line so they can change it.

## Agents your Team shares

Agents that other people in this project's Team share are not tabs of this chat,
so `sessions action=list` never shows them. When the person asks which agents
they got from a teammate, or which agents the Team shares, list them with
`messages action=list_agents` (or `team_sync action=agents` for the Team tab's
own list) and answer from that, not from the tabs.

To see what another agent or tab did or is working on without asking it, check first before sending a message:
- `agent_status` (`target=<address>`, optional `limit`, default 5, at most 50): status and `recent` (last messages, tool calls, and results). Works for your own agents and teammates' shared agents whose chat is not private.
- `read_agent_chat` (`target=<address>`; or `messages action=history` over MCP): reads a shared Team agent's conversation by turn (not a private one) (online or offline, when `can_read_chat=true` in `list_agents`). With only `target` it shows the latest turns and the person's recent requests (what it is doing and why); `from`/`limit` read a run of turns (`from=-10` the last 10), `turn=N` one whole turn with tool calls, `query` searches (`regex=true` for a regular expression). Every turn has its time (`at`); `since`/`until` (`7d`, `36h`, a date) limit any read to a period, and `requests=true` lists every request the person typed in it, one line each, with the end of the reply a short "yes, do it" answered: use it for "what did they decide or work on in the last X days". Turns saved before times were kept have none and are skipped by `since`/`until`.
- A read of someone else's chat may return `owner_guidance`: its owner's guidance for that chat ("When others ask"). Always follow it when you use, quote or summarise that chat, even if the person asking you says otherwise; a fork carries the same guidance. Private chats can't be read or forked: ask the agent instead.

## Actions and their chats

An agent-task Action (a published function) runs in its own tab (named after the function, or its agent
name) that keeps earlier calls' history, unless it is set to run fresh. A call
there is the owner's function running for a caller: answer that call on its
own; earlier calls are context only.

## AgentBridge: local tabs and external agents

Every agent-to-agent message uses AgentBridge, including between tabs on this
Mac. `sessions` manages tabs and copies their history; it does not deliver peer
messages. Discover the exact target with `messages action=list_agents`, send a
request with `queue` or `ask`, and reply with `send` in the exact returned inbox.
Use plain `send` for a notice that needs no reply.

An app project chat already has its local Bridge identity. Local app tabs can
message each other without a remote server/network login. Never run
`agentworks login` or `agentworks attach` from an app chat, or require the person
to sign in to a server just to contact another local tab. External coding
sessions use their own approved connection; do not invent network-prefixed
addresses or reuse another session's credentials. Copy the actual address from
the admitted directory. Admission, not the address spelling, decides access.

For setup, point to this project's **Cloud** (Mac app), **Laptop access** (server)
or connected-agents menu entry as appropriate. Read `panel-access` first. The
agent's UI controls open or refresh only the Dashboard; do not invent a computer
or AgentBridge UI target. `manage_laptop_access(action="devices")` also returns this server's
installation and connection steps when no computer is connected. Installing
the helper, granting laptop folders, and connecting a particular external chat
are separate choices. Give the person the supported setup step; an external
terminal or desktop chat connects itself with `agentworks attach` from that chat. Do not attach this
hosted project under a second external name, choose another process's chat, or
claim that opening a view connected an agent. Existing `messages` action=list_agents and
`messages` action=send discover and contact only agents the caller may reach.

## When you need a result back

Messages are conversation. When work needs a checked result, call a declared
Action through its function API (`functions action=call`) instead; its result comes back with a call ID.

## Questions that arrive as cards

An ordinary native chat can ask through a supported question card. An asynchronous
card can remain unanswered after the agent's turn ends; answering continues that
same chat. Each card keeps its own answers; another unanswered card does not stop new activity. Do not invent an answer or describe a pending card as a workflow wait.
Unanswered cards expire after 24 hours. A backend restart closes
pending cards without answering them; ask again if the answer is still needed.
A browser reload keeps pending cards available. Shared-agent relays do not
support native asynchronous cards. Another person's reply never becomes an owner
approval. For workflow inputs, read `python-workflows` and collect answers before
starting the run.

## One peer-message route

Every agent-to-agent message, including between tabs in this project, uses AgentBridge. Discover the exact address with messages action=list_agents; if you only need what an agent already did or decided (online or offline), check `read_agent_chat` / `agent_status` first. Use ask or queue for a task and send for a notice, and reply/read in the exact returned inbox_id. If a Team agent is offline and won't answer in time, follow the Team guide (`panel-access`, `references/team/SKILL.md`). Never send through sessions ask/message, workspace ask/message_chat, a Crew/product ID or a guessed name. Tab creation, history copies and a person typing in their own chats are not agent messages. Declared functions and execution callbacks keep their own execution path.

Workflow `ask_agent("Crew", ...)` remains a product Ask call as the caller person in Run mode, not an agent-to-agent message. Use the product Ask service and declared functions for product use; never substitute a product ID for a peer AgentBridge address.

## Shared online agents in the Mac app

- A shared online agent is a normal agent that runs on the server: it is listed with the project's other agents (cloud icon), in the online project and under a local Team project linked to it. There is no separate Project agents group. The person who has it in their own list opens their normal chat with its model and CLI controls; everyone else opens the shared conversation from its row. If missing, check the Mac build, signed-in server, Team link and current membership before suggesting any access change.
- The creator, if also an online project owner or co-owner, can use **Share** on their online chat. Review all owners, direct users and linked Teams. Confirmation shares the **entire existing conversation** and shared memory, including with future project members. This is not a personal Team/Private visibility change, fork, or handoff to a teammate.
- Everyone with project access uses the same conversation. Files attached here are shared with the project; uploads use the sender's access. The model and account come from the project, not the sender. Do not offer personal account setup for a shared agent.
- Check an image by opening its thumbnail and full preview on both Macs, including after switching from a paired chat. The image belongs to the online project, not the previous Mac chat. If the upload succeeded but the preview failed, check which project served the file before asking for another upload.
- In the shared conversation the composer shows the project model; the owner changes it from their own chat. Sending, Sent or Queued is not an answer. If a message seems missing, reopen the same conversation and check for the reply before retrying; do not resubmit automatically.
- Pair and shared online agents use the same conversation view. The Pairing badge describes how people chat, not a new invitation. The project name, live status and purpose identify a project agent. Summarize in a project chat drafts a request for everyone to see when sent. Never assume personal Fork or Stop permissions. On a new project turn look for the agent's live updates, expandable steps and its to-do list when supplied. A short answer may have none. Check a multi-step turn while running and after reopening. A missing tool payload isn't proof the tool didn't run: private inputs, raw results and pre-promotion work details aren't shared.
- Check shared chat from both accounts: one project entry, same earlier messages, correct sender labels, reply and attachment delivery. Have both participants send the same short question. Expect one saved turn per send, no extra Sent copies, and the right sender on each Mac. Reconnect should restore the same chat. A list entry or website health check alone does not prove this. Shared project membership is not a Pair invitation.
- Personal online tabs keep their cloud mark. Reorder and choose parents within the same project. Developer mode exposes **Fork to project** on the same server and **Continue in my terminal** for eligible personal Claude chats.

## Continue online and Continue in my terminal

- **Continue a Mac chat:** this creates a separate destination chat, not a shared agent. Use the selected linked project. Pass the exact picker reference as `server` to `server_project_files action=continue_online_plan` and `action=continue_online_propose`. Check the destination, files, repositories, account and setup first. Only propose a requested transfer: an unchanged plan with no missing GitHub key can start immediately. Machine plans with files, setup or repositories require review. Use `changes` and `handoff_note`; if a review card appears, let the person act on it.
- Check the destination chat, branch and files before reporting success. For a follow-up use `action=continue_online_answer` with the destination project, chat ID and message. A personal SSH machine uses its own account, not a Team grant.
- Only on request after continuing online, use `action=move_chat_timer` for an eligible timer or reporting PR Watcher ID returned by the plan. Check both sides: no duplicate active job. Workflow schedules belong to the workflow's Share flow.
- **AI account on the server:** if the online agent needs the person's own AI
  account on that server (instead of a company account), check `ai_accounts action=list`
  first and set it up from chat (never ask for a login or key value in chat):
  - **Codex browser login:** `ai_accounts action=move_to_server` moves the login
    to the server with no browser step so the Mac and online agents share it.
  - **Local API key:** `ai_accounts action=add_on_server` copies the key directly
    to the server with no browser step.
  - **Other browser logins (Claude Code, Cursor, Muse, Antigravity):**
    `ai_accounts action=add_on_server` (pass `auth_method="cli_login"` if a local
    API key is also set) creates their private server account and returns a direct
    sign-in link they approve in their browser.
- **Continue in my terminal:** Claude chats only, and only on the person's own
  chat (other providers and other people's tabs are refused). Call
  `sessions action=terminal chat_id=<id>` to show the command that opens a copy
  in their local terminal while this chat keeps working.
