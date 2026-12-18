# Secrets

In project chat these resources live together in the Vault panel.
Use panel-access for the panel inventory, project-use ticks and chat routing;
this procedure covers the underlying operation.

A key lives in one of four places; pick by who it should reach: personal (only you; in an online project its keys and signed-in apps reach only your own chats there, not schedules, workflows or other people's chats), project (an online project's own vault: everyone in that project; it reads this vault and organization keys, and the project's key wins on the same name), Team (the Team's people; share with the Team tool's way_add, item secret) or Organization Vault (`Organization › Vault › Keys`, scoped to Everyone, specific Organization Teams, or specific people, delivered automatically as `$SECRET_<NAME>` on the server and synced Mac projects). `vault action=list` shows every place you can reach, its key names, who it reaches, what this project uses and where it saves.

Use `vault action=list` first. Store a value the person supplies with `vault action=set`: by default it goes where this project reads keys; name `where` to choose another place, and use `copy_from` to copy a key the person already has into this online project's vault (the server copies the value). Remove only a requested stored value with `vault action=delete`. Use the current vault select/deselect or admitted settings operation to change selected shared names. A name under `needs_value` exists in Vault but has no stored value: ask the person to add the value in the Vault panel first; selecting it will be refused until they do. Shared Vault operations require existing Vault authority. Never return, print or repeat secret values. Verify presence/selection by name only. Server secret tools make a successful write available to later shell calls; do not demand a new chat.

## Organization Vault Keys (admin chat management)

Manage Organization Vault keys (`Organization › Vault › Keys`) from chat with the `vault` tool's `company_secrets_*` actions (works on servers and Mac via server proxy; write actions require an administrator's own interactive chat):
- **List accessible org keys (any org member):** `vault action="company_secrets_list"` (optional `query`; returns names, `$SECRET_<NAME>`, and scopes — never values).
- **Find Teams & people first (admins):** `vault action="company_secrets_targets"` (optional `query`) to get active Organization Teams and users before scoping.
- **Save or rotate an org key (admins):** `vault action="company_secrets_set"` with `name`, `value`, and optional `access` (`"organization"` for everyone, or `"scoped"` with `allowed_teams` and/or `allowed_users`).
- **Change scope without changing the value (admins):** `vault action="company_secrets_set_access"` with `name`, `access`, and `allowed_teams` / `allowed_users`.
- **Delete an org key (admins):** `vault action="company_secrets_delete"` with `name` and `confirm` repeating the exact name.

For configuration details and runtime effects, Read [the detailed procedure](references/configuration.md).
