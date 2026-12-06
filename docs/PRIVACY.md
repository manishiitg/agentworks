# Where your data goes

AgentWorks runs coding agents (Claude Code, Codex, Cursor, Gemini and others) on your Mac or on a server you choose. This page lists what it sends, and to whom, so you can check it yourself.

## What AgentWorks sends to us

Nothing, unless you sign in to a server we run (see "Servers" below).

- No analytics, usage tracking or crash reports. There is no tracking library in the app or its dependencies.
- The desktop app checks GitHub for a newer release. That request goes to GitHub, not to us.
- Settings > MCP servers loads a public list of free tools from GitHub, without cookies.

## What stays on your Mac

For projects on your Mac, these stay there: your files, chats, project memory, schedules, saved secrets and browser profiles.

Your logins for Claude Code, Codex, Cursor and Muse stay in their usual files. AgentWorks reads them only to:

- check that an account is signed in
- run that coding app as that account
- show which account is signed in

They are never sent to us.

## What goes where you choose

- **Model providers.** Your prompts, and the code an agent reads, go to the model or coding app you pick (Anthropic, OpenAI, Google, Cursor and others), under their terms. Those coding apps also have their own usage reporting, set by their makers. AgentWorks runs them as they are.
- **Servers.** An AgentWorks server keeps the chats and files of the projects you run on it, so work continues while your laptop is off.
  - You can use your own server: one command sets it up on any Linux machine.
  - Or you can sign in to a server we run.
  - A login moves from your Mac to a server only when you press "Move login to server".
  - Chats on a server are not end-to-end encrypted. Whoever runs the server can read them.
- **Apps you connect.** Slack, Gmail, GitHub and MCP servers get only what your agents send them.

## Sandbox

On Linux, Landlock limits each agent to the folders its project was granted. On macOS, `sandbox-exec` protects AgentWorks' own data folders (outside what the chat was granted) and blocks app scripting (`open`, `osascript`, Apple Events), while the rest of your home folder stays reachable as in your own terminal. Tool and MCP access stays scoped to the project on both platforms ([what an agent can touch](features/sandbox.md)).

## Check it yourself

All the source is in this repository.

- **Tracking libraries:** search `frontend/package.json`, `desktop/package.json` and the `go.mod` files for posthog, mixpanel, amplitude, segment or sentry.
- **Outside addresses:** search the source for `https://`.
- **Live connections:** watch what the app connects to while it runs with `lsof -nP -iTCP -sTCP:ESTABLISHED`.

Found something we missed? Open an issue.
