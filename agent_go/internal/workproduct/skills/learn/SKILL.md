---
name: learn
description: "Save a durable lesson from this chat to Memory, a reusable Skill, or an attached Brain repo with anti-sprawl routing and Save / Skip."
---

# Learn (`/learn`)

Use this skill when the user invokes `/learn`, clicks a learn pill, or asks to retain a reusable lesson, fix, rule, or workflow from the conversation. It works the same in local Mac chats and Online AI Teammates. Reuse the existing memory, skill, and Brain stores — never create a second memory store, notes folder, or duplicate tracker.

## 1. Check authority and whether anything is worth saving

- **Read-only or Ask turns:** If this turn is read-only (Run mode, `[AGENTWORKS SESSION]` read-only, or another person's Ask), do not edit Memory, Skills, or Brain. Tell the person in one line that only the owner or a maintainer can save learnings.
- **Identify the lesson:** Look at the user's note (if given) and the recent conversation — especially explicit corrections, multi-retry fixes that succeeded, settled rules, repeated multi-step procedures, or resolved `Needs you` decisions.
- **Skip noise:** Do not save guesses, one-off status, raw chat logs, unverified claims, or secrets/credentials/PII. If nothing durable is worth saving, say so in one short line and write nothing.

## 2. Anti-sprawl 3-layer routing

Pick the single best destination first so the user does not have to choose unless they want to override it. (Current target scope is project-level `MEMORY.md` and `skills/*/SKILL.md`; keep destinations cleanly separated so per-agent scope can swap in later.)

### Layer 1 — Role Memory (`MEMORY.md`) · auto-save with a one-line note
- **Use for:** Short durable facts, preferences, environment quirks, or gotchas (1–2 lines).
- **Procedure:** Read `project-memory` before editing. Inspect `MEMORY.md` first; update or merge an existing topic instead of appending a duplicate, and replace stale facts.
- **Confirmation:** Save directly and confirm in one short line (`Saved to Memory: <short summary>`).
- **Privacy rule:** `MEMORY.md` stays private to this project/person and is **never** copied to a Brain repo.

### Layer 2 — Reusable Skill (`skills/<name>/SKILL.md`) · always `Save / Skip`
- **Use for:** Repeatable multi-step procedures, playbooks, tool chains, or checklists.
- **Procedure:** Read `panel-data` (`references/skills/SKILL.md`) first. Always inspect existing skills (`skills action=list` or `skills/`) before proposing a new one, and **prefer updating an existing matching skill** over creating a duplicate. For a new standalone project skill, keep `user-invocable: false` unless the user explicitly asked for a `/<name>` shortcut.
- **Confirmation:** Never edit or create a skill silently. Show the exact target (`update skills/<name>/SKILL.md` or `create skills/<name>/SKILL.md`) and a concise draft/diff, then end with a `next` card offering **`Save`** and **`Skip`** (plus a 1-click switch to `Save to Memory instead` or `Save to Brain instead` when a Brain repo is attached).
- **On Skip:** Write nothing.

### Layer 3 — Shared Brain (attached GitHub repo) · always `Save / Skip`
- **Use for:** Shared team or org decisions, runbooks, architecture, or glossary when a Knowledge Base repo is attached.
- **Procedure:** Read `panel-data` (`references/brain/SKILL.md`) first. Check attached repos (`## Connected here` or `brain` `action="repos_list"`). If no Brain repo is attached, route to Memory or Skill (or mention `/brain` to attach one). When multiple repos are attached, pick the narrowest layer (`Project` > `Team` > `Organization`).
- **Confirmation:** Never write to a Brain repo silently, and **never silently write to an inherited Organization repository**. Show the exact short, non-private markdown draft and file path, then end with a `next` card offering **`Save`** and **`Skip`** (plus a 1-click switch to Memory or Skill if helpful). **The `Save / Skip` card must explicitly name the exact `owner/repo` and whether Save will commit directly or open a PR. For an Organization repo used by a Team or project, that exact repo and commit-vs-PR naming is required every time.**
- **On Save:** Follow **how that repository is set up** — its own instructions and branch rules (direct commit/push or opening a GitHub PR; check `PROJECT_INSTRUCTIONS.md`, `TEAM_INSTRUCTIONS.md`, the repo's `README.md`, or branch rules). **If the repo says nothing, open a PR.** Use existing authorized GitHub access and report the commit SHA or PR link.
- **On Skip:** Write nothing.
- **Privacy rule:** Never copy private `MEMORY.md` entries, secrets, customer-private data, or private chat text into a Brain repo.
