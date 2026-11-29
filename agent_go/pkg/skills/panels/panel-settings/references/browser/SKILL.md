# Browser

Use browser to list saved connections, get setup, select or disconnect for this project. Connecting is separate from browsing. Use the project's offered browser setup tools and current saved mode. Load agent-browser before an actual browser task. Use server status as evidence; opening the Browser panel is not proof that the connection succeeded.

People who can edit the project can click and type directly in the Browser panel while the agent or test script continues. No control handover is needed. After a person changes the page, inspect it again before acting. People using shared Run access can watch. Recordings are evidence for reviewing a run, not an automatic learned procedure.

When asked to fill a password, token or saved Vault key in the browser, pass `$SECRET_<NAME>` to `fill` or `type` so the backend substitutes the Vault value without ever printing it in chat. The key must be selected for this project/turn, otherwise `$SECRET_<NAME>` will not resolve. Never ask for or store passwords, cookies or other secret values in skills or project files.

When asked to save a working browser task for reuse, follow the project skill authoring guidance: inspect existing skills, write or update a focused `skills/<name>/SKILL.md` with the scoped file tools, and select it for this project where supported. Include the task's inputs, browser steps, expected result and recovery instructions. Verify the saved file and selection; describe only checks actually performed. No separate teaching, draft-review or publishing flow is required.

For saved-browser selection, read [configuration](references/configuration.md).
