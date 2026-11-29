# What an agent can touch

Every coding agent AgentWorks starts on macOS or Linux runs inside an operating-system sandbox: sandbox-exec on macOS, Landlock on Linux. If a machine cannot sandbox an agent, the agent gets only AgentWorks' guarded tools, without its own shell and file edits.

## On a Linux server

- A chat gets the folders its project grants, each as Read or Read & write.
- Landlock closes everything outside those grants, for the agent and every process it starts.
- Each person's agents run commands as that person's own Linux account, so one person's work cannot reach another's.
- Shells a coding agent starts do not get that agent's own login.

## On a Mac

- AgentWorks' own data folders (its workspace and the app's state) are closed, except the folders this chat is granted.
- The rest of your home folder stays open to the agent, as it would be in a terminal you run yourself.
- The agent cannot start or script other apps: `open`, `osascript` and Apple Events are refused.

## Everywhere

- Some files stay off-limits even inside a granted folder, such as a workflow's plan and its raw database.
- An agent uses the tools, apps and MCP servers its project selected.
- Secret values reach work only as environment variables (`SECRET_<NAME>`), and only the ones the project selected. They are not shown in chat or logs.

More detail: [FolderGuard](../core/folder_guard_system.md) and the [security overview](../security/README.md). For what data leaves your machine, see [PRIVACY.md](../PRIVACY.md).

## Check it yourself

- **The rules:** the macOS profile is built in `multi-llm-provider-go/internal/clisandbox/seatbelt.go`. The Linux rules are in `multi-llm-provider-go/internal/clisandbox/landlock.go` and `workspace/security/`.
- **A live profile on your Mac:** each sandboxed chat writes its profile to a file you can read:

  ```sh
  find ~/Library/Application\ Support/AgentWorks -name agentworks-cli-seatbelt.sb
  ```

- **A quick test:** ask an agent in the app to run `osascript -e 'return 1'`. It gets "operation not permitted".

Found a gap? Open an issue with "security:" in the title.
