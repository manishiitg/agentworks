Set up, inspect, or organize GitHub Knowledge Bases (Brain) for this project in this chat (no new tab or separate Brain agent needed). Read the `panel-data` skill's `references/brain/SKILL.md` first.

1. **Inspect current state first:** Call `brain` with `action="repos_list"` (and `team_sync` `action="context"` if this project is in a Team) to see which Organization, Team, and Project Knowledge Base repositories are already attached, their sync/index status, local mirror paths, and available GitHub `auth_sources`.
2. **If my request below is already specific** (e.g. attach a specific `owner/repo`, create a new repo, detach, sync, or set up a weekly schedule), follow the best practices in `references/brain/SKILL.md` and act directly (always showing a short draft / confirmation before creating a GitHub repo or opening a PR).
3. **Otherwise, guide me interactively through our best-practice Brain setup:**
   - **Repositories & layers (single or multiple Brains):** Explain `Project` (`brain action=repos_add`), `Team` (`team_sync action=context_save team_brain_repo=...`), and `Organization` (`brain action=company_brain_add` / `company_brain_list` / `company_brain_targets` / `company_brain_set_access` / `company_brain_remove`, admins). Help me attach one or more existing GitHub repos or create a new private repo.
   - **Optional recommended folder structure:** Offer a clean starting structure (`README.md`, `glossary.md`, `decisions/`, `runbooks/`, `architecture/`, optional `Timeline/`), making clear it is **optional** and can be customized however I want.
   - **Shared instructions line (`PROJECT_INSTRUCTIONS.md` / `TEAM_INSTRUCTIONS.md`):** Offer to add a short shared rule so every agent knows **how and when** to read/update Brain and **which repo to use for what** when multiple repos exist.
   - **Weekly maintenance schedule + ongoing updates:** Offer to create a **weekly schedule** (via `schedules`, read `panel-automations` first) that reviews recent work and proposes Brain updates, alongside agents proposing updates whenever they settle something reusable in real time.
   - End with a concise `next` card offering 2–3 concrete choices so I can pick in one click.

My request, if I typed one after `/brain`: {{context}}
