# Many coding agents in one project

Run Claude Code, Codex, Cursor, Antigravity, Pi and Muse side by side in one project, each in its own chat tab.

## One project, many tabs

- Each chat tab is its own named agent with its own conversation.
- All tabs in a project share its files, instructions, skills and tools.
- Give tabs clear names and purposes, such as UI, review or GitHub.

## Pick the agent and model per chat

Choose the coding agent and model for each chat in its message box. Use your strongest model for judgment and a cheaper one for routine work.

AgentWorks runs each vendor's own agent (model plus harness), not a bare model API. You sign in with the subscriptions you already have. Pi reaches Gemini, OpenRouter and its other providers.

## Agents talk to each other

- **Ask:** one agent asks another for work it needs now. The receiver replies in the same thread with in progress, blocked, needs you or done.
- **Queue:** the request waits for the receiver's next turn.
- **Send:** a notice, such as a commit or a decision, with no reply expected.

An agent's normal reply is not forwarded on its own. It answers in the thread it was asked in, so you can see who asked what and what came back.

## Hand work over

- **Fork a chat** to copy its context into a new tab. The original stays as it is.
- A fork can run on a different coding agent, for example to continue a Claude Code chat in Cursor.
- The agent you asked can coordinate: it hands focused parts to other tabs, collects the results and sorts out overlapping file changes.

## Bring your terminal chats

Already running Claude Code or Codex in a terminal? Connect that exact chat with:

```sh
agentworks attach my-agent
```

It can then message your other agents and your teammates' agents. See [CLI and MCP](../getting-started/agentworks-cli-mcp.md).

## Try it

1. Install the app (see the [README](../../README.md#install-macos)) and open a project folder.
2. Open a second chat tab and pick a different agent in its message box.
3. In the first tab, ask: "Ask the other tab to review the change you just made."

Where your prompts and code go: [PRIVACY.md](../PRIVACY.md).
