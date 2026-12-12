# What an agent can touch

OS confinement applies on **multi-user and hosted Linux servers** (Landlock). **Personal machines** — your own Mac, Linux desktop, Windows desktop, or a personal SSH machine you connected — run coding agents directly as your OS user with your real home folder, matching Claude Terminal and Claude Desktop.

## On a Linux server

- Every coding agent runs inside Landlock; if a server cannot enforce Landlock + ShellWrap, the agent gets only AgentWorks' guarded bridge tools without its own shell or file edits.
- A chat gets only the folders its project grants, each as Read or Read & write.
- Landlock closes everything outside those grants, for the agent and every process it starts.
- Each person's agents run commands as that person's own Linux account, so one person's work cannot reach another's.
- Shells a coding agent starts do not get that agent's own login.

## On a personal machine (Mac, Linux, Windows, or SSH machine)

- Coding agents run directly as your OS user with your real `HOME` (no AgentWorks OS sandbox), so tools like `kubectl`, `ssh`, `aws`, `gh`, `docker`, `git`, `open`, and sibling repositories work the same way they do in your terminal.
- Per-account AI logins stay separated via each CLI's own config directory (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `PI_CODING_AGENT_DIR`, `CURSOR_CONFIG_DIR`) rather than replacing `HOME`.
- Safety comes from the coding app's own permission mode and approvals (Auto, Auto-review, Plan).
- Non-owner guest asks (`crewAskOnly`) still run bridge-only (`mcp_only`) without native shell access.

## Everywhere

- An agent uses the tools, apps and MCP servers its project selected.
- Secret values reach work only as environment variables (`SECRET_<NAME>`), and only the ones the project selected. They are not shown in chat or logs.

More detail: [FolderGuard](../core/folder_guard_system.md) and the [security overview](../security/README.md). For what data leaves your machine, see [PRIVACY.md](../PRIVACY.md).

Found a gap? Open an issue with "security:" in the title.
