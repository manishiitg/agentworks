---
name: panel-access
description: "Share projects, Bots, Team (kit, asks, Needs-you, fast teammate work lookups), accounts, secrets, MCP connections, and agents."
metadata:
  version: 2.0.2
  panel-tools:
    work:
    - share
    - manage_my_vaults
    - settings
    - manage_google_account
    - manage_slack_account
    - manage_laptop_access
    - manage_crew_sync
    - crew_owners
    - bots
    - list_secrets
    - set_workflow_secret
    - delete_workflow_secret
    - update_project_global_secret_selection
    - list_mcp_servers
    - search_mcp_catalog
    - install_mcp_server
    - add_mcp_server
    - remove_mcp_server
    - get_mcp_server_logs
    - trigger_mcp_discovery
    - update_project_mcp_server_selection
    - list_agents
    - send_message
    - read_agent_messages
    - files
    - list_accessible_workflows
    - link_project
    - unlink_project
    - database
    agentworks:
    - share
    - manage_project
    - workflow_team
    - get_workflow_team
    - manage_my_vaults
    - settings
    - manage_google_account
    - manage_slack_account
    - list_secrets
    - set_workflow_secret
    - delete_workflow_secret
    - list_mcp_servers
    - search_mcp_catalog
    - install_mcp_server
    - add_mcp_server
    - edit_mcp_server
    - remove_mcp_server
    - get_mcp_server_logs
    - trigger_mcp_discovery
    - list_agents
    - send_message
    - read_agent_messages
    - list_accessible_workflows
    - files
  external-tools:
  - share
  - workspace
  - bots
  - settings
  - integrations
  - terminal
  - settings.secret_sources
  - mcp
  - messages
  - files
---

# Access

Share a product, select accounts, secrets and connections, contact agents, or work with the Team (the Team kit, asks and Needs-you cards). Use existing access and keep personal information private.

Start with the person's request and the current product. Read only the relevant procedure below: in product chat use `read_skill` with this skill name as `skill_name` and the listed `path` (chat has no `help action=topic`); only an MCP client uses `help action=topic` with this name as `topic` and the listed `path`. Use the actions offered by the current tool catalog. A guide does not grant access.

- For app, Artifact or workflow sharing and URLs, read `references/sharing/SKILL.md`. Check the online audience before changing access; a link alone grants none.
- Bots (an agent of a project on the server whose functions others call without joining it; make one, choose who uses it and which functions it offers, or use and add someone else's): read `references/bots/SKILL.md`; the tool is `bots`.
- Who builds or works in a project on the server (co-owners, Users who work through chat with your setup, a User's locked files, the project's welcome page `WELCOME.md`): read `references/owners/SKILL.md`; the tool is `crew_owners`.
- A project on this Mac (Remote Control — **Just this Mac** direct QR-only tunnel vs **Via server**, links, who can message its agents, what keeps running while the Mac is off): read `references/crew-on-mac/SKILL.md` when needed.
- Team (checking what a teammate worked on or updated, catching up across all your Teams, the Team kit, asks and Needs-you cards, offline agents, people, shared folders): read `references/team/SKILL.md` when needed. For "what did X work on?" or "did X update Y?", start with one `team_sync action=search` call (pass `project="all"` to catch up or search across all your Teams in one call).
- MCP access (including SEP-2640 MCP Server Skills discovery via `skills/list`, `skills/get`, and `skill://` resource reads on `/api/external/v1/mcp`): read `references/mcp-access/SKILL.md` when needed.
- Vault: read `references/vault/SKILL.md` when needed.
- Secrets: read `references/secrets/SKILL.md` when needed.
- MCP connections: read `references/mcp-connections/SKILL.md` when needed.
- AgentBridge: read `references/agentbridge/SKILL.md` when needed.
- Linked folders: read `references/linked-folders/SKILL.md` when needed.

Verify the saved result or returned run result, then give the person one clear next step. Keep their existing notes and omitted settings.
