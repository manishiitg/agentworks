# App test: the same actions on a chat in each place

Starts the real Linux desktop app and uses it the way a person does, with a chat on this computer, a chat on an SSH
machine (a second account on the same throwaway runner, installed by the app's own "Connect SSH machine") and a chat
online (a company server on the runner, run from the same build). Most bugs in machine chats were actions only ever
tried on a local chat; this runs the same list of checks on all three.

Then sharing: Anna uses the app; Ben is a different person signed in to the website in Chrome. Test neither,
Share only (ask without history), both, Pairing only (read and write), then removal of access and a chosen-person pair.
Check that the recipient sees one row, that a linked chat keeps its position after a drag and reload, and that an
archived online chat leaves the active roster but stays recoverable. Ben also has his own app, with its own home
folder, where he accepts the invitation and forks Anna's chats. The people and their passwords are made up on the
runner.

Two more fresh desktop profiles check the first visit to standalone online projects. A member with no personal chats
opens a paired agent and gets a reply. A co-owner opens an unpaired fork and reads its existing messages without
a composer; the same history must be unavailable after demotion.

- Runs on GitHub Actions: `.github/workflows/place-test.yml`, nightly, after merges that touch chats, and by hand
  (Actions › App test › Run workflow). It is not a gate for merges.
- Needs no secret, login or paid AI: `fake-ai.mjs` is a small OpenAI-compatible endpoint that every place uses.
- The results table is in the run's summary. Screenshots, the app's, the machine's and the server's logs are in its artifact.
- A failure on `main` opens one issue, "App test is failing", and closes it when the test passes again
  (`report-issue.mjs`).

Files: `setup-machine.sh` makes the accounts, `setup-server.sh` starts the company server, `run.mjs` drives the app,
`checks.mjs` has the checks of a chat and `sharing.mjs` those of sharing it. To add a check,
add an entry to either; to add a place, add one to `places` in `run.mjs`.
