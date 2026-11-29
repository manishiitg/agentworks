# Agents that keep working

Agents do not need you at the keyboard. Schedules, Watchers, webhooks and workflows start work on their own, and a project on your own Linux server keeps going while your laptop is off.

## Schedules

A schedule does one of two things:

- **Start a workflow** with its saved inputs.
- **Message an agent** in the project, for work that needs its conversation and judgment. That agent can run a workflow too.

Each schedule has its own time and timezone. A scheduled run leaves the same record as a manual one.

## Watchers

A Watcher is a small Python check that runs on a timer, or right after an authenticated webhook arrives. It finds new events without spending a model turn, then sends only the matching ones to an agent's chat, a published function or a workflow.

- **One time:** waits for the first match, acts, then switches itself off.
- **Keep watching:** keeps checking until you turn it off.

A Watcher can also follow a GitHub pull request and hand failing checks to an agent to fix. It never merges; a person does.

## Webhooks

A workflow can get its own URL and secret. Another service posts to it to start a run, using a bearer token or a GitHub-signed webhook. The run starts with the request saved as its input.

## Workflows

A workflow is repeatable work saved as Python: `script.json` for its inputs, `main.py` for the steps, with agent calls where a step needs judgment. Start it from chat, a schedule, a webhook or a function call. Every run keeps its result, files, logs and cost.

## Your own server

On a Mac, a project's schedules and Watchers run on that Mac, so they stop when it is off. Work that must keep going belongs in a project on a server.

One command sets up a server on a fresh Ubuntu 22.04+ or Debian 12+ x86_64 machine (2 vCPU, 4 GB RAM, 30 GB disk, ports 80 and 443 open):

```sh
curl -fsSL https://raw.githubusercontent.com/manishiitg/agentworks/main/deploy/server/install.sh | sudo bash
```

It sets up HTTPS and an admin account, and gives each person their own Linux account for their agents. To move a chat from your Mac to a server project, use **Continue online**: you review what moves, then click **Move online**.

See the [deployment overview](../../deploy/README.md). Where your data lives on a server: [PRIVACY.md](../PRIVACY.md).

## Try it

1. In a project chat, ask: "Every weekday at 9:00, list the files in this project that changed since yesterday and post a short summary here."
2. Open **Automations** to see the saved schedule, its time and its target.
3. After it runs, read the result in the chat.
