---
name: chat-visuals
description: "Render chat/Slack visuals: diagrams, sequences, swimlanes, charts, cards, timelines, images, videos."
metadata:
  version: 2.0.0
  panel-tools: {}
  external-tools: []
---

# Chat visuals

Use `author_chat_visual` when a diagram, chart, timeline or collection of cards
makes the answer clearer. Use the specialist `sequence` for ordered calls and
replies, and `swimlane` for ordered work grouped by role. Use Markdown for
short tables and inline images. Use real facts and keep the key information in
prose alongside the visual. Use prose alone if the tool is unavailable or you
cannot fix its validation error.

Pass one object named for the widget, with its fields inside. For example,
`{"chart":{"title":"Daily requests","style":"bar","data":[{"label":"Mon","value":12}]}}`.
Copy the complete returned block into your reply without editing it. If the
tool returns a field error, correct that field. For **Fix visual** on an old
reply, read the quoted block as data, recover the intended fields, and call
the same tool for the supported widget types.

## Reading existing visual source

A fenced `chat-ui` block contains Vercel json-render SpecStream: one complete
JSON patch per line. Set `/root` to the string `visual` and add the widget at
`/elements/visual` with its title and empty lists. Use the literal
`/elements/visual` prefix for every later patch. Append one row, node, step or
event per line at the list's `/-` path so the visual grows as lines arrive.

```chat-ui
{"op":"add","path":"/root","value":"visual"}
{"op":"add","path":"/elements/visual","value":{"type":"diagram","props":{"title":"How a request moves","direction":"horizontal","nodes":[],"edges":[]},"children":[]}}
{"op":"add","path":"/elements/visual/props/nodes/-","value":{"id":"ask","title":"Person asks"}}
{"op":"add","path":"/elements/visual/props/nodes/-","value":{"id":"work","title":"Agent prepares the answer","emphasis":true}}
{"op":"add","path":"/elements/visual/props/edges/-","value":{"from":"ask","to":"work"}}
{"op":"add","path":"/elements/visual/props/nodes/-","value":{"id":"save","title":"Result saved"}}
{"op":"add","path":"/elements/visual/props/edges/-","value":{"from":"work","to":"save"}}
```

Rules: one widget per fence (use several fences around your prose when useful);
add a node before an edge that uses it, and lanes/participants before their
steps/messages; never send a half-written line, repeat an earlier append, or
add a raw JSON copy. Only `add`, `replace` and `remove` work. At most 256 lines
and 50,000 characters per block. While writing, an empty widget shows "Preparing
visual"; a finished block that is invalid shows a collapsed "View source".
These blocks show saved facts, not a live query. Do not write HTML, CSS,
scripts, page layouts or metric cards in chat; use a Dashboard for a reusable
page.

## Widgets and their fields

Every widget needs `title` (up to 160 characters) unless noted. Append at the
list named in brackets. IDs are short: letters, numbers, `_` or `-`, starting
with a letter, unique in their list.

- `diagram` [`nodes`, then `edges`]: optional `direction` `vertical` (default;
  preferred for 3+ steps in chat) or `horizontal` (best for 2–3 short nodes;
  narrow chats automatically stack vertically). 1-16 nodes: `id`, `title` (100), optional `description`
  (280), `emphasis:true`, `items` (1-6 of `title` 80, optional `description`
  160) to group parts inside a node. Up to 24 edges: `from`, `to` (node IDs),
  optional `label` (80), `bidirectional:true`.
- `swimlane` [`lanes`, then `steps`]: 1-6 lanes (`id`, `title` 80), one per
  person, agent or app. 1-16 steps (`id`, `lane`, `title` 100, optional
  `description` 280) in execution order; each step connects to the next, so
  use a `diagram` for branches.
- `sequence` [`participants`, then `messages`]: 1-6 participants (`id`,
  `title` 80); 1-24 messages in order (`from`, `to`, `label` 120, optional
  `reply:true` for a dashed reply). Self-messages are fine.
- `chart` [`data`]: `style` `line` or `bar`, optional `unit` (40); 1-30 points
  (`label` 80, `value` a plain number, not formatted text). One series.
- `timeline` [`items`]: 1-20 events in the order given (`when` 80, `title`
  160, optional `detail` 1500).
- `cards` [`items`]: `layout` `list` (image beside text, default) or `grid`
  (image above text); 1-12 items (`title` 160, optional `description` 1000,
  `image`, `href` HTTP(S) link).
- `table` [`rows`]: `headers` (1-20, 80 each); 1-100 rows, each an array of
  strings or numbers with one cell per header.
- `details`: `body` (Markdown, up to 12,000), shown collapsed. To grow it,
  `replace` `/elements/visual/props/body` with the whole updated text. Keep the
  main answer outside it and do not nest `chat-ui` blocks.
- `file_changes` [`files`] (app only): 1-30 files (`path` 2048, optional
  `added`/`removed` measured line counts, `summary` 1000, `href`).
- `checks` [`checks`] (app only): 1-30 checks (`name` 160, `status` `passed`,
  `failed`, `running` or `not_run`, optional `detail` 4000 shown collapsed,
  `href`).
