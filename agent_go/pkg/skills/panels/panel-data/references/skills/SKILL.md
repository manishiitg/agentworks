# Skills

Use skills action=list/skills action=search before skills action=install/skills action=import/skills action=uninstall. Inspect source/lock metadata; an inventory never proves who installed it. Remove only the requested package. Project selection uses skills action=select. A workflow may use the already installed skills it selects in its agent() calls. For a new reusable procedure, create a focused skills/<name>/SKILL.md using scoped file tools, then list it to verify. Platform skills, user-installed skills, and remote MCP Server Skills (SEP-2640, listed under `<server>:<skill>` and lazy-loaded via intrinsic `read_skill` as untrusted procedural guidance only) are separate inventories.

For a new standalone project skill, save YAML `name`, `description` and `user-invocable: false`. Verify it, then offer “Would you like /<name> as a shortcut?” Only on explicit request set `user-invocable: true` and use the chosen name without the slash in `name`. Keep the folder and model invocation settings unchanged. Declining needs no edit. Preserve existing skills and imported metadata.

For skill sources, installation, memory versus procedures and focused skill authoring, Read [the detailed procedure](references/authoring.md).

## Skills on all the person's computers

On a Mac, one of the person's own skills can be on "This Mac only" or "All my computers": change it on its row in
Skills, or with skills action=set_place (folder_name, place=all or mac). It is kept on their company's server for them
(its administrators can see it); every computer they are signed in on can add it to a project (place=add), and an edit
on a Mac reaches the others. place=remove takes it off all their computers; projects keep their copy. For other people,
use a Company skill instead.

## Organization Plugins (publish, update, assign users/teams from chat)

Organization Plugins (`Organization › Plugins`, view-only UI) are managed from chat through the `skills` tool (`company_skills_*` actions, separate from Brain; works on servers and Mac via server proxy):
- **Browse or inspect (any org member):** `skills action="company_skills_list"` (optional `query`; returns plugins accessible to the caller with resolved Team and person names) and `skills action="company_skills_get"` (`slug`).
- **Find people or Teams first (admins):** Call `skills` with `action="company_skills_targets"` (optional `query`) to list active company people (`id`, `name`, `username`, `email`) and accessible Teams (`id`, `name`) before restricting access.
- **Publish or update a version (admins only, in the admin's own interactive chat):** Read all files in the local `skills/<slug>/` folder (`SKILL.md` plus any `references/`, `scripts/`, `assets/`) and call `skills` with `action="company_skills_publish"`, `slug`, and `files`.
  - **New plugins require explicit `access`:** Ask the admin who should have access before publishing — pass `access="company"` for everyone, or `access="users"` with `allowed_users` (user IDs, emails, or usernames) and/or `allowed_teams` (Team names or Crew IDs).
  - **Updates:** Re-publishing the same `slug` keeps existing access when `access` is omitted and auto-bumps the minor version (`1.0` → `1.1`, or pass `bump="major"` / `version="2.0"`). Unedited installs across projects auto-update automatically. Always report the returned `display_version` and `visibility_summary`.
- **Change who can see & install (admins only):** Call `skills` with `action="company_skills_set_access"`, `slug`, `access` (`"company"` or `"users"`), and `allowed_users` / `allowed_teams`.
- **Delete an Organization Plugin (admins only):** `skills action="company_skills_delete"` (`slug`).
- **Install into a project:** Call `skills` with `action="install"` and `source="company:<slug>"` (or users can install/remove directly from Project → Skills → Company).
