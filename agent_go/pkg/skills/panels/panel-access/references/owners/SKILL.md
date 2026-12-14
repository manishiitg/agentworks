# Owners, co-owners and Members

Every project has one People list (Team → People, or `team_sync action=people`), on the Mac and online alike, with one role per person: the **Owner** (its creator), **Co-owners** (online projects only) and **Members**. A project on the server keeps one shared workspace, so Co-owner and Member differ only in what each may change:

- **Co-owners**: they build it like the owner and change everything (files, agents, memory, instructions, skills, settings, automations, sharing) and see every chat in it, while turns still run in the owner's server account.
- **Members** (called Users before): a Member works in it through chat with a co-owner's working power (commands, files, tools, functions), but sees only their own chats (the project's dashboard opens from its own link), runs on the owner's last-used model, and cannot change its instructions, skills, settings, automations or sharing, nor the extra locked files the owner names. The server refuses those changes on every path (chat, their own AI app over MCP, the website).

A project on a Mac has Members only: each works from their own Mac, and only its shared folders sync. A Team that uses an online project makes everyone in it a Member there ("via <Team>").

**Welcome page.** `WELCOME.md` in the project folder is what people see on an empty project and at the top of each new chat, instead of the plain empty screen. The owner or a co-owner asks the project's chat for it; the agent writes the file (Users cannot change it). Write it in Markdown (title, a few short lines, images or a video from the project folder, e.g. `![How to start](media/how-to.mp4)`), with up to six starter buttons in its front matter; a starter puts its `message` in the message box, ready to finish and send:

```
---
starters:
  - label: Make a promo
    note: From a short brief
    message: "Make a 30-second promo for "
---
# Welcome
```

Make it fit one screen so the starters show without scrolling: a title, one or two short lines, at most one picture or one short video (the screen keeps it to about a third of the height), one short line on how to start, and up to six starters with short labels and notes (they show two to a row). Put longer help in a starter or the project's instructions, not on the page. Show the person the result and read it back after changes. No file means the screen keeps its plain words.

Use `team_sync action=people` (no person: the list; with person and level: one change, first returning a box to show, then confirm=true) or the People list in the Team panel. Adding a person never asks for a role: they join as a Member (`level=works`). Everyone in the project adds and removes Members and may leave (`level=none` on themselves); only the owner makes a Member a co-owner (`level=co_owner`) or a co-owner a Member again (`level=member`); the owner and co-owners set a Member's extra locked files (`level=files`, `locked_paths` relative to the project; the instructions, skills and settings are always locked); the owner or a co-owner adds or removes a Team they are in (`level=team_add` / `team_remove` with `team_id`). Someone here only through a Team is removed from that Team, or by removing the Team. Give the person's user id or account email; someone who has never signed in cannot be added yet. `crew_owners` does the same with its older words while it is retired.

Read the list before changing it and read it back afterward. Neither is the dashboard's Share: that shares only its pages (Team, Specific people, Whole company or Anyone with the link), never the project. An account administrator is not automatically the owner of someone else's private project.

A workflow is a Python script inside its project. Manage the project's access through the current tools; do not create a separate workflow owner list or conversation.
