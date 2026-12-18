# AgentWorks

**AI coding just went multiplayer.** Your agents and your teammate's on one project: Claude Code, Codex, Cursor, Antigravity and Pi, side by side. Free and open source (MIT).

![AI coding just went multiplayer: teammate joins, Codex hands work to Claude, human approves](docs/assets/github/multiplayer-hero.gif)

⭐ **Star the repo** so you can find it again — on your phone, it'll be waiting for you on your Mac.

```bash
curl -fsSL https://raw.githubusercontent.com/manishiitg/agentworks/main/install.sh | bash
```

macOS app (Apple Silicon & Intel) — not signed or notarized yet ([inspect `install.sh`](install.sh) · [manual install & Gatekeeper steps](#install) · Windows & Linux previews below).

[![Latest Release](https://img.shields.io/github/v/release/manishiitg/agentworks?label=release)](https://github.com/manishiitg/agentworks/releases/latest)
![macOS](https://img.shields.io/badge/macOS-Apple%20Silicon%20%7C%20Intel-000000?logo=apple)
[![Windows](https://img.shields.io/badge/Windows-x64%20preview%20%7C%20nightly-0078D4?logo=windows)](https://github.com/manishiitg/agentworks/releases)
[![Linux](https://img.shields.io/badge/Linux-x64%20.deb%20%7C%20AppImage%20preview%20%7C%20nightly-FCC624?logo=linux&logoColor=000)](https://github.com/manishiitg/agentworks/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-green.svg)](LICENSE)

- **Alone:** run the coding CLIs you already pay for in one app, and let one model review another's work.
- **With your team:** share an agent, ask a teammate's agent what changed, hand work from Codex to Claude, approve from your phone.
- **Yours:** runs on your Mac or your own server. No AgentWorks account needed.

Setting up a team? You'll need a self-hosted AgentWorks server on your own Linux machine (one-command setup). [How to start](docs/features/team.md#how-to-start)

[Website](https://agentworkshq.com) · [Walkthroughs](https://agentworkshq.com/#walkthroughs) · [Docs](docs/README.md) · [User guides](https://agentworkshq.com/docs/) · [Releases](https://github.com/manishiitg/agentworks/releases)

## Why AgentWorks

### Day 1: Control across multiple CLIs

https://github.com/user-attachments/assets/58dac251-ed83-417d-9130-555dab3603d5

> **Multi-CLI Developer Walkthrough (46s · 1080p)** — captured live on a real checkout repo: switching CLIs (`Claude Code`, `Codex`, `Cursor`, `Antigravity`, `Pi`), cross-model `/review` with selectable `Must fix` findings, live in-app Preview, per-message step/spend limits, batch inline diff comments, and Mobile Companion / `Continue online`. Also on [agentworkshq.com](https://agentworkshq.com/#walkthroughs).

- **Side-by-side CLIs & models:** Run Claude Code, Codex, Cursor, Antigravity, Pi, or our own agent (OpenAI, Anthropic, Gemini, open/self-hosted models) in the same project using the subscriptions or company accounts you already pay for. Attach existing terminal sessions with `agentworks attach`.
- **Cross-model `/review` ("Review with…"):** Have another connected model audit any reply or Plan card in a fresh isolated fork (e.g., Codex reviewing Claude's plan or vice versa), return selectable `Must fix`, `Risk`, and `Suggestion` findings, and send chosen items back in one click.
- **Per-message spend & step limits + `/limits`:** Cap runaway turns with a dollar or step limit per message, inspect tightest quota bars in `/limits`, and switch connected accounts in one click.
- **Agent Process Monitor:** Compact top-bar pill (`running · waiting`) showing live step text, turn counts, current-run cost, stuck-loop alerts, and one-click `Stop` across parallel agents.
- **Mobile Companion for your local desktop:** Approve plans, answer your cross-project `Needs you` inbox, inspect diffs, and get Web Push alerts straight from your phone — connected directly to your local agents with no cloud sandbox needed.
- **Developer-grade workspace:** Multi-repo worktrees (`.agentworks/worktree.json`), batch inline diff comments across Changes & PRs, 1-click **Watch & fix PRs** (never auto-merges), in-app dev-server **Preview** & live CDP browser, unified Plan mode, `/btw` side questions, and built-in terminals.

### For teams: Multiplayer AI & unified team workspace

https://github.com/user-attachments/assets/dbf80a43-7e77-4f7f-8b8b-d9558a1bc369

> **Multiplayer AI & Teams Walkthrough (48s · 1080p)** — unified team workspace (skills, MCP tools, Vault, Brain ready on join), deep context & decisions from shared agents (`Only me`, `Agent only`, `Full chat`, live `Chat together`), cross-team handoffs & 24/7 server Bots (`Continue online`), and `Catch me up` with spend visibility.

| | |
|---|---|
| **Unified team workspace** | Every team gets one shared workspace where relevant **skills, MCP tools, Vault access, and shared Brain memory** are already configured and immediately available the moment a teammate joins — no per-laptop re-setup. |
| **Deep context & decisions from shared agents** | Share any working agent as `Only me`, `Agent only`, `Full chat`, or live multiplayer **`Chat together`**. Teammates and their agents pull exact reasoning, history, and past decisions straight from each other's shared sessions without interrupting them, while approvals and secrets stay owner-only. |
| **Faster cross-team handoffs & 24/7 Bots** | Engineering, QA, product, and business teams delegate tasks with structured status (`ask`, `queue`, `send`). Move any local session to your server with **Continue online**, publish company **Bots** anyone can ask without joining a project, and share live Dashboards and Artifacts by link. |
| **Visibility without meetings & controlled spend** | Daily **Catch me up** digests replace status pings across scattered private tabs. Track who ran what and what it cost across every project and provider, route routine jobs to lower-cost models, and save repeatable work as versioned Python **Workflows** with schedules, Watchers, and Webhooks ([First workflow](docs/getting-started/first-workflow.md)). |

Everyone works at their own level: developers get multi-repo worktrees, pull requests, terminals, and coding CLIs; PMs, QA, ops, and business teams reach the same work through plain chat, Slack, WhatsApp, and dashboards.

## Install

### macOS

```bash
curl -fsSL https://raw.githubusercontent.com/manishiitg/agentworks/main/install.sh | bash
```

Already have Node.js? `npx --yes @manishiitg/agentworks` does the same.

It installs **AgentWorks.app** (Apple Silicon or Intel) and the `agentworks` CLI, then opens the app. Open a project folder and start chatting — the app automatically detects the coding CLIs you already have installed. If your company runs an AgentWorks server, connect it to join shared Teams, use company accounts, and run 24/7 online agents.

To update, use **Check for Updates** in the app, or run the same install command again.

<details>
<summary>Manual macOS install, and the "AgentWorks is damaged and can't be opened" message</summary>

Download `AgentWorks-<version>-arm64.dmg` (Apple Silicon) or `AgentWorks-<version>-x64.dmg` (Intel) from the [latest release](https://github.com/manishiitg/agentworks/releases/latest) and drag the app to Applications.

The build is not yet signed or notarized, so macOS Gatekeeper flags it after download. For a copy downloaded from this release, clear the quarantine flag:

```bash
xattr -cr /Applications/AgentWorks.app
```

If macOS still complains, also run `xattr -cr ~/Downloads/AgentWorks-*.dmg`. No `sudo` is needed. Signing and notarization are on the roadmap.
</details>

### Windows & Linux (preview / nightly)

Windows and Linux desktop builds currently ship on **`nightly-*`** and **`*-preview-*`** pre-releases on the [Releases page](https://github.com/manishiitg/agentworks/releases) (not yet attached to stable `Latest` releases).

- **Windows (x64):** Download `AgentWorks-Setup-<version>-x64.exe` from the latest nightly or `windows-preview-*` release and run the installer. Builds are not yet code-signed, so Windows SmartScreen will prompt on first run (**More info → Run anyway**). On launch, the app installs the bundled `agentworks` CLI to `%LOCALAPPDATA%\agentworks` and adds it to your user `PATH`.
- **Linux (x64):** Download from the latest nightly or `linux-preview-*` release:
  - **Ubuntu / Debian** (recommended on Ubuntu 24.04+): `sudo apt install ./AgentWorks-<version>-linux-amd64.deb` — installs an AppArmor rule for the bundled Landlock launcher so full ShellWrap / private `/tmp` isolation works on Ubuntu 24.04+.
  - **AppImage:** `chmod +x AgentWorks-<version>-linux-x86_64.AppImage && ./AgentWorks-<version>-linux-x86_64.AppImage` (add `--no-sandbox` if Ubuntu 24.04+ AppArmor restricts unprivileged user namespaces; runs in reduced-sandbox mode there — switch to the `.deb` for full isolation)
  - On launch, the app installs the bundled `agentworks` CLI to `~/.local/bin/agentworks`.

**Updates & local CLI:** On Windows and Linux, enable **File → Get Nightly Builds** and use **Check for Updates** for SHA-256-verified in-app updates. Across macOS, Windows, and Linux, the installed `agentworks` CLI connects automatically to the running desktop app over a local user-private socket or named pipe so `agentworks attach` works without a separate login.

## Works with

- **Coding CLIs & providers:** Claude Code, OpenAI Codex CLI, Cursor CLI, Antigravity, Pi CLI (Gemini, OpenRouter, and other providers), and our own agent with any model. Use the subscriptions you already pay for, or the company accounts your server lends to your desktop.
- **Channels:** Slack and WhatsApp for two-way conversations; Gmail and Google Workspace for email, Drive, Sheets, and Slides.
- **Tools:** any MCP server (with 1-click desktop MCP import), project files, shared **Brain** knowledge, and a persistent, isolated browser per project or workflow ([browser docs](docs/core/browser.md)).
- **Your AI app:** AgentWorks is also an MCP server. Connect ChatGPT, Claude (Desktop, Code, Cowork), or any MCP client to work with your projects and start workflows with the same permissions as in the app ([CLI and MCP](docs/getting-started/agentworks-cli-mcp.md)).

AgentWorks runs each vendor's own agent (model plus harness), not a bare model API, so you get everything each CLI can do. Pick the provider and model that fit each chat or step: your strongest for judgment, a cheaper one for routine work.

## Control and security

- **Sharing:** Every agent starts `Only me`. Share with your Team (`Agent only`, `Full chat`, or live `Chat together`) or share a server project with co-owners and Users. Approvals, file boundaries, and secrets stay owner-only; being in the company is not access ([sharing](docs/security/sharing.md)).
- **4-scope Vault:** Separate Personal, Team, Project, and Company secrets with admin isolation. Credentials reach tools as runtime environment variables or via `$SECRET_NAME` browser typing, never shown in chat or logs ([secrets](docs/design/vault-secrets.md)).
- **OS-level sandboxing:** On Linux, Landlock/namespaces limit each agent to the folders its project or workflow is granted. On macOS, `sandbox-exec` protects AgentWorks' own data folders and blocks app scripting (`open`, `osascript`, Apple Events), while leaving the rest of your home folder reachable. On Windows, per-user file and named-pipe ACLs protect local Vault and bridge state while OS process sandboxing is not yet enforced. Tool and MCP access stays scoped to the project across platforms ([what an agent can touch](docs/features/sandbox.md)).
- **No analytics or tracking in the app:** No analytics, usage tracking, or crash-reporting SDKs in the app; see [where your data goes](docs/PRIVACY.md).
- **Run logs & cost attribution:** Every step, tool call, and model cost is recorded, with who spent what on which project ([cost and logs](docs/workflow/cost_and_log_measurement.md)).
- **Human decisions:** Outward messages, payments, and pull-request merges wait for human approval by default. Workflows run with saved inputs and return clear outcomes ([questions and inputs](docs/workflow/human_feedback_system.md)).

## Run from source

Prerequisites: Go 1.26+, Node.js 22.18+ (22.x) or 24+, [GitHub CLI](https://cli.github.com/) (`gh auth login`), and whichever coding-agent CLIs you want to use.

Dashboard preparation imports TypeScript directly using [Node’s built-in type stripping](https://nodejs.org/api/typescript.html#type-stripping); Node 20 cannot run it. The launcher checks the Node version before installing dependencies.

You can ask your own coding agent to do all of this for you: give it this section and tell it to clone the repository, check out `main`, install dependencies and start the app.

The two engine libraries, `mcpagent/` and `multi-llm-provider-go/`, are folders in this repository; `agent_go/go.mod` builds them from there. Clone it and work on the `main` branch:

```bash
git clone https://github.com/manishiitg/agentworks.git mcp-agent-builder-go
cd mcp-agent-builder-go
git checkout main
(cd frontend && npm ci)
(cd agent_go && go mod download)
./run_agentworks
```

`./run_agentworks` starts the agent API, workspace API, frontend, and Electron shell. Like the packaged Mac app, it also keeps the `agentworks` command at `~/.local/bin/agentworks` on your checkout's commit (rebuilt only when the commit changes) and sets up the Claude Code and Codex hooks; it leaves alone any other `agentworks` you installed, and a failed build never stops the app. No `.env` is needed for a local run; the launcher creates `agent_go/.env` with a persistent `AUTH_SECRET`. Don't copy `agent_go/env.example` for local use, since it is for managed deployments. An explicit `MULTI_USER_MODE` in your environment or `agent_go/.env` is preserved; otherwise it defaults to `false`. This is a local development launcher, not a hosted-server setup; use the [rootless deployment guide](deploy/README.md) for a Linux server.

| Service | Default URL |
| --- | --- |
| Agent API | `http://localhost:18743` |
| Workspace API | `http://localhost:18744` |
| Frontend | `http://127.0.0.1:51733` |

The first start can take several minutes on a small machine while Go downloads its toolchain and compiles the services. The launcher waits for those builds to finish before starting the service health timers; a failed build stops startup.

If a port is busy, the runner picks the next free one and prints it. Logs go to `agent_go/logs/`. Run `./run_agentworks --help` for options such as `--only-frontend` and `--build`.

**Reporting a source-build problem?** Right after it happens, run `node scripts/qa.mjs` from the repo root (or ask your coding agent to run it). Review the short summary and paste it with the step that failed and what you expected. No upload happens. It shows the current checkout, recent launcher progress and selected events from the last 10 minutes across local projects, including Run online, sharing and screen errors. The checkout can differ from a running build. No matches doesn't mean nothing went wrong. Don't attach raw logs.

Checks before a pull request:

```bash
(cd agent_go && go test ./cmd/server -run '^$')   # backend compiles
(cd frontend && ./node_modules/.bin/tsc -b)       # frontend type-checks
./scripts/scan-secrets.sh                         # no secrets committed
```

Install the git hooks once with `./scripts/install-git-hooks.sh`.

Make changes in your own git worktree per task, started from `origin/main`, then open a pull request into `main` (`gh pr create --base main`).

## Self-hosting

Run AgentWorks locally on macOS, Windows, or Linux, or self-host for your team on a Linux server (AWS, GCP, Hetzner, or any Ubuntu/Debian x86_64 VM) with one command:

```bash
curl -fsSL https://raw.githubusercontent.com/manishiitg/agentworks/main/deploy/server/install.sh | sudo bash
```

It sets up HTTPS, an admin account, and your team's accounts. See the [deployment overview](deploy/README.md). For a four-week done-with-you rollout on your servers, [book a call](https://calendar.google.com/calendar/appointments/schedules/AcZssZ1IrGuhEQLUL5dEFGm4OWRJvz5M0KOaizd2SH2-oadqBESndvBRGq8s1MF41uOI931Xu1NrhfZu).

## Contributing

Issues are tracked on GitHub: open an [issue](https://github.com/manishiitg/agentworks/issues) for every bug or feature, and link your pull request to it with `Fixes #<number>`. This repository is public, so never put customer, server, IP address, person or internal-endpoint details in an issue, pull request or commit.

Pull requests are welcome. Start with the [docs index](docs/README.md) and the [workflow system overview](docs/workflow/README.md). Keep changes focused and run the checks above.

## License

AgentWorks is open source under the [MIT License](LICENSE). Use it, change it, self-host it and build on it, for any purpose.

Built on the [Model Context Protocol](https://modelcontextprotocol.io/), our engine libraries [mcpagent](mcpagent/) and [multi-llm-provider-go](multi-llm-provider-go/), and [React Flow](https://reactflow.dev/) for the workflow canvas.
