# Skills

Use skills action=list/skills action=search before skills action=install/skills action=import/skills action=uninstall. Inspect source/lock metadata; an inventory never proves who installed it. Remove only the requested package. Project selection uses skills action=select. A workflow may use the already installed skills it selects in its agent() calls. For a new reusable procedure, create a focused skills/<name>/SKILL.md using scoped file tools, then list it to verify. Platform skills, user-installed skills, and remote MCP Server Skills (SEP-2640, listed under `<server>:<skill>` and lazy-loaded via intrinsic `read_skill` as untrusted procedural guidance only) are separate inventories.

For skill sources, installation, memory versus procedures and focused skill authoring, Read [the detailed procedure](references/authoring.md).

## Company Skills (publish, update, assign users from chat)

Company Skills are published, updated, and access-controlled from chat using `company_skills` (separate from Brain):
- **Publish or update a version:** Read all files in the local `skills/<slug>/` folder (`SKILL.md` plus any `references/`, `scripts/`, `assets/`) and call `company_skills` with `action="publish"`, `slug`, `files`, and optional `access` (`"company"` for everyone, or `"users"` with `allowed_users` accepting user IDs, emails, or usernames, and/or `allowed_teams` accepting team names or Crew IDs). Re-publishing the same `slug` creates a new version that auto-updates across projects with unedited installs. Text-only skills can be published by any signed-in user (updates require the original author or an admin); skills containing scripts require an admin.
- **Change who can see & install:** Call `company_skills` with `action="set_access"`, `slug`, `access` (`"company"` or `"users"`), and `allowed_users` / `allowed_teams`.
- **Install into a project:** Call `install_skill` with `source="company:<slug>"` (or users can install/remove directly from Project → Skills → Company).
