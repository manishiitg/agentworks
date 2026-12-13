# A project on this Mac

For “share my app with the Team”, use the online project flow in `panel-dashboard`, not Mac remote control. A local link, personal dev box or synced folder is not a live Team URL. Verify access and return the online link using `panel-access` → `references/sharing/SKILL.md`.

Inspect `manage_crew_sync action=status` before answering where work runs. Use
only the current admitted actions from the owner's Mac app. Connecting a laptop,
syncing a shared folder, reaching the same local chat and publishing an agent are
different operations; do not claim one completed another.

## Reach it while this Mac is on (Remote Control)

Remote Control lets the owner open this Mac project from their phone or browser while this Mac is awake. Projects not in a Team can switch freely between two modes; Team projects stay locked to their Team server:

- **Just this Mac (direct tunnel, no server needed):** opens a dedicated QR-only HTTPS tunnel straight to this Mac. Nothing is stored on a server.
  - **Instant link (free):** zero-setup Cloudflare Quick Tunnel (`*.trycloudflare.com`, new link after restart). Auto-downloads pinned `cloudflared` (verified by SHA-256) on first turn-on if not already installed.
  - **Tailscale (private):** stable `*.ts.net` link over the owner's own Tailscale network (`tailscale serve`).
  - **Your own domain:** permanent URL via a Cloudflare Named Tunnel (tunnel token stored encrypted on this Mac, never printed or returned by status).
  - **Security & devices:** direct links are strictly **QR-only** — passwordless local login and Mac-only control/pairing routes are hard-blocked. Signed-in phones appear under **Signed-in devices** in Remote Control on this Mac with instant per-device **Sign out** / **Sign out all**. Workspace policy (`AGENTWORKS_DISABLE_DIRECT_REMOTE`) can disable direct links, in which case use **Via server**.
- **Via server:** routes through the owner's signed-in AgentWorks server (default when a server is already signed in on this Mac; required for Team, Slack, and ChatGPT/Claude MCP connectors).

From chat, inspect `manage_crew_sync action=status` first (it returns both any server `binding` and `direct_remote` tunnel state). Use `reach_on` to turn Remote Control on:
- With no server signed in, `reach_on` starts **Just this Mac** automatically (default `instant`; pass `network="tailscale"` or `"domain"` if requested).
- With a server signed in, `reach_on` uses **Via server** (pass the server's name/host as `network` when several exist, and ask only if ambiguous); pass `network="instant"`, `"tailscale"`, `"domain"`, or `"local"` to explicitly use **Just this Mac**.
- `links` returns the active website/phone address (direct tunnel or server) and external-client addresses when on a server. A link alone does not sign the phone in — direct links require scanning the one-time QR code in Remote Control on this Mac.
- `reach_off` turns off Remote Control (stops an active direct tunnel or removes the server online copy). It is refused while Team is on: explain that dependency and ask whether the owner wants the Team off, rather than claiming it was disabled automatically.

Other people and their agents reach this project's agents only through its
Team (`Team`, the default for new chats: teammates see it, read its chat and ask it once it has a purpose line; or `Private`, only you).

## Keep work running while the Mac is off

Agents are not published online by hand (owner, 17 Nov). While this Mac
is off, teammates' asks to a shared agent wait for it. Their agents
can read its chat at any time, Mac on or off (only for a **Whole chat** agent), and the agent
is told who read what on its next turn. This project's own schedules and Watchers run on this
Mac. Work that must keep running while the Mac is off (a report, a check, a
reminder) belongs in a project on the server. To move an existing Mac chat onto
a server project with the person's approval, use Continue online
(`server_project_files action=continue_online_plan`, then
`continue_online_propose` and `continue_online_answer`). If the online agent
needs the person's own AI account on that server (instead of a company account),
use `ai_accounts` from chat (`move_to_server` for a Codex browser login, or
`add_on_server` for a local API key or with `auth_method="cli_login"` for a
Claude Code, Cursor, Muse, or Antigravity browser sign-in link).
Private agents answer only while this Mac is on.

## Work together

Read this panel's Team and Sharing procedures for People, shared folder, agent
Ask/change permission/chat visibility and the one Actions group. In chat,
`team_sync configure` changes folders/Team settings; `status` reads Teams and
invitations. Follow the returned preview and confirmation when switching whole
Project versus folders. Membership is not complete until the invitation is accepted.
Whole-project sync still excludes protected app/chat/login files and ignored
installed packages, Git internals and caches; do not promise a complete disk copy.

The owner can use `manage_crew_sync team` for the Mac's Team switch. With several
networks, choose the requested connection before turning it on. Use its admitted
`share`/`unshare` actions for an own agent, respecting default-agent/last-shared-agent
rules. Use `team_sync agent_rule` for sharing (`share`: `only_me`/`team`; `team` is the whole Team), and its limits when teammates ask (or `team_sync agent_visibility` with `in_team` for a quick Shared with team / Only me toggle).
There is no `team_all` action in this tool; do not invent one.

In a project everyone uses their own Vault (personal and shared vaults), the owner
included; nothing is lent from the owner. When teammates need the same key or app,
put it in a shared Vault. Secret-looking files skipped by
sync remain local. `sync_anyway` requires the person's exact requested skipped
path and means sharing it with everyone in the Team; never enable it as a repair
for a missing credential. Never print secret values.


## shared agents

Teammates' shared agents are reached only through AgentBridge at the exact `agent:` address returned by discovery; there is no separate in-app Team messaging route or `team:` target. Current membership and Shared with team are checked on every use. Use `messages action=ask` for a question. If the agent is offline, follow the Team guide (`references/team/SKILL.md`). Read and reply in the original inbox.

Claude Code or Codex joins a project from the installed plugin project skill (Claude: `/agentworks:crew <project ID>`), or its `agentworks` tool `action=join` with `project=<project ID>`; explicit `action=leave` removes it. This exact session must already be connected. The person must own the project or be a current member of its active Team, not just have dashboard Run access. The server returns project instructions and an owner-admitted local folder or accepted Team copy; follow the instructions and work there. With no local copy it returns `copy=null`, `folders=[]`: the files stay on the server; ask its agents or add the project to this Mac in AgentWorks. Never supply or guess a server/local path or a native session. Keep the Mac app running for shared sync. A new join follows the project's Team: Shared with team, Answers only, no change permission when on; only the person and their own agents when off. Turning Team on later needs no rejoin; rejoin keeps Only me/Live choices. The owner can read their own exact terminal journal; other people's native text requires explicit Live. One terminal agent joins one project until it leaves. Saved Discovery stays saved but grants no audience while joined; leaving restores it. Team keys stay server-only.

Codex terminal delivery uses approved hooks at turn boundaries, not Claude’s idle live channel. For one explicit bounded wait in the exact attached Codex tool call, use `agentworks bridge message watch --provider codex --after 0`, then retain the returned next_cursor. It waits up to 20 seconds once and exits; never create a polling loop, approve hooks, or promise immediate idle wake.
