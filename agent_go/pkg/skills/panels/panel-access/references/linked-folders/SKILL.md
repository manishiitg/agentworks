# Attached folders, Linked projects, and #project references

Project uses `files action=folders/folder_attach/folder_detach` for attached folders (on a Mac, Integrations → Folders on this Mac) and `workspace action=references_list` to discover accessible projects and workflows. Discover available targets first, preserve aliases and use the exact stored ID when removing.

To let agents in this project discover, message, and call functions in another project on future turns without typing `#` each time, save an agents-only project link with `workspace action=link_project` (two-way automatically when you own or co-own both projects; one-way for shared projects owned by someone else; remove with `workspace action=unlink_project`), using an exact project `workspace_path` from `workspace action=references_list`. Saved links never mount the linked project's files or database. For one-turn file and agent access to an unlinked project, tag it with `#project:<name>` (or `#agent:<name>` for one agent) in your message for that turn only (never secret values or private `builder/` chat history). To copy a workflow, dashboard, or database tables from another project, see "Copying between projects" in the project references procedure. Call another product through functions/ask rather than editing its internals.

For configuration details and runtime effects, Read [the detailed procedure](references/configuration.md).

For tagged project files and progressive inspection, Read [the detailed procedure](references/project-references.md).
