---
name: panel-settings
description: "App appearance, project settings, Replies, models, usage, browser, terminal, and laptop setup."
metadata:
  version: 2.0.0
  panel-tools:
    work:
    - set_work_identity
    - manage_custom_commands
    - execute_shell_command
    - settings
    - models
    - costs
    - manage_laptop_access
    - browser_connections
    - agent_browser
    agentworks:
    - manage_custom_commands
    - execute_shell_command
    - manage_project
    - settings
    - models
    - costs
    - manage_laptop_access
    - browser_connections
    - agent_browser
  external-tools:
  - settings
  - workspace
  - models
  - settings.chat
  - costs
  - terminal
  - browser
---

# Settings

Change how the app looks, project settings or models, inspect usage, or use the browser, terminal and a connected computer.

Start with the person's request and the current product. Read only the relevant procedure below: in product chat use `read_skill` with this skill name as `skill_name` and the listed `path` (chat has no `help action=topic`); only an MCP client uses `help action=topic` with this name as `topic` and the listed `path`. Use the actions offered by the current tool catalog. A guide does not grant access.

- Settings: read `references/settings/SKILL.md` when needed.
- Models: each chat chooses its own model; read `references/models/SKILL.md` when needed.
- Costs: read `references/costs/SKILL.md` when needed.
- AI accounts (inspect status/health, sign in or out, remove one, add/move a Mac login to a server with optional `auth_method="cli_login"`, share personal or company accounts via `targets`/`share`, promote a personal server login via `promote_to_company`, browse/filter BYOK models via `list_models`, test tool-calling via `try_model`, restrict models via `set_models`, set daily/weekly token limits or `max_effort` via `set_limits`, or inspect per-person `usage`; pass `server` on Mac to manage a connected server): use the `ai_accounts` tool, starting with `list`. Signing in returns a link the person approves in their browser; never ask for a login or key value in chat.
- Appearance (the person's own theme, colours, fonts, background): read `references/appearance/SKILL.md` before changing it.
- Local laptop: read `references/local-laptop/SKILL.md` when needed.
- Terminal: read `references/terminal/SKILL.md` when needed.
- Browser: read `references/browser/SKILL.md` when needed.
- Old upgrade records: read `references/upgrades/SKILL.md` only when explaining an existing historical record; it offers no migration/stamp action.
- Sharing a slash command with the Team (optional both ways): a command is only text. To share one, read it with the commands `list`, then `team_sync` `save_file` a JSON file `commands/<new id>.json` in the Team's shared folder with `{"kind":"command","name","description","prompt"}` (the prompt is the command's text; reuse your own earlier file to update it). To add a teammate's, find `commands/*.json` with `team_sync` `files` / `read_file`, show the person the prompt, and use the commands `create` under a name they don't already have (ask for another if it is taken). Adding never overwrites a command the person already has; to bring one up to date with the shared version, follow "Updating a shared command, schedule or theme" in the `panel-access` skill's Team guide.

Verify the saved result or returned run result, then give the person one clear next step. Keep their existing notes and omitted settings.
