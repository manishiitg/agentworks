---
name: panel-automations
description: "Schedules, webhooks, Watchers, and Tasks/goals."
metadata:
  version: 2.9.13
  panel-tools:
    work: [automations]
    agentworks: [automations]
  external-tools: [automations]

---

# Automations

Choose the work first: the project’s Python workflow or a message to an agent. Then choose when it should run: on a schedule, when an HTTP event arrives (webhook, which always starts the workflow), or when a condition changes (Watcher). An Action (a published function) makes saved work callable by people or other agents. None is needed for a direct run. The `automations` tool lists and configures the available ways to start work; inspect its saved result after a change.

**On a Mac project, ask where it runs first:** "On this Mac (only while it is on and awake) or Online (24/7, even with the Mac off)?" On this Mac: set it up here as below. Online: it runs in an online project the Team uses; read `panel-access/references/team/SKILL.md`, section "Online projects a Team uses", and follow "Run something online". A project on the server is already online; don't ask there.

Start with the person's request and the current product. Read only the relevant procedure below: in product chat use `read_skill` with this skill name as `skill_name` and the listed `path` (chat has no `help action=topic`); only an MCP client uses `help action=topic` with this name as `topic` and the listed `path`. Use the actions offered by the current tool catalog. A guide does not grant access.

- Functions: read `panel-dashboard/references/functions/SKILL.md` through the panel-dashboard skill.
- Schedules: read `references/schedules/SKILL.md` when needed.
- Webhooks: read `references/webhooks/SKILL.md` when needed.
- Watchers (including automatic "Wait for Slack replies" thread Watchers bound to a sent personal Slack message): read `references/watchers/SKILL.md` when needed.
- Setting up Tasks (a lead agent, never the default agent, fed by Watchers or schedules on Slack, mail, Drive, task trackers and GitHub — offer once when the person wants to track incoming work across these sources instead of ad-hoc schedules): read `references/project-activity/SKILL.md`.
- Working from Tasks (as the lead, working a task, adding your own, good practice): read `references/project-tasks/SKILL.md`.
- Project goals ("I want to set up goals for this project", a target number by a date such as followers or customers, driven by the Tasks lead; not a Goal workflow): read `references/project-tasks/SKILL.md`, section Goals.

Verify the saved result or returned run result, then give the person one clear next step. Keep their existing notes and omitted settings.
