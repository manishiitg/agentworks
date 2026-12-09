# Brain (company knowledge)

Use the `brain` tool (`search_tools` → `call_tool(tool_name="brain", arguments={...})`) to discover, search, read, and maintain shared company knowledge within your folder roles.

## Actions
- **Browse:** `action=folders`, `action=entries` (optional `folder_path`, `depth` [default 1; pass higher for deeper subtrees], `glob`, `type`, `tag`, `limit`/`cursor`), `action=changes` (commit history, optional `since`), and `action=whats_new` / `action=mark_seen`.
- **Search & read:** `action=search` (hybrid semantic + BM25 FTS5 with backlink boost by default when embeddings are configured; `mode="fts"` for pure BM25; `mode="literal"` for exact code/punctuation; optional `folder_path`, `type`, `tag`), `action=read` (whole note, `start_line`/`end_line`, or heading `section`; returns `version`, readable `backlinks`, and outgoing `links`), `action=diff` (unified diff since a commit).
- **Write (when project access is `write` and you have Editor/Owner on the folder):**
  - `action=create`: pass `path` (e.g. `Shared/guide.md`) or `folder_path` + `filename`, plus `content` (`type` defaults to `note`, `title` defaults from filename).
  - `action=update`: pass `path` (or `entry_id`) and `expected_version` from `read`. Prefer `old_string` + `new_string` (with optional `replace_all: true`) for targeted edits, or `content` / `metadata`.
  - `action=move`, `action=delete`, `action=restore`, `action=create_folder`.
- **Project access (project owner only):** `action=inspect_project` to check current mode, `action=set_project_access` with `expected_manifest_version` and `mode` (`off`, `read`, or `write`). Project mode is always capped by the person's Brain folder roles.

## Rules
- **Link & structure:** Use `[[note-name]]` or relative Markdown links so `action=read` surfaces backlinks. Keep durable state in topic notes and log dated events in `Timeline/<year>/<year>-<month>.md` when present.
- **No secrets in Brain:** Saves containing credentials or private keys are refused (`SECRET_DETECTED`). Store secrets in Vault and reference them by name.
- **Separate stores:** Project `MEMORY.md`, Company Skills (`company_skills` / `Company → Skills`), and Brain are separate stores — never put company skills in Brain. Brain is not attached to workflows.
- **Read-only panel note:** The `Available to you` library browser shows what the person can read in Brain, not what a project has used or granted to others.
