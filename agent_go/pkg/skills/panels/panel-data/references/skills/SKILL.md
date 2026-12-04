# Skills

Use skills action=list/skills action=search before skills action=install/skills action=import/skills action=uninstall. Inspect source/lock metadata; an inventory never proves who installed it. Remove only the requested package. Project selection uses skills action=select. A workflow may use the already installed skills it selects in its agent() calls. For a new reusable procedure, create a focused skills/<name>/SKILL.md using scoped file tools, then list it to verify. Platform skills, user-installed skills, and remote MCP Server Skills (SEP-2640, listed under `<server>:<skill>` and lazy-loaded via intrinsic `read_skill` as untrusted procedural guidance only) are separate inventories.

For skill sources, installation, memory versus procedures and focused skill authoring, Read [the detailed procedure](references/authoring.md).
