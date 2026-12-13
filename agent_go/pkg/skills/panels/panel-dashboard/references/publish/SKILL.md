# Publish

For “publish to my Team/company” use app Share, not a static host. Follow `panel-dashboard` for local publication and `panel-access` → `references/sharing/SKILL.md` for the destination audience and URL. A public page snapshot also uses Share. The instructions below are for a separate hosting destination.

Read builder-reference/references/publish-strategy.md before setup or publishing. Use scoped file and shell tools for the existing publish procedure and its declared destination; use dashboard action=link only for an authenticated internal report link. A preview or internal link is not public publishing. Inspect the saved publish configuration and actual destination/status evidence; keep tokens in selected secret environment variables.

For Surge, Vercel and all static hosts, use dashboard action=export_static on the saved dashboard each Publish pass and deploy its whole returned folder. It packages the same TSX/shared components and current authorized data. Preserve the saved visibility/encryption and provider settings. Keep the timestamp/live link; private chat, DB and credentials never ship. Do not create a separate dashboard or polling publisher.