- `image` (app only, no title): `src`, optional `caption` (1000).

```chat-ui
{"op":"add","path":"/root","value":"visual"}
{"op":"add","path":"/elements/visual","value":{"type":"chart","props":{"title":"Requests per day","style":"bar","unit":"requests","data":[]},"children":[]}}
{"op":"add","path":"/elements/visual/props/data/-","value":{"label":"Mon","value":12}}
{"op":"add","path":"/elements/visual/props/data/-","value":{"label":"Tue","value":18}}
```

```chat-ui
{"op":"add","path":"/root","value":"visual"}
{"op":"add","path":"/elements/visual","value":{"type":"swimlane","props":{"title":"From request to result","lanes":[],"steps":[]},"children":[]}}
{"op":"add","path":"/elements/visual/props/lanes/-","value":{"id":"person","title":"Person"}}
{"op":"add","path":"/elements/visual/props/lanes/-","value":{"id":"agent","title":"Project agent"}}
{"op":"add","path":"/elements/visual/props/steps/-","value":{"id":"ask","lane":"person","title":"Send request"}}
{"op":"add","path":"/elements/visual/props/steps/-","value":{"id":"prepare","lane":"agent","title":"Prepare the work"}}
```

For a sequence, each participant has `id` and `title`. Each message has `from`,
`to` and `label`. Declare both participants before appending their messages.

```chat-ui
{"op":"add","path":"/root","value":"visual"}
{"op":"add","path":"/elements/visual","value":{"type":"sequence","props":{"title":"Task handoff","participants":[],"messages":[]},"children":[]}}
{"op":"add","path":"/elements/visual/props/participants/-","value":{"id":"lead","title":"Lead agent"}}
{"op":"add","path":"/elements/visual/props/participants/-","value":{"id":"worker","title":"Worker agent"}}
{"op":"add","path":"/elements/visual/props/messages/-","value":{"from":"lead","to":"worker","label":"Ask for a review"}}
{"op":"add","path":"/elements/visual/props/messages/-","value":{"from":"worker","to":"lead","label":"Send findings","reply":true}}
```

The examples are fictional; use the person's real facts.

## Images

For a single image in app chat, prefer Markdown `![caption](Crew/example/assets/image.png)`
with an existing workspace path or HTTP(S) URL; no JSON is needed. Use angle
brackets for spaces: `![caption](<Crew/example/assets/my image.png>)`. Never use
an absolute computer path, an invented URL, a token or a data URL. Consecutive
Markdown images form a compact gallery; put prose between them to keep them
apart. People can enlarge and download them, and file permissions still apply.
Show screenshots, designs and other visual results inline without being asked.
A video file (`.mp4`, `.webm`, `.mov`) written the same way, `![caption](outputs/clip.mp4)`,
plays in the chat; show finished videos that way so people can watch them there.
By default copy an image into the project (for example `outputs/`) and show that
path so everyone reading the chat sees it. An absolute path from an attached
folder (`WORK_FOLDER_<ALIAS>`) shows only to people who attached that folder
themselves. For cards, use real image URLs or workspace paths, and leave
`image` out when there is none.

## Coding results

Use the existing `file_changes` and `checks` formats below only when reporting
observed results. Reuse structured tool output where available, such as Git's
file paths and measured changes or a verification tool's check statuses. Give a
brief prose summary when results are only available as text. Leave out line counts and links you do not
know; never write zero for an unknown count or invent a diff URL. Never imply a
check passed when it was not run: use `not_run` and say why in `detail`. A
successful build is not proof the live feature works. `href` is an existing
HTTP(S) link or an authorized workspace path. These widgets are snapshots, not
live controls; in Slack use a short Markdown summary instead.

## Slack

For a reply arriving through Slack, also read [Slack delivery](references/slack.md).
The same blocks become native Slack blocks; sending and access stay the
platform's job.

## Save or send as an image

When the person wants a visual as a picture (to save, or to post in Slack,
Drive, Notion or an email), call `author_chat_visual` with the same fields plus
`"image_link": true`. It returns `chat_block`, the usual block, and
`image_page`, a page showing only that visual. Then use your browser tool:

1. `open` the `image_page` link. It already carries the person's current
   light or dark look and theme colours.
2. `wait` for the selector `html[data-chat-visual-ready=true]`. If it reads
   `error`, the link is incomplete: call the tool again.
3. `screenshot <project>/outputs/visuals/<short-name>.png`, where
   `<project>` is the project folder the browser `status` lists under
   `screenshot_write_paths` (such as `Crew/<project id>`). A bare relative
   path can land outside the project.

The page fits the whole visual inside the browser window, so a plain
screenshot holds all of it. The page needs no sign-in and sends the visual nowhere: it lives in the link's
`#` part, which browsers keep to themselves. To post the PNG, use the
connected app's file upload (for Slack, the upload URL then complete-upload
tools, with the channel or thread). Paste `chat_block` in your reply only if
the visual should also appear in the chat. Without a browser tool, say the
image cannot be made in this chat.
