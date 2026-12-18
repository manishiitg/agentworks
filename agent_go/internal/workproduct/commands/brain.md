Set up, inspect, or organize GitHub Knowledge Bases (Brain) for this project in this chat (no new tab or separate Brain agent needed). Read the `panel-data` skill's `references/brain/SKILL.md` first.

1. **Inspect current state first:** Call `brain` with `action="repos_list"` (and `team_sync` `action="context"` if this project is in a Team) to see which Organization, Team, and Project Knowledge Base repositories are already attached, their sync/index status, local mirror paths, and available GitHub `auth_sources`.
2. **If my request below is already specific** (e.g. attach a specific `owner/repo`, create a new repo, detach, sync, or audit structure), follow the best practices in `references/brain/SKILL.md` and act directly (always showing a short draft / confirmation before creating a GitHub repo or opening a PR).
3. **Otherwise, guide me interactively** with concise best-practice choices tailored to what is already set up:
   - **What to do:**
     - Set up a first Knowledge Base (attach an existing GitHub repo, or create a new private repo scaffolded with `README.md`, `glossary.md`, `decisions/`, `runbooks/`, `architecture/`).
     - Attach **multiple** Knowledge Bases (e.g. keep a company/domain handbook at Organization or Team scope plus one or more project-specific repos at Project scope).
     - Organize / audit an existing Brain repo (improve its opening `README.md` map injected into prompts, add missing `decisions/`/`runbooks/`/`architecture/` structure, or add a short contribution rule to `PROJECT_INSTRUCTIONS.md`).
     - Check sync, local mirror paths, or GitHub access (`Needs GitHub access` / multi-account auth).
   - **Which layer fits best:** Explain the 3 layers in one line each (`Project` via `brain action=repos_add`, `Team` via `team_sync action=context_save team_brain_repo=...`, `Organization` via `company_brain` for admins) and recommend the narrowest layer where everyone who needs the docs lives.
   - End with a short `next` card offering 2–3 concrete next steps so I can pick in one click.

My request, if I typed one after `/brain`: {{context}}
