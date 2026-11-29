# A browser for your agents

Each project and each workflow gets its own browser that its agents use. It keeps its sign-ins between runs and stays apart from other projects.

## One browser per project

- The browser belongs to the project or workflow, not to a person. Every agent and run in it uses the same one.
- Unrelated projects get separate browsers with separate sign-ins.
- It starts when it is first needed, not when the project is created.
- It can run headless, so scheduled runs work without a window.

## Sign-ins that last

- Open the Browser panel, start the browser, go to a site and sign in yourself. The agent then works signed in.
- Cookies and local storage persist when the browser restarts. Sites can still expire a session or ask for a second factor.
- Up to 50 open tabs are remembered and reopened. Passwords and form contents are not saved in that list.

## Watch and help live

- The Browser panel shows the live page. You can click, type and switch tabs while the agent keeps working.
- People in Run mode can watch but not type.
- On a server the page is streamed to you over the signed-in connection. No public debugging port is opened.

## Other browsers you can choose

- **Your own Chrome or Edge**, through the Browser Bridge extension. Agents work in tabs opened for the project, plus any tab you choose to share. Your cookies stay on your computer; the page text and screenshots the agent reads go to the model, as with any page.
- **Chrome with a debugging port** on your Mac, where enabled, to use your existing sign-ins.

## Record and reuse

- **Start recording / Stop recording** saves a video, the network log (without response bodies), console output and errors.
- When a browser task works, say "Save this as a reusable skill". The agent writes the steps to the project's skills.

Full design: [browser docs](../core/browser.md).

## Try it

1. Open a project and ask: "Open example.com in the browser and tell me the page title."
2. Open the Browser panel to watch the page.
3. Sign in to a site you use, then ask the agent to do one small task there.
