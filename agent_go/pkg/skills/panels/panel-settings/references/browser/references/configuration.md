## Browser connection

Browser mode and CDP settings live in the project's **Browser** view. In project
chat, `browser` lists the person's saved Chrome and Edge browsers,
returns their setup link, and selects or disconnects one for this project. It never
disconnects the person's other projects.

A project on the server uses the server's browser only (`headless`): it cannot be
connected to a person's own Chrome or Edge. To work in someone's signed-in Chrome,
use an agent on their computer. A project on an SSH machine has no browser.

Elsewhere, a project can use several browsers at the same time: one main browser and others
added alongside it — including multiple Chrome/Edge extension profiles and, when
supported by the installation, CDP (`AgentWorks' own Chrome`) or the server
browser (`headless`). `agent_browser` status lists connected extension browsers
under `browsers` and any additional enabled modes under `also_modes`. Omit
`browser` to use the main browser; pass `browser="<name>"` (or `"extension"`)
for an extension browser, `browser="cdp"` (with `--cdp <endpoint>` in args) for
CDP, or `browser="headless"` (without `--cdp`) for the server browser. Keep
using the same value for the tabs it opened.

Use `agent-browser` for an actual browser task after reading its skill;
connecting is separate from browsing.
